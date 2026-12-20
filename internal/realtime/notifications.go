package realtime

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/auth"
)

// ErrNotFound is returned when a notification does not exist or is not owned by the caller.
var ErrNotFound = errors.New("notification not found")

// Notification represents a persisted row in the notifications table.
type Notification struct {
	ID        string    `json:"id"`
	UserID    string    `json:"user_id"`
	TicketID  string    `json:"ticket_id,omitempty"`
	Title     string    `json:"title"`
	Message   string    `json:"message"`
	IsRead    bool      `json:"is_read"`
	CreatedAt time.Time `json:"created_at"`
}

// NotificationService persists in-app notifications in PostgreSQL and pushes live SSE updates.
type NotificationService struct {
	pool *pgxpool.Pool
	hub  *Hub
}

// NewNotificationService creates a NotificationService backed by pool and hub.
func NewNotificationService(pool *pgxpool.Pool, hub *Hub) *NotificationService {
	return &NotificationService{pool: pool, hub: hub}
}

func nullableUUID(v string) any {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" {
		return nil
	}
	return trimmed
}

// CreateAndPush stores a notification for userID and emits an SSE event strictly to that user.
func (s *NotificationService) CreateAndPush(ctx context.Context, userID, ticketID, title, message string) (Notification, error) {
	var n Notification
	var tid *string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO notifications (user_id, ticket_id, title, message, is_read)
		VALUES ($1, $2, $3, $4, FALSE)
		RETURNING id::text, user_id::text, ticket_id::text, title, message, is_read, created_at
	`, userID, nullableUUID(ticketID), strings.TrimSpace(title), strings.TrimSpace(message)).Scan(
		&n.ID, &n.UserID, &tid, &n.Title, &n.Message, &n.IsRead, &n.CreatedAt,
	)
	if err != nil {
		return Notification{}, err
	}
	if tid != nil {
		n.TicketID = *tid
	}

	if s.hub != nil {
		s.hub.Publish(userID, Event{
			Type:      "notification",
			Payload:   n,
			CreatedAt: n.CreatedAt,
		})
	}
	return n, nil
}

// NotifyInternalNote dispatches internal note notifications strictly to active staff members
// (Admin, Supervisor, Support Agent). Customers are filtered out at the SQL level so they can
// never receive SSE events or notification rows for ticket_notes.
func (s *NotificationService) NotifyInternalNote(ctx context.Context, candidateUserIDs []string, ticketID, title, message string) (int, error) {
	if len(candidateUserIDs) == 0 {
		return 0, nil
	}

	rows, err := s.pool.Query(ctx, `
		SELECT u.id::text
		FROM users u
		JOIN roles r ON r.id = u.role_id
		WHERE u.id::text = ANY($1)
		  AND u.is_active = TRUE
		  AND (r.is_admin = TRUE OR r.is_agent = TRUE)
	`, candidateUserIDs)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	var staffIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return 0, err
		}
		staffIDs = append(staffIDs, id)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}

	sent := 0
	for _, staffID := range staffIDs {
		if _, err := s.CreateAndPush(ctx, staffID, ticketID, title, message); err != nil {
			return sent, err
		}
		sent++
	}
	return sent, nil
}

// List returns notifications belonging strictly to actor.
func (s *NotificationService) List(ctx context.Context, actor auth.AuthenticatedUser, unreadOnly bool, limit int) ([]Notification, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}

	query := `
		SELECT id::text, user_id::text, ticket_id::text, title, message, is_read, created_at
		FROM notifications
		WHERE user_id = $1
	`
	if unreadOnly {
		query += " AND is_read = FALSE"
	}
	query += " ORDER BY created_at DESC, id DESC LIMIT $2"

	rows, err := s.pool.Query(ctx, query, actor.ID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]Notification, 0)
	for rows.Next() {
		var n Notification
		var tid *string
		if err := rows.Scan(&n.ID, &n.UserID, &tid, &n.Title, &n.Message, &n.IsRead, &n.CreatedAt); err != nil {
			return nil, err
		}
		if tid != nil {
			n.TicketID = *tid
		}
		items = append(items, n)
	}
	return items, rows.Err()
}

// UnreadCount returns the number of unread notifications for actor.
func (s *NotificationService) UnreadCount(ctx context.Context, actor auth.AuthenticatedUser) (int, error) {
	var count int
	err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*)::int FROM notifications WHERE user_id = $1 AND is_read = FALSE
	`, actor.ID).Scan(&count)
	return count, err
}

// MarkRead marks a single notification owned by actor as read.
func (s *NotificationService) MarkRead(ctx context.Context, actor auth.AuthenticatedUser, notificationID string) error {
	ct, err := s.pool.Exec(ctx, `
		UPDATE notifications SET is_read = TRUE
		WHERE id = $1 AND user_id = $2
	`, notificationID, actor.ID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// MarkAllRead marks every unread notification owned by actor as read.
func (s *NotificationService) MarkAllRead(ctx context.Context, actor auth.AuthenticatedUser) (int64, error) {
	ct, err := s.pool.Exec(ctx, `
		UPDATE notifications SET is_read = TRUE
		WHERE user_id = $1 AND is_read = FALSE
	`, actor.ID)
	if err != nil {
		return 0, err
	}
	return ct.RowsAffected(), nil
}
