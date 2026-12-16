// Command server runs the math games core backend.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"mathgames/backend/internal/auth"
	"mathgames/backend/internal/config"
	"mathgames/backend/internal/db"
	"mathgames/backend/internal/gametypes"
	"mathgames/backend/internal/httpapi"
	"mathgames/backend/internal/service"
	"mathgames/backend/internal/storage"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "migrate" {
		if err := runMigrate(); err != nil {
			fmt.Fprintln(os.Stderr, "migrate:", err)
			os.Exit(1)
		}
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "server:", err)
		os.Exit(1)
	}
}

func newLogger(cfg *config.Config) *slog.Logger {
	var level slog.Level
	switch strings.ToLower(cfg.LogLevel) {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}
	h := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level})
	return slog.New(h)
}

func runMigrate() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	logger := newLogger(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		return err
	}
	logger.Info("migrations applied")
	return nil
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	logger := newLogger(cfg)
	logger.Info("starting math-games core", "env", cfg.AppEnv, "addr", cfg.HTTPAddr)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if cfg.MigrateOnStart {
		if err := db.Migrate(ctx, pool); err != nil {
			return err
		}
	}

	types, err := gametypes.LoadEmbedded()
	if err != nil {
		return fmt.Errorf("load embedded game types: %w", err)
	}
	logger.Info("game types installed", "count", len(types.List()))
	for _, tp := range types.List() {
		logger.Info("game type", "id", tp.Manifest.ID, "version", tp.Manifest.Version, "name", tp.Manifest.Name)
	}

	files, err := storage.New(cfg.StorageDir)
	if err != nil {
		return err
	}

	svc := service.New(pool, cfg, types, files, logger)
	svc.InitRuntime()
	authSvc := auth.NewService(pool, cfg, logger)
	api := httpapi.NewServer(svc, authSvc, cfg, logger)

	outboxCtx, outboxCancel := context.WithCancel(context.Background())
	defer outboxCancel()
	go svc.RunOutbox(outboxCtx)

	if cfg.AutoRestore {
		go func() {
			rctx, rcancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer rcancel()
			svc.Runtime.RestoreAll(rctx)
			logger.Info("game runtime restore finished")
		}()
	}

	httpServer := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           api.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("http server listening", "addr", cfg.HTTPAddr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	select {
	case sig := <-sigCh:
		logger.Info("shutdown signal received", "signal", sig.String())
	case err := <-errCh:
		logger.Error("http server failed", "error", err.Error())
		// Still attempt graceful cleanup below.
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer shutdownCancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Warn("http shutdown error", "error", err.Error())
	}
	outboxCancel()
	svc.Runtime.Shutdown()
	logger.Info("shutdown complete")
	return nil
}
