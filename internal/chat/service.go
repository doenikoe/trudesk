package chat

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/auth"
)

var (
	// ErrForbidden is returned when a non-participant or deactivated user attempts access.
	ErrForbidden = errors.New("forbidden")

	// ErrNotFound is returned when a conversation or target user does not exist.
	ErrNotFound = errors.New("not found")

	// ErrInvalidInput is returned when message body or recipient ID is invalid.
	ErrInvalidInput = errors.New("invalid input")
)

// Conversation represents a direct message thread summary for a participant.
type Conversation struct {
	ID          string    `json:"id"`
	UnreadCount int       `json:"unread_count"`
	UpdatedAt   time.Time `json:"updated_at"`
	CreatedAt   time.Time `json:"created_at"`
}

// Message represents a persisted direct message strictly isolated from tickets.
type Message struct {
	ID             string    `json:"id"`
	ConversationID string    `json:"conversation_id"`
	SenderID       string    `json:"sender_id"`
	Body           string    `json:"body"`
	CreatedAt      time.Time `json:"created_at"`
}

// MessageHook is invoked after a message is committed, enabling real-time delivery via SSE (internal/realtime).
type MessageHook func(ctx context.Context, msg Message, recipientIDs []string)

// Service manages 1-on-1 direct message conversations and unread tracking in PostgreSQL.
type Service struct {
	pool *pgxpool.Pool
}

// NewService creates a chat Service backed by pool.
func NewService(pool *pgxpool.Pool) *Service {
	return &Service{pool: pool}
}

func (s *Service) isParticipant(ctx context.Context, conversationID, userID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM conversation_participants
			WHERE conversation_id = $1 AND user_id = $2
		)
	`, conversationID, userID).Scan(&ok)
	return ok, err
}

func (s *Service) isActiveUser(ctx context.Context, userID string) (bool, error) {
	var active bool
	err := s.pool.QueryRow(ctx, `SELECT is_active FROM users WHERE id = $1`, userID).Scan(&active)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, ErrNotFound
		}
		return false, err
	}
	return active, nil
}

// StartDirectConversation finds or creates a 1-on-1 conversation between actor and peerID.
// Both users must be active.
func (s *Service) StartDirectConversation(ctx context.Context, actor auth.AuthenticatedUser, peerID string) (Conversation, error) {
	if !actor.IsActive {
		return Conversation{}, ErrForbidden
	}
	peerID = strings.TrimSpace(peerID)
	if peerID == "" || peerID == actor.ID {
		return Conversation{}, fmt.Errorf("%w: a different active recipient user is required", ErrInvalidInput)
	}

	active, err := s.isActiveUser(ctx, peerID)
	if err != nil {
		return Conversation{}, err
	}
	if !active {
		return Conversation{}, fmt.Errorf("%w: recipient user is deactivated", ErrInvalidInput)
	}

	// Reuse existing 1-on-1 conversation if present.
	var existing Conversation
	err = s.pool.QueryRow(ctx, `
		SELECT c.id::text, c.created_at, c.updated_at
		FROM conversations c
		WHERE (SELECT COUNT(*) FROM conversation_participants cp WHERE cp.conversation_id = c.id) = 2
		  AND EXISTS (SELECT 1 FROM conversation_participants cp1 WHERE cp1.conversation_id = c.id AND cp1.user_id = $1)
		  AND EXISTS (SELECT 1 FROM conversation_participants cp2 WHERE cp2.conversation_id = c.id AND cp2.user_id = $2)
		LIMIT 1
	`, actor.ID, peerID).Scan(&existing.ID, &existing.CreatedAt, &existing.UpdatedAt)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Conversation{}, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Conversation{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var conv Conversation
	if err := tx.QueryRow(ctx, `
		INSERT INTO conversations DEFAULT VALUES
		RETURNING id::text, created_at, updated_at
	`).Scan(&conv.ID, &conv.CreatedAt, &conv.UpdatedAt); err != nil {
		return Conversation{}, err
	}

	for _, uid := range []string{actor.ID, peerID} {
		if _, err := tx.Exec(ctx, `
			INSERT INTO conversation_participants (conversation_id, user_id)
			VALUES ($1, $2)
		`, conv.ID, uid); err != nil {
			return Conversation{}, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return Conversation{}, err
	}
	return conv, nil
}

// ListConversations returns conversations where actor is a participant, including unread counts.
func (s *Service) ListConversations(ctx context.Context, actor auth.AuthenticatedUser) ([]Conversation, error) {
	if !actor.IsActive {
		return nil, ErrForbidden
	}

	rows, err := s.pool.Query(ctx, `
		SELECT c.id::text, c.created_at, c.updated_at,
		       COUNT(m.id)::int AS unread_count
		FROM conversations c
		JOIN conversation_participants cp ON cp.conversation_id = c.id AND cp.user_id = $1
		LEFT JOIN messages m
		       ON m.conversation_id = c.id
		      AND m.sender_id <> $1
		      AND (cp.last_read_at IS NULL OR m.created_at > cp.last_read_at)
		GROUP BY c.id, c.created_at, c.updated_at
		ORDER BY c.updated_at DESC
	`, actor.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]Conversation, 0)
	for rows.Next() {
		var c Conversation
		if err := rows.Scan(&c.ID, &c.CreatedAt, &c.UpdatedAt, &c.UnreadCount); err != nil {
			return nil, err
		}
		items = append(items, c)
	}
	return items, rows.Err()
}

// SendMessage persists a message if actor is an active participant and fires an optional real-time hook.
func (s *Service) SendMessage(ctx context.Context, actor auth.AuthenticatedUser, conversationID, body string, hook MessageHook) (Message, error) {
	if !actor.IsActive {
		return Message{}, ErrForbidden
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return Message{}, fmt.Errorf("%w: message body is required", ErrInvalidInput)
	}

	// Double-check active status in PostgreSQL so recently deactivated users cannot send messages.
	active, err := s.isActiveUser(ctx, actor.ID)
	if err != nil || !active {
		return Message{}, ErrForbidden
	}

	ok, err := s.isParticipant(ctx, conversationID, actor.ID)
	if err != nil {
		return Message{}, err
	}
	if !ok {
		return Message{}, ErrForbidden
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Message{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var msg Message
	if err := tx.QueryRow(ctx, `
		INSERT INTO messages (conversation_id, sender_id, body)
		VALUES ($1, $2, $3)
		RETURNING id::text, conversation_id::text, sender_id::text, body, created_at
	`, conversationID, actor.ID, body).Scan(&msg.ID, &msg.ConversationID, &msg.SenderID, &msg.Body, &msg.CreatedAt); err != nil {
		return Message{}, err
	}

	if _, err := tx.Exec(ctx, `UPDATE conversations SET updated_at = NOW() WHERE id = $1`, conversationID); err != nil {
		return Message{}, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE conversation_participants SET last_read_at = $3
		WHERE conversation_id = $1 AND user_id = $2
	`, conversationID, actor.ID, msg.CreatedAt); err != nil {
		return Message{}, err
	}

	var recipients []string
	if hook != nil {
		rows, err := tx.Query(ctx, `
			SELECT user_id::text FROM conversation_participants
			WHERE conversation_id = $1 AND user_id <> $2
		`, conversationID, actor.ID)
		if err != nil {
			return Message{}, err
		}
		for rows.Next() {
			var uid string
			if err := rows.Scan(&uid); err != nil {
				rows.Close()
				return Message{}, err
			}
			recipients = append(recipients, uid)
		}
		rows.Close()
	}

	if err := tx.Commit(ctx); err != nil {
		return Message{}, err
	}

	if hook != nil {
		hook(ctx, msg, recipients)
	}
	return msg, nil
}

// ListMessages returns chronological messages in a conversation (participants only).
func (s *Service) ListMessages(ctx context.Context, actor auth.AuthenticatedUser, conversationID string) ([]Message, error) {
	if !actor.IsActive {
		return nil, ErrForbidden
	}
	ok, err := s.isParticipant(ctx, conversationID, actor.ID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrForbidden
	}

	rows, err := s.pool.Query(ctx, `
		SELECT id::text, conversation_id::text, sender_id::text, body, created_at
		FROM messages
		WHERE conversation_id = $1
		ORDER BY created_at ASC, id ASC
	`, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]Message, 0)
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.ConversationID, &m.SenderID, &m.Body, &m.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, m)
	}
	return items, rows.Err()
}

// MarkRead clears unread indicators for actor in conversationID.
func (s *Service) MarkRead(ctx context.Context, actor auth.AuthenticatedUser, conversationID string) error {
	if !actor.IsActive {
		return ErrForbidden
	}
	ct, err := s.pool.Exec(ctx, `
		UPDATE conversation_participants
		SET last_read_at = NOW()
		WHERE conversation_id = $1 AND user_id = $2
	`, conversationID, actor.ID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrForbidden
	}
	return nil
}
