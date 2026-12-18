package storage

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	_ "golang.org/x/image/webp"
)

// Store keeps uploaded files on a local directory (a persistent volume in containers).
type Store struct {
	dir string
}

func New(dir string) (*Store, error) {
	if dir == "" {
		return nil, errors.New("storage dir is empty")
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("create storage dir: %w", err)
	}
	return &Store{dir: dir}, nil
}

func (s *Store) path(gameID uuid.UUID, key string) (string, error) {
	if key == "" || strings.ContainsAny(key, `/\`) || strings.Contains(key, "..") || strings.HasPrefix(key, ".") {
		return "", errors.New("invalid storage key")
	}
	return filepath.Join(s.dir, gameID.String(), key), nil
}

// Save writes data under a new random storage key.
func (s *Store) Save(gameID uuid.UUID, key string, data []byte) error {
	p, err := s.path(gameID, key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// Open opens a stored file for reading.
func (s *Store) Open(gameID uuid.UUID, key string) (*os.File, error) {
	p, err := s.path(gameID, key)
	if err != nil {
		return nil, err
	}
	return os.Open(p)
}

// RemoveGame removes all stored files of a game; a missing directory is not an error.
func (s *Store) RemoveGame(gameID uuid.UUID) error {
	return os.RemoveAll(filepath.Join(s.dir, gameID.String()))
}

// Delete removes a stored file; missing files are not an error.
func (s *Store) Delete(gameID uuid.UUID, key string) error {
	p, err := s.path(gameID, key)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// DetectImage validates that data is a real PNG, JPEG or WebP image and returns
// its MIME type.
func DetectImage(data []byte) (string, bool) {
	if len(data) == 0 {
		return "", false
	}
	_, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", false
	}
	switch format {
	case "png":
		return "image/png", true
	case "jpeg":
		return "image/jpeg", true
	case "webp":
		return "image/webp", true
	default:
		return "", false
	}
}

// ReadLimited reads at most limit+1 bytes and reports whether the limit was exceeded.
func ReadLimited(r io.Reader, limit int64) ([]byte, bool, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > limit {
		return nil, true, nil
	}
	return data, false, nil
}
