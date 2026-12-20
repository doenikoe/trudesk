package ticket

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/doenikoe/trudesk/internal/auth"
)

// Template represents a reusable ticket template stored in ticket_templates (UAT-11).
type Template struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Subject   string    `json:"subject"`
	Issue     string    `json:"issue"`
	TypeID    string    `json:"type_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func canManageTemplates(u auth.AuthenticatedUser) bool {
	return u.IsActive && (u.IsAdmin || strings.EqualFold(u.RoleNormalized, "supervisor"))
}

// ListTemplates returns all ticket templates sorted by name.
func (s *Service) ListTemplates(ctx context.Context) ([]Template, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, name, subject, issue, type_id::text, created_at, updated_at
		FROM ticket_templates
		ORDER BY name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]Template, 0)
	for rows.Next() {
		var tpl Template
		var typeID *string
		if err := rows.Scan(&tpl.ID, &tpl.Name, &tpl.Subject, &tpl.Issue, &typeID, &tpl.CreatedAt, &tpl.UpdatedAt); err != nil {
			return nil, err
		}
		if typeID != nil {
			tpl.TypeID = *typeID
		}
		items = append(items, tpl)
	}
	return items, rows.Err()
}

// GetTemplate fetches a single ticket template by ID.
func (s *Service) GetTemplate(ctx context.Context, id string) (Template, error) {
	var tpl Template
	var typeID *string
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, name, subject, issue, type_id::text, created_at, updated_at
		FROM ticket_templates
		WHERE id = $1
	`, id).Scan(&tpl.ID, &tpl.Name, &tpl.Subject, &tpl.Issue, &typeID, &tpl.CreatedAt, &tpl.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Template{}, ErrNotFound
		}
		return Template{}, err
	}
	if typeID != nil {
		tpl.TypeID = *typeID
	}
	return tpl, nil
}

// CreateTemplate creates a new ticket template (Admin/Supervisor only).
func (s *Service) CreateTemplate(ctx context.Context, actor auth.AuthenticatedUser, name, subject, issue, typeID string) (Template, error) {
	if !canManageTemplates(actor) {
		return Template{}, ErrForbidden
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return Template{}, fmt.Errorf("%w: template name is required", ErrInvalidInput)
	}

	var tpl Template
	var tid *string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO ticket_templates (name, subject, issue, type_id)
		VALUES ($1, $2, $3, $4)
		RETURNING id::text, name, subject, issue, type_id::text, created_at, updated_at
	`, name, strings.TrimSpace(subject), strings.TrimSpace(issue), nullableUUID(typeID)).Scan(
		&tpl.ID, &tpl.Name, &tpl.Subject, &tpl.Issue, &tid, &tpl.CreatedAt, &tpl.UpdatedAt,
	)
	if tid != nil {
		tpl.TypeID = *tid
	}
	return tpl, err
}

// DeleteTemplate removes a ticket template by ID (Admin/Supervisor only).
func (s *Service) DeleteTemplate(ctx context.Context, actor auth.AuthenticatedUser, id string) error {
	if !canManageTemplates(actor) {
		return ErrForbidden
	}
	ct, err := s.pool.Exec(ctx, `DELETE FROM ticket_templates WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// TemplatesRouter exposes ticket template read/selector and Admin/Supervisor CRUD routes.
func (h *Handler) TemplatesRouter() http.Handler {
	r := chi.NewRouter()
	r.Get("/", h.listTemplates)
	r.Get("/{id}", h.getTemplate)
	r.Post("/", h.createTemplate)
	r.Delete("/{id}", h.deleteTemplate)
	return r
}

func (h *Handler) listTemplates(w http.ResponseWriter, r *http.Request) {
	items, err := h.svc.ListTemplates(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (h *Handler) getTemplate(w http.ResponseWriter, r *http.Request) {
	item, err := h.svc.GetTemplate(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (h *Handler) createTemplate(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	var in struct {
		Name    string `json:"name"`
		Subject string `json:"subject"`
		Issue   string `json:"issue"`
		TypeID  string `json:"type_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	item, err := h.svc.CreateTemplate(r.Context(), user, in.Name, in.Subject, in.Issue, in.TypeID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (h *Handler) deleteTemplate(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if err := h.svc.DeleteTemplate(r.Context(), user, chi.URLParam(r, "id")); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
