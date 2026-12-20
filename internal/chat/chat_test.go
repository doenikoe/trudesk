package chat

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/auth"
	"github.com/doenikoe/trudesk/internal/db"
)

func TestDeactivatedUserBlocked(t *testing.T) {
	h := NewHandler(NewService(nil), nil)
	router := h.Router()
	inactive := auth.AuthenticatedUser{ID: "u-inactive", RoleNormalized: "support_agent", IsAgent: true, IsActive: false}

	req := httptest.NewRequest(http.MethodPost, "/conversations/c-1/messages", bytes.NewBufferString(`{"body":"hi"}`))
	req = req.WithContext(auth.WithUser(req.Context(), inactive))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("deactivated user POST message status = %d, want 403", rec.Code)
	}
}

func TestDirectMessagesIntegration(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping PostgreSQL direct messages integration test")
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	defer pool.Close()

	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatalf("MigrateUp: %v", err)
	}
	if err := db.Seed(ctx, pool, db.SeedOptions{
		AdminEmail:    "admin@example.com",
		AdminPassword: "InitialPassword!123",
	}); err != nil {
		t.Fatalf("Seed: %v", err)
	}

	pwHash, err := db.HashPassword("TestPass!123")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}

	_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email IN ('p206-a@example.com', 'p206-b@example.com', 'p206-c@example.com')`)
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email IN ('p206-a@example.com', 'p206-b@example.com', 'p206-c@example.com')`)
	}()

	insertUser := func(email, username string) string {
		var id string
		if err := pool.QueryRow(ctx, `
			INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
			SELECT $1, $2, $2, $3, r.id, TRUE
			FROM roles r WHERE r.normalized = 'support_agent' RETURNING id::text
		`, email, username, pwHash).Scan(&id); err != nil {
			t.Fatalf("insert %s: %v", email, err)
		}
		return id
	}

	idA := insertUser("p206-a@example.com", "p206a")
	idB := insertUser("p206-b@example.com", "p206b")
	idC := insertUser("p206-c@example.com", "p206c")

	userA := auth.AuthenticatedUser{ID: idA, RoleNormalized: "support_agent", IsAgent: true, IsActive: true}
	userB := auth.AuthenticatedUser{ID: idB, RoleNormalized: "support_agent", IsAgent: true, IsActive: true}
	userC := auth.AuthenticatedUser{ID: idC, RoleNormalized: "support_agent", IsAgent: true, IsActive: true}

	svc := NewService(pool)

	// 1. Start 1-on-1 conversation (idempotent reuse)
	conv, err := svc.StartDirectConversation(ctx, userA, idB)
	if err != nil {
		t.Fatalf("StartDirectConversation: %v", err)
	}
	defer func() { _, _ = pool.Exec(ctx, `DELETE FROM conversations WHERE id = $1`, conv.ID) }()

	conv2, err := svc.StartDirectConversation(ctx, userB, idA)
	if err != nil || conv2.ID != conv.ID {
		t.Fatalf("expected existing conversation reuse, got conv1=%s conv2=%s err=%v", conv.ID, conv2.ID, err)
	}

	// 2. Send message triggers real-time hook with recipient B
	var hookedMsg Message
	var hookedRecipients []string
	hook := func(_ context.Context, msg Message, recipients []string) {
		hookedMsg = msg
		hookedRecipients = recipients
	}

	msg, err := svc.SendMessage(ctx, userA, conv.ID, "Hey, can you check ticket #1001?", hook)
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if hookedMsg.ID != msg.ID || len(hookedRecipients) != 1 || hookedRecipients[0] != idB {
		t.Fatalf("unexpected hook invocation: msg=%+v recipients=%v", hookedMsg, hookedRecipients)
	}

	// 3. Unread count for B is 1, then clears to 0 after MarkRead
	convsB, err := svc.ListConversations(ctx, userB)
	if err != nil || len(convsB) != 1 || convsB[0].UnreadCount != 1 {
		t.Fatalf("expected 1 unread for B, got %+v (err=%v)", convsB, err)
	}
	if err := svc.MarkRead(ctx, userB, conv.ID); err != nil {
		t.Fatalf("MarkRead: %v", err)
	}
	convsB, err = svc.ListConversations(ctx, userB)
	if err != nil || convsB[0].UnreadCount != 0 {
		t.Fatalf("expected 0 unread for B after MarkRead, got %+v (err=%v)", convsB, err)
	}

	// 4. Non-participant C cannot read or send messages (ErrForbidden)
	if _, err := svc.ListMessages(ctx, userC, conv.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for non-participant ListMessages, got %v", err)
	}
	if _, err := svc.SendMessage(ctx, userC, conv.ID, "snooping", nil); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for non-participant SendMessage, got %v", err)
	}

	// 5. Deactivated user cannot send new messages even if cached context says active
	if _, err := pool.Exec(ctx, `UPDATE users SET is_active = FALSE WHERE id = $1`, idA); err != nil {
		t.Fatalf("deactivate userA: %v", err)
	}
	if _, err := svc.SendMessage(ctx, userA, conv.ID, "after deactivation", nil); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for deactivated sender, got %v", err)
	}
}
