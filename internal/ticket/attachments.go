package ticket

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/doenikoe/trudesk/internal/auth"
	"github.com/doenikoe/trudesk/internal/storage"
)

// Attachment represents persisted metadata for a ticket attachment.
type Attachment struct {
	ID          string    `json:"id"`
	TicketID    string    `json:"ticket_id"`
	OwnerID     string    `json:"owner_id"`
	StorageKey  string    `json:"storage_key"`
	DisplayName string    `json:"display_name"`
	ContentType string    `json:"content_type"`
	SizeBytes   int64     `json:"size_bytes"`
	CreatedAt   time.Time `json:"created_at"`
}

// UploadAttachment validates access, MIME type, and size limit, persists the binary via store,
// and records metadata in ticket_attachments.
func (s *Service) UploadAttachment(ctx context.Context, actor auth.AuthenticatedUser, store storage.Store, ticketID, displayName, headerMIME string, r io.Reader, maxBytes int64) (Attachment, error) {
	if store == nil {
		return Attachment{}, errors.New("storage backend not configured")
	}
	if _, err := s.GetByID(ctx, actor, ticketID); err != nil {
		return Attachment{}, err
	}

	safeName := filepath.Base(strings.TrimSpace(displayName))
	if safeName == "" || safeName == "." {
		safeName = "attachment"
	}

	// Read first 512 bytes for MIME sniffing without losing stream content.
	sniffBuf := make([]byte, 512)
	n, err := io.ReadFull(r, sniffBuf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return Attachment{}, err
	}
	sniffBuf = sniffBuf[:n]
	if n == 0 {
		return Attachment{}, errors.New("empty file upload")
	}

	contentType, err := storage.DetectAndValidateMIME(sniffBuf, headerMIME)
	if err != nil {
		return Attachment{}, err
	}

	storageKey, err := storage.GenerateKey(safeName)
	if err != nil {
		return Attachment{}, err
	}

	combined := io.MultiReader(bytes.NewReader(sniffBuf), r)
	sizeBytes, err := store.Put(ctx, storageKey, combined, maxBytes)
	if err != nil {
		return Attachment{}, err
	}

	var att Attachment
	err = s.pool.QueryRow(ctx, `
		INSERT INTO ticket_attachments (ticket_id, owner_id, storage_key, display_name, content_type, size_bytes)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id::text, ticket_id::text, owner_id::text, storage_key, display_name, content_type, size_bytes, created_at
	`, ticketID, actor.ID, storageKey, safeName, contentType, sizeBytes).Scan(
		&att.ID, &att.TicketID, &att.OwnerID, &att.StorageKey,
		&att.DisplayName, &att.ContentType, &att.SizeBytes, &att.CreatedAt,
	)
	if err != nil {
		_ = store.Delete(ctx, storageKey)
		return Attachment{}, err
	}
	return att, nil
}

// ListAttachments returns attachment metadata for a ticket after enforcing RBAC / UAT-04.
func (s *Service) ListAttachments(ctx context.Context, actor auth.AuthenticatedUser, ticketID string) ([]Attachment, error) {
	if _, err := s.GetByID(ctx, actor, ticketID); err != nil {
		return nil, err
	}

	rows, err := s.pool.Query(ctx, `
		SELECT id::text, ticket_id::text, owner_id::text, storage_key, display_name, content_type, size_bytes, created_at
		FROM ticket_attachments
		WHERE ticket_id = $1
		ORDER BY created_at ASC, id ASC
	`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]Attachment, 0)
	for rows.Next() {
		var a Attachment
		if err := rows.Scan(&a.ID, &a.TicketID, &a.OwnerID, &a.StorageKey, &a.DisplayName, &a.ContentType, &a.SizeBytes, &a.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, a)
	}
	return items, rows.Err()
}

// OpenAttachment verifies the caller can access the parent ticket (UAT-04) and returns the stored file stream.
func (s *Service) OpenAttachment(ctx context.Context, actor auth.AuthenticatedUser, store storage.Store, ticketID, attachmentID string) (Attachment, io.ReadCloser, error) {
	if store == nil {
		return Attachment{}, nil, errors.New("storage backend not configured")
	}
	if _, err := s.GetByID(ctx, actor, ticketID); err != nil {
		return Attachment{}, nil, err
	}

	var att Attachment
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, ticket_id::text, owner_id::text, storage_key, display_name, content_type, size_bytes, created_at
		FROM ticket_attachments
		WHERE id = $1 AND ticket_id = $2
	`, attachmentID, ticketID).Scan(
		&att.ID, &att.TicketID, &att.OwnerID, &att.StorageKey,
		&att.DisplayName, &att.ContentType, &att.SizeBytes, &att.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Attachment{}, nil, ErrNotFound
		}
		return Attachment{}, nil, err
	}

	rc, err := store.Open(ctx, att.StorageKey)
	if err != nil {
		return Attachment{}, nil, err
	}
	return att, rc, nil
}

// AttachmentsRouter mounts attachment list, upload, and authorized download routes.
func (h *Handler) AttachmentsRouter(store storage.Store, maxUploadBytes int64) http.Handler {
	r := chi.NewRouter()
	r.Get("/{id}/attachments", h.listAttachments)
	r.Post("/{id}/attachments", h.uploadAttachment(store, maxUploadBytes))
	r.Get("/{id}/attachments/{attachmentID}/download", h.downloadAttachment(store))
	return r
}

func (h *Handler) listAttachments(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	items, err := h.svc.ListAttachments(r.Context(), user, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (h *Handler) uploadAttachment(store storage.Store, maxUploadBytes int64) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		if err := r.ParseMultipartForm(maxUploadBytes); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid multipart upload"})
			return
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "file field is required"})
			return
		}
		defer file.Close()

		att, err := h.svc.UploadAttachment(r.Context(), user, store, chi.URLParam(r, "id"), header.Filename, header.Header.Get("Content-Type"), file, maxUploadBytes)
		if err != nil {
			if errors.Is(err, storage.ErrInvalidFileType) || errors.Is(err, storage.ErrFileTooLarge) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, att)
	}
}

func (h *Handler) downloadAttachment(store storage.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		att, rc, err := h.svc.OpenAttachment(r.Context(), user, store, chi.URLParam(r, "id"), chi.URLParam(r, "attachmentID"))
		if err != nil {
			writeErr(w, err)
			return
		}
		defer rc.Close()

		w.Header().Set("Content-Type", att.ContentType)
		w.Header().Set("Content-Disposition", `attachment; filename="`+strings.ReplaceAll(att.DisplayName, `"`, "")+`"`)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Length", strconv.FormatInt(att.SizeBytes, 10))
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, rc)
	}
}
