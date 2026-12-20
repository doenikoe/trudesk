package ticket

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/doenikoe/trudesk/internal/auth"
)

// SearchFilter defines keyword and multi-criteria filtering for PostgreSQL ticket search (UAT-06).
type SearchFilter struct {
	Query         string
	StatusID      string
	PriorityID    string
	TypeID        string
	AssigneeID    string
	DepartmentID  string
	TagID         string
	CreatedAfter  *time.Time
	CreatedBefore *time.Time
	Limit         int
	Offset        int
}

// SearchResult wraps paginated search hits and total matching count.
type SearchResult struct {
	Items  []Ticket `json:"items"`
	Total  int      `json:"total"`
	Limit  int      `json:"limit"`
	Offset int      `json:"offset"`
}

// Search performs PostgreSQL full-text search (plainto_tsquery) combined with pg_trgm
// partial subject matching and optional plain numeric ticket UID lookup.
// Strictly enforces RBAC / Customer Isolation (UAT-04) on every query and never reads ticket_notes.
func (s *Service) Search(ctx context.Context, actor auth.AuthenticatedUser, filter SearchFilter) (SearchResult, error) {
	limit := filter.Limit
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	clauses := make([]string, 0, 10)
	args := make([]any, 0, 12)
	addArg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}

	// RBAC / Strict Customer Isolation (UAT-04)
	switch {
	case actor.IsAdmin || strings.EqualFold(actor.RoleNormalized, "supervisor"):
		// Full queue visibility
	case actor.IsAgent:
		pUser := addArg(actor.ID)
		clauses = append(clauses, fmt.Sprintf(`(
			t.owner_id = %s OR t.assignee_id = %s OR EXISTS (
				SELECT 1 FROM department_teams dt
				JOIN team_members tm ON tm.team_id = dt.team_id
				WHERE dt.department_id = t.department_id AND tm.user_id = %s
			)
		)`, pUser, pUser, pUser))
	default:
		// Customer role: search strictly own tickets only
		clauses = append(clauses, fmt.Sprintf("t.owner_id = %s", addArg(actor.ID)))
	}

	// Keyword search: tsvector (subject + issue) OR trigram ILIKE on subject OR exact plain numeric UID
	q := strings.TrimSpace(filter.Query)
	if q != "" {
		pQuery := addArg(q)
		pLike := addArg("%" + q + "%")
		uidStr := strings.TrimPrefix(q, "#")
		if uid, err := strconv.ParseInt(uidStr, 10, 64); err == nil && uid > 0 {
			pUID := addArg(uid)
			clauses = append(clauses, fmt.Sprintf("(t.search_vector @@ plainto_tsquery('english', %s) OR t.subject ILIKE %s OR t.uid = %s)", pQuery, pLike, pUID))
		} else {
			clauses = append(clauses, fmt.Sprintf("(t.search_vector @@ plainto_tsquery('english', %s) OR t.subject ILIKE %s)", pQuery, pLike))
		}
	}

	if v := strings.TrimSpace(filter.StatusID); v != "" {
		clauses = append(clauses, fmt.Sprintf("t.status_id = %s", addArg(v)))
	}
	if v := strings.TrimSpace(filter.PriorityID); v != "" {
		clauses = append(clauses, fmt.Sprintf("t.priority_id = %s", addArg(v)))
	}
	if v := strings.TrimSpace(filter.TypeID); v != "" {
		clauses = append(clauses, fmt.Sprintf("t.type_id = %s", addArg(v)))
	}
	if v := strings.TrimSpace(filter.AssigneeID); v != "" {
		clauses = append(clauses, fmt.Sprintf("t.assignee_id = %s", addArg(v)))
	}
	if v := strings.TrimSpace(filter.DepartmentID); v != "" {
		clauses = append(clauses, fmt.Sprintf("t.department_id = %s", addArg(v)))
	}
	if v := strings.TrimSpace(filter.TagID); v != "" {
		pTag := addArg(v)
		clauses = append(clauses, fmt.Sprintf("EXISTS (SELECT 1 FROM ticket_tags tt WHERE tt.ticket_id = t.id AND tt.tag_id = %s)", pTag))
	}
	if filter.CreatedAfter != nil {
		clauses = append(clauses, fmt.Sprintf("t.created_at >= %s", addArg(*filter.CreatedAfter)))
	}
	if filter.CreatedBefore != nil {
		clauses = append(clauses, fmt.Sprintf("t.created_at <= %s", addArg(*filter.CreatedBefore)))
	}

	where := ""
	if len(clauses) > 0 {
		where = "WHERE " + strings.Join(clauses, " AND ")
	}

	var total int
	countQuery := fmt.Sprintf("SELECT COUNT(*) FROM tickets t %s", where)
	if err := s.pool.QueryRow(ctx, countQuery, args...).Scan(&total); err != nil {
		return SearchResult{}, err
	}

	pLimit := addArg(limit)
	pOffset := addArg(offset)
	selectQuery := fmt.Sprintf(`
		SELECT t.id::text, t.uid, t.subject, t.issue, t.owner_id::text, t.assignee_id::text,
		       t.group_id::text, t.department_id::text, t.status_id::text, t.priority_id::text,
		       t.type_id::text, t.due_date, t.closed_at, t.created_at, t.updated_at
		FROM tickets t
		%s
		ORDER BY t.created_at DESC, t.uid DESC
		LIMIT %s OFFSET %s
	`, where, pLimit, pOffset)

	rows, err := s.pool.Query(ctx, selectQuery, args...)
	if err != nil {
		return SearchResult{}, err
	}
	defer rows.Close()

	items := make([]Ticket, 0)
	for rows.Next() {
		var t Ticket
		var assigneeID, groupID, deptID *string
		if err := rows.Scan(
			&t.ID, &t.UID, &t.Subject, &t.Issue, &t.OwnerID, &assigneeID,
			&groupID, &deptID, &t.StatusID, &t.PriorityID,
			&t.TypeID, &t.DueDate, &t.ClosedAt, &t.CreatedAt, &t.UpdatedAt,
		); err != nil {
			return SearchResult{}, err
		}
		if assigneeID != nil {
			t.AssigneeID = *assigneeID
		}
		if groupID != nil {
			t.GroupID = *groupID
		}
		if deptID != nil {
			t.DepartmentID = *deptID
		}
		t.TagIDs = make([]string, 0)
		items = append(items, t)
	}
	if err := rows.Err(); err != nil {
		return SearchResult{}, err
	}

	return SearchResult{
		Items:  items,
		Total:  total,
		Limit:  limit,
		Offset: offset,
	}, nil
}

// SearchRouter exposes the ticket full-text search endpoint.
func (h *Handler) SearchRouter() http.Handler {
	r := chi.NewRouter()
	r.Get("/search", h.search)
	return r
}

func (h *Handler) search(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))

	filter := SearchFilter{
		Query:        q.Get("q"),
		StatusID:     q.Get("status_id"),
		PriorityID:   q.Get("priority_id"),
		TypeID:       q.Get("type_id"),
		AssigneeID:   q.Get("assignee_id"),
		DepartmentID: q.Get("department_id"),
		TagID:        q.Get("tag_id"),
		Limit:        limit,
		Offset:       offset,
	}

	if afterStr := strings.TrimSpace(q.Get("created_after")); afterStr != "" {
		if ts, err := time.Parse(time.RFC3339, afterStr); err == nil {
			filter.CreatedAfter = &ts
		}
	}
	if beforeStr := strings.TrimSpace(q.Get("created_before")); beforeStr != "" {
		if ts, err := time.Parse(time.RFC3339, beforeStr); err == nil {
			filter.CreatedBefore = &ts
		}
	}

	res, err := h.svc.Search(r.Context(), user, filter)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
