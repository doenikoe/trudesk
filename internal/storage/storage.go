package storage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

var (
	// ErrInvalidFileType is returned when the uploaded content type is not in the allowlist.
	ErrInvalidFileType = errors.New("disallowed file type")

	// ErrFileTooLarge is returned when an upload exceeds the configured size limit.
	ErrFileTooLarge = errors.New("file exceeds maximum allowed size")

	// ErrInvalidKey is returned when a storage key attempts path traversal or is empty.
	ErrInvalidKey = errors.New("invalid storage key")
)

// AllowedMIMETypes defines permitted attachment types (images, PDF, plain text/logs).
var AllowedMIMETypes = map[string]struct{}{
	"image/png":       {},
	"image/jpeg":      {},
	"image/gif":       {},
	"image/webp":      {},
	"application/pdf": {},
	"text/plain":      {},
	"text/csv":        {},
	"application/json": {},
}

// Store abstracts binary attachment storage (local disk or S3-compatible).
type Store interface {
	Put(ctx context.Context, key string, r io.Reader, sizeLimit int64) (int64, error)
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
}

// LocalStore persists files on disk under BaseDir using sanitized opaque keys.
type LocalStore struct {
	BaseDir string
}

// NewLocalStore creates a LocalStore and ensures BaseDir exists.
func NewLocalStore(baseDir string) (*LocalStore, error) {
	cleaned := filepath.Clean(strings.TrimSpace(baseDir))
	if cleaned == "" || cleaned == "." {
		return nil, errors.New("storage base directory is required")
	}
	abs, err := filepath.Abs(cleaned)
	if err != nil {
		return nil, fmt.Errorf("resolve storage path: %w", err)
	}
	if err := os.MkdirAll(abs, 0o750); err != nil {
		return nil, fmt.Errorf("create storage directory: %w", err)
	}
	return &LocalStore{BaseDir: abs}, nil
}

// GenerateKey returns a random opaque storage key preserving a safe lowercase extension.
func GenerateKey(displayName string) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate storage key: %w", err)
	}
	ext := strings.ToLower(filepath.Ext(filepath.Base(displayName)))
	if len(ext) > 10 || strings.ContainsAny(ext, `/\ `) {
		ext = ""
	}
	return hex.EncodeToString(b) + ext, nil
}

// DetectAndValidateMIME sniffs the first 512 bytes of data (or uses headerMIME for text logs)
// and validates against AllowedMIMETypes.
func DetectAndValidateMIME(sample []byte, headerMIME string) (string, error) {
	detected := http.DetectContentType(sample)
	if idx := strings.Index(detected, ";"); idx >= 0 {
		detected = strings.TrimSpace(detected[:idx])
	}
	if _, ok := AllowedMIMETypes[detected]; ok {
		return detected, nil
	}
	normHeader := strings.ToLower(strings.TrimSpace(headerMIME))
	if idx := strings.Index(normHeader, ";"); idx >= 0 {
		normHeader = strings.TrimSpace(normHeader[:idx])
	}
	if _, ok := AllowedMIMETypes[normHeader]; ok && strings.HasPrefix(detected, "text/") {
		return normHeader, nil
	}
	return "", fmt.Errorf("%w: %s", ErrInvalidFileType, detected)
}

func (s *LocalStore) resolvePath(key string) (string, error) {
	key = strings.TrimSpace(key)
	if key == "" || strings.Contains(key, "..") || strings.ContainsAny(key, `/\`) {
		return "", ErrInvalidKey
	}
	full := filepath.Join(s.BaseDir, key)
	rel, err := filepath.Rel(s.BaseDir, full)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", ErrInvalidKey
	}
	return full, nil
}

// Put writes r to disk enforcing sizeLimit bytes (if > 0).
func (s *LocalStore) Put(_ context.Context, key string, r io.Reader, sizeLimit int64) (int64, error) {
	full, err := s.resolvePath(key)
	if err != nil {
		return 0, err
	}

	tmp, err := os.CreateTemp(s.BaseDir, ".upload-*")
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		_ = tmp.Close()
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	var src io.Reader = r
	if sizeLimit > 0 {
		src = io.LimitReader(r, sizeLimit+1)
	}

	n, err := io.Copy(tmp, src)
	if err != nil {
		return 0, err
	}
	if sizeLimit > 0 && n > sizeLimit {
		return 0, ErrFileTooLarge
	}

	if err := tmp.Close(); err != nil {
		return 0, err
	}
	if err := os.Rename(tmpName, full); err != nil {
		return 0, err
	}
	cleanup = false
	return n, nil
}

// Open opens a stored file for reading.
func (s *LocalStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	full, err := s.resolvePath(key)
	if err != nil {
		return nil, err
	}
	return os.Open(full)
}

// Delete removes a stored file if present.
func (s *LocalStore) Delete(_ context.Context, key string) error {
	full, err := s.resolvePath(key)
	if err != nil {
		return err
	}
	if err := os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
