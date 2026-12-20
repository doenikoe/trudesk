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

// StatusEvent is emitted after a ticket status transition commits, allowing SSE and SMTP hooks to react.
type StatusEvent struct {
	TicketID      string    `json:"ticket_id"`
	TicketUID     int64     `json:"ticket_uid"`
	ActorID       string    `json:"actor_id"`
	OldStatusID   string    `json:"old_status_id"`
	OldStatusName string    `json:"old_status_name"`
	NewStatusID   string    `json:"new_status_id"`
	NewStatusName string    `json:"new_status_name"`
	IsResolved    bool      `json:"is_resolved"`
	IsClosed      bool      `json:"is_closed"`
	OccurredAt    time.Time `json:"occurred_at"`
}

// StatusChangeHook is an optional callback invoked after a status transition succeeds.
type StatusChangeHook func(ctx context.Context, event StatusEvent)

// TransitionResult returns the updated ticket status metadata and appended audit entry.
type TransitionResult struct {
	TicketID   string       `json:"ticket_id"`
	StatusID   string       `json:"status_id"`
	StatusName string       `json:"status_name"`
	IsResolved bool         `json:"is_resolved"`
	IsClosed   bool         `json:"is_closed"`
	ClosedAt   *time.Time   `json:"closed_at,omitempty"`
	History    HistoryEntry `json:"history"`
}

// TransitionStatus moves a ticket to targetStatusID (UAT-05), records an immutable audit history entry,
// updates closed_at accordingly, and emits an optional StatusChangeHook after commit.
//   - Staff (Admin, Supervisor, Support Agent) with ticket access may transition to any status.
//   - Customers may only close (is_closed = true) their own tickets.
func (s *Service) TransitionStatus(ctx context.Context, actor auth.AuthenticatedUser, ticketID, targetStatusID string, hook StatusChangeHook) (TransitionResult, error) {
	targetStatusID = strings.TrimSpace(targetStatusID)
	if targetStatusID == "" {
		return TransitionResult{}, fmt.Errorf("%w: status_id is required", ErrInvalidInput)
	}

	if _, err := s.GetByID(ctx, actor, ticketID); err != nil {
		return TransitionResult{}, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return TransitionResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var uid int64
	var ownerID, oldStatusID, oldStatusName string
	err = tx.QueryRow(ctx, `
		SELECT t.uid, t.owner_id::text, t.status_id::text, ts.name
		FROM tickets t
		JOIN ticket_statuses ts ON ts.id = t.status_id
		WHERE t.id = $1
		FOR UPDATE OF t
	`, ticketID).Scan(&uid, &ownerID, &oldStatusID, &oldStatusName)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TransitionResult{}, ErrNotFound
		}
		return TransitionResult{}, err
	}

	var newStatusName string
	var isResolved, isClosed bool
	err = tx.QueryRow(ctx, `
		SELECT name, is_resolved, is_closed
		FROM ticket_statuses
		WHERE id = $1
	`, targetStatusID).Scan(&newStatusName, &isResolved, &isClosed)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TransitionResult{}, fmt.Errorf("%w: target status not found", ErrNotFound)
		}
		return TransitionResult{}, err
	}

	// Customers may only close their own tickets.
	if !isStaff(actor) {
		if actor.ID != ownerID || !isClosed {
			return TransitionResult{}, ErrForbidden
		}
	}

	var closedAt *time.Time
	if isClosed {
		err = tx.QueryRow(ctx, `
			UPDATE tickets
			SET status_id = $2, closed_at = COALESCE(closed_at, NOW()), updated_at = NOW()
			WHERE id = $1
			RETURNING closed_at
		`, ticketID, targetStatusID).Scan(&closedAt)
	} else {
		_, err = tx.Exec(ctx, `
			UPDATE tickets
			SET status_id = $2, closed_at = NULL, updated_at = NOW()
			WHERE id = $1
		`, ticketID, targetStatusID)
	}
	if err != nil {
		return TransitionResult{}, err
	}

	entry, err := RecordHistory(ctx, tx, ticketID, actor.ID, "status_changed", oldStatusName, newStatusName,
		fmt.Sprintf("Status changed from %s to %s", oldStatusName, newStatusName))
	if err != nil {
		return TransitionResult{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return TransitionResult{}, err
	}

	if hook != nil {
		hook(ctx, StatusEvent{
			TicketID:      ticketID,
			TicketUID:     uid,
			ActorID:       actor.ID,
			OldStatusID:   oldStatusID,
			OldStatusName: oldStatusName,
			NewStatusID:   targetStatusID,
			NewStatusName: newStatusName,
			IsResolved:    isResolved,
			IsClosed:      isClosed,
			OccurredAt:    time.Now().UTC(),
		})
	}

	return TransitionResult{
		TicketID:   ticketID,
		StatusID:   targetStatusID,
		StatusName: newStatusName,
		IsResolved: isResolved,
		IsClosed:   isClosed,
		ClosedAt:   closedAt,
		History:    entry,
	}, nil
}

// LifecycleRouter exposes ticket status transition endpoints.
func (h *Handler) LifecycleRouter(hook StatusChangeHook) http.Handler {
	r := chi.NewRouter()
	r.Post("/{id}/status", h.transitionStatus(hook))
	r.Patch("/{id}/status", h.transitionStatus(hook))
	return r
}

func (h *Handler) transitionStatus(hook StatusChangeHook) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}

		var in struct {
			StatusID string `json:"status_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}

		res, err := h.svc.TransitionStatus(r.Context(), user, chi.URLParam(r, "id"), in.StatusID, hook)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	}
}
