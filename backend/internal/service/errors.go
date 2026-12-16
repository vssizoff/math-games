package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"

	"mathgames/backend/internal/luaengine"
	"mathgames/backend/internal/runtime"
)

var pgxErrNoRows = pgx.ErrNoRows

// AppError is an error with a safe user-facing message and an HTTP status.
type AppError struct {
	Status  int
	Code    string
	Message string
	Details any
}

func (e *AppError) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

func newErr(status int, code, message string) *AppError {
	return &AppError{Status: status, Code: code, Message: message}
}

func BadRequest(code, message string) *AppError { return newErr(http.StatusBadRequest, code, message) }
func Unauthorized(message string) *AppError {
	if message == "" {
		message = "Требуется авторизация"
	}
	return newErr(http.StatusUnauthorized, "unauthorized", message)
}
func Forbidden(code, message string) *AppError { return newErr(http.StatusForbidden, code, message) }
func NotFound(code, message string) *AppError  { return newErr(http.StatusNotFound, code, message) }
func Conflict(code, message string) *AppError  { return newErr(http.StatusConflict, code, message) }
func Unprocessable(code, message string) *AppError {
	return newErr(http.StatusUnprocessableEntity, code, message)
}

// MapError converts lower-level errors into AppError values safe for the API.
func MapError(err error) error { return mapError(err) }

// mapError converts lower-level errors into AppError values safe for the API.
func mapError(err error) error {
	if err == nil {
		return nil
	}
	var app *AppError
	if errors.As(err, &app) {
		return app
	}
	var biz *luaengine.BusinessError
	if errors.As(err, &biz) {
		return Unprocessable("rejected", biz.Message)
	}
	var luaErr *luaengine.TechnicalError
	if errors.As(err, &luaErr) {
		if luaErr.Timeout {
			return newErr(http.StatusInternalServerError, "lua_timeout", "Игровая логика не ответила вовремя. Действие не применено.")
		}
		return newErr(http.StatusInternalServerError, "lua_error", "Внутренняя ошибка игровой логики. Действие не применено.")
	}
	var unavailable *runtime.RuntimeUnavailableError
	if errors.As(err, &unavailable) {
		return newErr(http.StatusConflict, "runtime_unavailable", "Игровая логика недоступна: "+unavailable.Message)
	}
	switch {
	case errors.Is(err, runtime.ErrGameFinished):
		return Conflict("game_finished", "Игра завершена, изменения недоступны")
	case errors.Is(err, runtime.ErrRevisionConflict):
		return Conflict("revision_conflict", "Состояние игры изменилось. Обновите данные и повторите действие.")
	case errors.Is(err, runtime.ErrNotRunning):
		return newErr(http.StatusServiceUnavailable, "runtime_not_running", "Игровой runtime ещё не готов")
	case errors.Is(err, runtime.ErrShuttingDown):
		return newErr(http.StatusServiceUnavailable, "shutting_down", "Сервис завершает работу")
	case errors.Is(err, pgx.ErrNoRows):
		return NotFound("not_found", "Объект не найден")
	case errors.Is(err, context.Canceled):
		return newErr(499, "canceled", "Запрос отменён")
	case errors.Is(err, context.DeadlineExceeded):
		return newErr(http.StatusGatewayTimeout, "timeout", "Превышено время ожидания")
	}
	return err
}
