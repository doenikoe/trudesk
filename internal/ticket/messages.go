package ticket

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/doenikoe/trudesk/internal/auth"
)

// Comment represents a public reply stored strictly in ticket_comments.
// Visible to both authorized Customers and Staff.
type Comment struct {
	ID        string    `json:"id"`
	TicketID  string    `json:"ticket_id"`
	OwnerID   string    `json:"owner_id"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Note represents a private internal staff note stored strictly in ticket_notes.
// HARD ISOLATION: must never be exposed to Customers via any query, template, or endpoint.
type Note struct {
	ID        string    `json:"id"`
	TicketID  string    `json:"ticket_id"`
	OwnerID   string    `json:"owner_id"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func isStaff(user auth.AuthenticatedUser) bool {
	return user.IsActive && (user.IsAdmin || user.IsAgent)
}

// AddComment persists a public reply in ticket_comments and appends an immutable history record.
// Enforces RBAC / strict Customer Isolation (UAT-04) via GetByID.
func (s *Service) AddComment(ctx context.Context, actor auth.AuthenticatedUser, ticketID, body string) (Comment, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return Comment{}, fmt.Errorf("%w: reply body is required", ErrInvalidInput)
	}
	if _, err := s.GetByID(ctx, actor, ticketID); err != nil {
		return Comment{}, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Comment{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var c Comment
	err = tx.QueryRow(ctx, `
		INSERT INTO ticket_comments (ticket_id, owner_id, body)
		VALUES ($1, $2, $3)
		RETURNING id::text, ticket_id::text, owner_id::text, body, created_at, updated_at
	`, ticketID, actor.ID, body).Scan(&c.ID, &c.TicketID, &c.OwnerID, &c.Body, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return Comment{}, err
	}

	if _, err := RecordHistory(ctx, tx, ticketID, actor.ID, "comment_added", "", c.ID, "Public reply posted"); err != nil {
		return Comment{}, err
	}

	if _, err := tx.Exec(ctx, `UPDATE tickets SET updated_at = NOW() WHERE id = $1`, ticketID); err != nil {
		return Comment{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return Comment{}, err
	}
	return c, nil
}

// ListComments returns public replies for a ticket strictly from ticket_comments.
// Never joins or reads ticket_notes.
func (s *Service) ListComments(ctx context.Context, actor auth.AuthenticatedUser, ticketID string) ([]Comment, error) {
	if _, err := s.GetByID(ctx, actor, ticketID); err != nil {
		return nil, err
	}

	rows, err := s.pool.Query(ctx, `
		SELECT id::text, ticket_id::text, owner_id::text, body, created_at, updated_at
		FROM ticket_comments
		WHERE ticket_id = $1
		ORDER BY created_at ASC, id ASC
	`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]Comment, 0)
	for rows.Next() {
		var c Comment
		if err := rows.Scan(&c.ID, &c.TicketID, &c.OwnerID, &c.Body, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		items = append(items, c)
	}
	return items, rows.Err()
}

// AddNote persists an internal staff-only note in ticket_notes.
// Customers are strictly rejected with ErrForbidden.
// Note content is intentionally excluded from ticket_history descriptions to prevent leakage.
func (s *Service) AddNote(ctx context.Context, actor auth.AuthenticatedUser, ticketID, body string) (Note, error) {
	if !isStaff(actor) {
		return Note{}, ErrForbidden
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return Note{}, fmt.Errorf("%w: internal note body is required", ErrInvalidInput)
	}
	if _, err := s.GetByID(ctx, actor, ticketID); err != nil {
		return Note{}, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Note{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var n Note
	err = tx.QueryRow(ctx, `
		INSERT INTO ticket_notes (ticket_id, owner_id, body)
		VALUES ($1, $2, $3)
		RETURNING id::text, ticket_id::text, owner_id::text, body, created_at, updated_at
	`, ticketID, actor.ID, body).Scan(&n.ID, &n.TicketID, &n.OwnerID, &n.Body, &n.CreatedAt, &n.UpdatedAt)
	if err != nil {
		return Note{}, err
	}

	if _, err := RecordHistory(ctx, tx, ticketID, actor.ID, "note_added", "", "", "Internal note added"); err != nil {
		return Note{}, err
	}

	if _, err := tx.Exec(ctx, `UPDATE tickets SET updated_at = NOW() WHERE id = $1`, ticketID); err != nil {
		return Note{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return Note{}, err
	}
	return n, nil
}

// ListNotes returns internal staff-only notes strictly from ticket_notes.
// Customers are strictly rejected with ErrForbidden.
func (s *Service) ListNotes(ctx context.Context, actor auth.AuthenticatedUser, ticketID string) ([]Note, error) {
	if !isStaff(actor) {
		return nil, ErrForbidden
	}
	if _, err := s.GetByID(ctx, actor, ticketID); err != nil {
		return nil, err
	}

	rows, err := s.pool.Query(ctx, `
		SELECT id::text, ticket_id::text, owner_id::text, body, created_at, updated_at
		FROM ticket_notes
		WHERE ticket_id = $1
		ORDER BY created_at ASC, id ASC
	`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]Note, 0)
	for rows.Next() {
		var n Note
		if err := rows.Scan(&n.ID, &n.TicketID, &n.OwnerID, &n.Body, &n.CreatedAt, &n.UpdatedAt); err != nil {
			return nil, err
		}
		items = append(items, n)
	}
	return items, rows.Err()
}

// MessagesRouter exposes separate public reply (/comments) and staff-only note (/notes) routes.
func (h *Handler) MessagesRouter() http.Handler {
	r := chi.NewRouter()
	r.Get("/{id}/comments", h.listComments)
	r.Post("/{id}/comments", h.addComment)

	// Hard Isolation: /notes routes are strictly gated behind RequireStaff().
	r.Group(func(sr chi.Router) {
		sr.Use(auth.RequireStaff())
		sr.Get("/{id}/notes", h.listNotes)
		sr.Post("/{id}/notes", h.addNote)
	})
	return r
}

func (h *Handler) listComments(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	items, err := h.svc.ListComments(r.Context(), user, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (h *Handler) addComment(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	var in struct {
		Body string `json:"body"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	item, err := h.svc.AddComment(r.Context(), user, chi.URLParam(r, "id"), in.Body)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (h *Handler) listNotes(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	items, err := h.svc.ListNotes(r.Context(), user, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (h *Handler) addNote(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	var in struct {
		Body string `json:"body"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	item, err := h.svc.AddNote(r.Context(), user, chi.URLParam(r, "id"), in.Body)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}
