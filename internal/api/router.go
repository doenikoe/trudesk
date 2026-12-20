package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/auth"
	"github.com/doenikoe/trudesk/internal/ticket"
)

// Server wires all REST API v1 endpoints under /api/v1.
type Server struct {
	pool    *pgxpool.Pool
	tokens  *TokenService
	tickets *ticket.Service
}

// NewServer constructs an API v1 Server.
func NewServer(pool *pgxpool.Pool, tokens *TokenService, tickets *ticket.Service) *Server {
	return &Server{
		pool:    pool,
		tokens:  tokens,
		tickets: tickets,
	}
}

// Router mounts /api/v1 routes protected by RequireToken and existing RBAC/isolation rules.
func (s *Server) Router() http.Handler {
	r := chi.NewRouter()
	r.Use(RequireToken(s.tokens))

	// Personal API token management
	r.Get("/tokens", s.listTokens)
	r.Post("/tokens", s.createToken)
	r.Delete("/tokens/{id}", s.revokeToken)

	// Tickets, comments, notes (staff-only hard isolation), assignment, history, search
	tktHandler := ticket.NewHandler(s.tickets)
	r.Mount("/tickets", s.ticketsRouter(tktHandler))

	// Core lookup & organization resources (simple page/limit pagination)
	r.Get("/users", s.listUsers)
	r.Get("/groups", s.listSimpleTable("groups"))
	r.Get("/teams", s.listSimpleTable("teams"))
	r.Get("/departments", s.listSimpleTable("departments"))
	r.Get("/tags", s.listTags)
	r.Get("/priorities", s.listPriorities)
	r.Get("/statuses", s.listStatuses)
	r.Get("/types", s.listTypes)

	return r
}

func (s *Server) ticketsRouter(tktHandler *ticket.Handler) http.Handler {
	r := chi.NewRouter()
	r.Get("/", s.listTicketsPaginated)
	r.Mount("/", tktHandler.Router())
	r.Mount("/search", tktHandler.SearchRouter())
	r.Mount("/messages", tktHandler.MessagesRouter())
	r.Mount("/assign", tktHandler.AssignmentRouter())
	r.Mount("/lifecycle", tktHandler.LifecycleRouter(nil))
	return r
}

// ParsePagination parses simple ?page=1&limit=20 query parameters into SQL limit/offset.
func ParsePagination(r *http.Request) (page, limit, offset int) {
	page, _ = strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	limit, _ = strconv.Atoi(r.URL.Query().Get("limit"))
	if limit < 1 || limit > 100 {
		limit = 20
	}
	offset = (page - 1) * limit
	return page, limit, offset
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *Server) listTokens(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFromContext(r.Context())
	items, err := s.tokens.List(r.Context(), user.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) createToken(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFromContext(r.Context())
	var in struct {
		Label     string     `json:"label"`
		ExpiresAt *time.Time `json:"expires_at,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	raw, meta, err := s.tokens.Create(r.Context(), user.ID, in.Label, in.ExpiresAt)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"token": raw,
		"meta":  meta,
	})
}

func (s *Server) revokeToken(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFromContext(r.Context())
	if err := s.tokens.Revoke(r.Context(), user.ID, chi.URLParam(r, "id")); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listTicketsPaginated(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFromContext(r.Context())
	page, limit, offset := ParsePagination(r)
	q := r.URL.Query()
	res, err := s.tickets.Search(r.Context(), user, ticket.SearchFilter{
		Query:        q.Get("q"),
		StatusID:     q.Get("status_id"),
		PriorityID:   q.Get("priority_id"),
		TypeID:       q.Get("type_id"),
		AssigneeID:   q.Get("assignee_id"),
		DepartmentID: q.Get("department_id"),
		TagID:        q.Get("tag_id"),
		Limit:        limit,
		Offset:       offset,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"page":  page,
		"limit": limit,
		"total": res.Total,
		"items": res.Items,
	})
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFromContext(r.Context())
	if !user.IsAdmin && !user.IsAgent {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	page, limit, offset := ParsePagination(r)
	rows, err := s.pool.Query(r.Context(), `
		SELECT u.id::text, u.email, u.username, u.full_name, r.normalized, u.is_active
		FROM users u
		JOIN roles r ON r.id = u.role_id
		ORDER BY u.email ASC
		LIMIT $1 OFFSET $2
	`, limit, offset)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		return
	}
	defer rows.Close()

	type item struct {
		ID       string `json:"id"`
		Email    string `json:"email"`
		Username string `json:"username"`
		FullName string `json:"full_name"`
		Role     string `json:"role"`
		IsActive bool   `json:"is_active"`
	}
	items := make([]item, 0)
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.ID, &it.Email, &it.Username, &it.FullName, &it.Role, &it.IsActive); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
			return
		}
		items = append(items, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"page": page, "limit": limit, "items": items})
}

func (s *Server) listSimpleTable(table string) http.HandlerFunc {
	// Allowlist table names to prevent SQL injection.
	allowed := map[string]string{
		"groups":      "SELECT id::text, name, description FROM groups ORDER BY name ASC LIMIT $1 OFFSET $2",
		"teams":       "SELECT id::text, name, description FROM teams ORDER BY name ASC LIMIT $1 OFFSET $2",
		"departments": "SELECT id::text, name, description FROM departments ORDER BY name ASC LIMIT $1 OFFSET $2",
	}
	query := allowed[table]
	return func(w http.ResponseWriter, r *http.Request) {
		page, limit, offset := ParsePagination(r)
		rows, err := s.pool.Query(r.Context(), query, limit, offset)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
			return
		}
		defer rows.Close()

		type item struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			Description string `json:"description"`
		}
		items := make([]item, 0)
		for rows.Next() {
			var it item
			if err := rows.Scan(&it.ID, &it.Name, &it.Description); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
				return
			}
			items = append(items, it)
		}
		writeJSON(w, http.StatusOK, map[string]any{"page": page, "limit": limit, "items": items})
	}
}

func (s *Server) listTags(w http.ResponseWriter, r *http.Request) {
	page, limit, offset := ParsePagination(r)
	rows, err := s.pool.Query(r.Context(), `SELECT id::text, name FROM tags ORDER BY name ASC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		return
	}
	defer rows.Close()

	type item struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	items := make([]item, 0)
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.ID, &it.Name); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
			return
		}
		items = append(items, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"page": page, "limit": limit, "items": items})
}

func (s *Server) listPriorities(w http.ResponseWriter, r *http.Request) {
	page, limit, offset := ParsePagination(r)
	rows, err := s.pool.Query(r.Context(), `
		SELECT id::text, name, html_color, overdue_in_minutes, sort_order, is_default
		FROM ticket_priorities ORDER BY sort_order ASC, name ASC LIMIT $1 OFFSET $2
	`, limit, offset)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		return
	}
	defer rows.Close()

	type item struct {
		ID               string `json:"id"`
		Name             string `json:"name"`
		HTMLColor        string `json:"html_color"`
		OverdueInMinutes int    `json:"overdue_in_minutes"`
		SortOrder        int    `json:"sort_order"`
		IsDefault        bool   `json:"is_default"`
	}
	items := make([]item, 0)
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.ID, &it.Name, &it.HTMLColor, &it.OverdueInMinutes, &it.SortOrder, &it.IsDefault); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
			return
		}
		items = append(items, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"page": page, "limit": limit, "items": items})
}

func (s *Server) listStatuses(w http.ResponseWriter, r *http.Request) {
	page, limit, offset := ParsePagination(r)
	rows, err := s.pool.Query(r.Context(), `
		SELECT id::text, name, html_color, sort_order, is_resolved, is_closed, is_default
		FROM ticket_statuses ORDER BY sort_order ASC, name ASC LIMIT $1 OFFSET $2
	`, limit, offset)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		return
	}
	defer rows.Close()

	type item struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		HTMLColor  string `json:"html_color"`
		SortOrder  int    `json:"sort_order"`
		IsResolved bool   `json:"is_resolved"`
		IsClosed   bool   `json:"is_closed"`
		IsDefault  bool   `json:"is_default"`
	}
	items := make([]item, 0)
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.ID, &it.Name, &it.HTMLColor, &it.SortOrder, &it.IsResolved, &it.IsClosed, &it.IsDefault); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
			return
		}
		items = append(items, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"page": page, "limit": limit, "items": items})
}

func (s *Server) listTypes(w http.ResponseWriter, r *http.Request) {
	page, limit, offset := ParsePagination(r)
	rows, err := s.pool.Query(r.Context(), `
		SELECT id::text, name, is_default FROM ticket_types ORDER BY name ASC LIMIT $1 OFFSET $2
	`, limit, offset)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		return
	}
	defer rows.Close()

	type item struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		IsDefault bool   `json:"is_default"`
	}
	items := make([]item, 0)
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.ID, &it.Name, &it.IsDefault); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
			return
		}
		items = append(items, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"page": page, "limit": limit, "items": items})
}
