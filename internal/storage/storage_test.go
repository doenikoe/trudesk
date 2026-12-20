package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestLocalStoreLifecycleAndGuards(t *testing.T) {
	store, err := NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}
	ctx := context.Background()

	// Path traversal rejected
	if _, err := store.Put(ctx, "../evil.txt", strings.NewReader("bad"), 1024); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("expected ErrInvalidKey for traversal, got %v", err)
	}

	// Oversized upload rejected
	if _, err := store.Put(ctx, "big.txt", bytes.NewReader(make([]byte, 20)), 10); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("expected ErrFileTooLarge, got %v", err)
	}

	// Valid put -> open -> delete
	key, err := GenerateKey("error.log")
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	n, err := store.Put(ctx, key, strings.NewReader("hello log"), 1024)
	if err != nil || n != 9 {
		t.Fatalf("Put failed: n=%d err=%v", n, err)
	}

	rc, err := store.Open(ctx, key)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	data, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(data) != "hello log" {
		t.Fatalf("unexpected content: %q", string(data))
	}

	if err := store.Delete(ctx, key); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
}

func TestDetectAndValidateMIME(t *testing.T) {
	mime, err := DetectAndValidateMIME([]byte("%PDF-1.4 sample"), "application/pdf")
	if err != nil || mime != "application/pdf" {
		t.Fatalf("expected application/pdf, got %q (err=%v)", mime, err)
	}

	mime, err = DetectAndValidateMIME([]byte("plain log line\n"), "text/plain")
	if err != nil || mime != "text/plain" {
		t.Fatalf("expected text/plain, got %q (err=%v)", mime, err)
	}

	// Executable/HTML rejected
	if _, err := DetectAndValidateMIME([]byte("<html><script>alert(1)</script></html>"), "text/html"); !errors.Is(err, ErrInvalidFileType) {
		t.Fatalf("expected ErrInvalidFileType for HTML, got %v", err)
	}
}
