package ticket

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/doenikoe/trudesk/internal/auth"
)

// HistoryEntry represents an immutable audit log row in ticket_history.
type HistoryEntry struct {
	ID          string    `json:"id"`
	TicketID    string    `json:"ticket_id"`
	ActorID     string    `json:"actor_id,omitempty"`
	Action      string    `json:"action"`
	OldValue    string    `json:"old_value"`
	NewValue    string    `json:"new_value"`
	Description string    `json:"description"`
	CreatedAt   time.Time `json:"created_at"`
}

// AssignInput holds optional assignment updates for a ticket.
type AssignInput struct {
	AssigneeID   *string `json:"assignee_id,omitempty"`
	TeamID       *string `json:"team_id,omitempty"`
	DepartmentID *string `json:"department_id,omitempty"`
}

// AssignResult returns the updated assignment state and the history entries appended.
type AssignResult struct {
	TicketID     string         `json:"ticket_id"`
	AssigneeID   string         `json:"assignee_id,omitempty"`
	TeamID       string         `json:"team_id,omitempty"`
	DepartmentID string         `json:"department_id,omitempty"`
	History      []HistoryEntry `json:"history"`
}

// RecordHistory appends an immutable entry to ticket_history inside tx.
func RecordHistory(ctx context.Context, tx pgx.Tx, ticketID, actorID, action, oldValue, newValue, description string) (HistoryEntry, error) {
	var h HistoryEntry
	var actID *string
	err := tx.QueryRow(ctx, `
		INSERT INTO ticket_history (ticket_id, owner_id, action, old_value, new_value, description)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id::text, ticket_id::text, owner_id::text, action, old_value, new_value, description, created_at
	`, ticketID, nullableUUID(actorID), action, oldValue, newValue, description).Scan(
		&h.ID, &h.TicketID, &actID, &h.Action, &h.OldValue, &h.NewValue, &h.Description, &h.CreatedAt,
	)
	if actID != nil {
		h.ActorID = *actID
	}
	return h, err
}

// Assign assigns or reassigns a ticket's agent, team, and/or department (UAT-02)
// and records immutable audit history entries for every changed field.
// Only staff (Admin, Supervisor, Support Agent) may assign tickets.
func (s *Service) Assign(ctx context.Context, actor auth.AuthenticatedUser, ticketID string, in AssignInput) (AssignResult, error) {
	if !actor.IsAdmin && !actor.IsAgent {
		return AssignResult{}, ErrForbidden
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return AssignResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var curAssignee, curTeam, curDept *string
	var ownerID string
	err = tx.QueryRow(ctx, `
		SELECT owner_id::text, assignee_id::text, team_id::text, department_id::text
		FROM tickets
		WHERE id = $1
		FOR UPDATE
	`, ticketID).Scan(&ownerID, &curAssignee, &curTeam, &curDept)
	if err != nil {
		if err == pgx.ErrNoRows {
			return AssignResult{}, ErrNotFound
		}
		return AssignResult{}, err
	}

	oldAssignee := derefStr(curAssignee)
	oldTeam := derefStr(curTeam)
	oldDept := derefStr(curDept)

	newAssignee := oldAssignee
	newTeam := oldTeam
	newDept := oldDept
	if in.AssigneeID != nil {
		newAssignee = strings.TrimSpace(*in.AssigneeID)
	}
	if in.TeamID != nil {
		newTeam = strings.TrimSpace(*in.TeamID)
	}
	if in.DepartmentID != nil {
		newDept = strings.TrimSpace(*in.DepartmentID)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE tickets
		SET assignee_id = $2, team_id = $3, department_id = $4, updated_at = NOW()
		WHERE id = $1
	`, ticketID, nullableUUID(newAssignee), nullableUUID(newTeam), nullableUUID(newDept)); err != nil {
		return AssignResult{}, err
	}

	history := make([]HistoryEntry, 0, 3)
	if newAssignee != oldAssignee {
		entry, err := RecordHistory(ctx, tx, ticketID, actor.ID, "assign_agent", oldAssignee, newAssignee,
			fmt.Sprintf("Assignee changed from %q to %q", oldAssignee, newAssignee))
		if err != nil {
			return AssignResult{}, err
		}
		history = append(history, entry)
	}
	if newTeam != oldTeam {
		entry, err := RecordHistory(ctx, tx, ticketID, actor.ID, "assign_team", oldTeam, newTeam,
			fmt.Sprintf("Team changed from %q to %q", oldTeam, newTeam))
		if err != nil {
			return AssignResult{}, err
		}
		history = append(history, entry)
	}
	if newDept != oldDept {
		entry, err := RecordHistory(ctx, tx, ticketID, actor.ID, "assign_department", oldDept, newDept,
			fmt.Sprintf("Department changed from %q to %q", oldDept, newDept))
		if err != nil {
			return AssignResult{}, err
		}
		history = append(history, entry)
	}

	if err := tx.Commit(ctx); err != nil {
		return AssignResult{}, err
	}

	return AssignResult{
		TicketID:     ticketID,
		AssigneeID:   newAssignee,
		TeamID:       newTeam,
		DepartmentID: newDept,
		History:      history,
	}, nil
}

// ListHistory returns the immutable chronological audit timeline for a ticket.
// Enforces RBAC / strict Customer Isolation (UAT-04) via GetByID.
func (s *Service) ListHistory(ctx context.Context, actor auth.AuthenticatedUser, ticketID string) ([]HistoryEntry, error) {
	if _, err := s.GetByID(ctx, actor, ticketID); err != nil {
		return nil, err
	}

	rows, err := s.pool.Query(ctx, `
		SELECT id::text, ticket_id::text, owner_id::text, action, old_value, new_value, description, created_at
		FROM ticket_history
		WHERE ticket_id = $1
		ORDER BY created_at ASC, id ASC
	`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	entries := make([]HistoryEntry, 0)
	for rows.Next() {
		var h HistoryEntry
		var actID *string
		if err := rows.Scan(&h.ID, &h.TicketID, &actID, &h.Action, &h.OldValue, &h.NewValue, &h.Description, &h.CreatedAt); err != nil {
			return nil, err
		}
		if actID != nil {
			h.ActorID = *actID
		}
		entries = append(entries, h)
	}
	return entries, rows.Err()
}

// AssignmentRouter exposes assignment and read-only history endpoints.
// History records are strictly immutable (no PUT/PATCH/DELETE routes).
func (h *Handler) AssignmentRouter() http.Handler {
	r := chi.NewRouter()
	r.Post("/{id}/assign", h.assign)
	r.Get("/{id}/history", h.listHistory)
	return r
}

func (h *Handler) assign(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	var in AssignInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}

	res, err := h.svc.Assign(r.Context(), user, chi.URLParam(r, "id"), in)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) listHistory(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	entries, err := h.svc.ListHistory(r.Context(), user, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, entries)
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
