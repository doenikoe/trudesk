package realtime

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/auth"
	"github.com/doenikoe/trudesk/internal/db"
)

func TestHubUserIsolationAndSSEHeaders(t *testing.T) {
	hub := NewHub()
	chA, unsubA := hub.Subscribe("user-a")
	defer unsubA()
	chB, unsubB := hub.Subscribe("user-b")
	defer unsubB()

	hub.Publish("user-a", Event{Type: "notification", Payload: "hello-a"})

	select {
	case ev := <-chA:
		if ev.Payload != "hello-a" {
			t.Fatalf("unexpected event for user-a: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for user-a SSE event")
	}

	select {
	case ev := <-chB:
		t.Fatalf("user-b must NOT receive user-a event, got %+v", ev)
	default:
	}

	// Verify SSE endpoint streams retry directive and proper headers
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/stream", nil).WithContext(ctx)
	req = req.WithContext(auth.WithUser(req.Context(), auth.AuthenticatedUser{ID: "user-sse", IsActive: true}))
	rec := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		hub.ServeSSE(rec, req)
		close(done)
	}()

	time.Sleep(25 * time.Millisecond)
	hub.Publish("user-sse", Event{Type: "badge", Payload: map[string]int{"unread": 2}})
	time.Sleep(25 * time.Millisecond)
	cancel()
	<-done

	if ct := rec.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("Content-Type = %q, want text/event-stream", ct)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "retry: 3000") || !strings.Contains(body, "event: badge") {
		t.Fatalf("unexpected SSE stream body: %q", body)
	}
}

func TestNotificationsPersistenceAndNoteIsolationIntegration(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping PostgreSQL notifications integration test")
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

	_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email IN ('p302-cust@example.com', 'p302-agent@example.com')`)
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email IN ('p302-cust@example.com', 'p302-agent@example.com')`)
	}()

	var custID, agentID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT 'p302-cust@example.com', 'p302cust', 'Customer', $1, r.id, TRUE
		FROM roles r WHERE r.normalized = 'customer' RETURNING id::text
	`, pwHash).Scan(&custID); err != nil {
		t.Fatalf("insert cust: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT 'p302-agent@example.com', 'p302agent', 'Agent', $1, r.id, TRUE
		FROM roles r WHERE r.normalized = 'support_agent' RETURNING id::text
	`, pwHash).Scan(&agentID); err != nil {
		t.Fatalf("insert agent: %v", err)
	}

	hub := NewHub()
	chCust, unsubCust := hub.Subscribe(custID)
	defer unsubCust()
	chAgent, unsubAgent := hub.Subscribe(agentID)
	defer unsubAgent()

	svc := NewNotificationService(pool, hub)
	cust := auth.AuthenticatedUser{ID: custID, RoleNormalized: "customer", IsActive: true}
	agent := auth.AuthenticatedUser{ID: agentID, RoleNormalized: "support_agent", IsAgent: true, IsActive: true}

	// 1. Internal note notification strictly skips Customer even if passed as a candidate
	sent, err := svc.NotifyInternalNote(ctx, []string{custID, agentID}, "", "Internal Note", "Staff-only update")
	if err != nil {
		t.Fatalf("NotifyInternalNote: %v", err)
	}
	if sent != 1 {
		t.Fatalf("expected only 1 staff notification sent, got %d", sent)
	}
	select {
	case ev := <-chCust:
		t.Fatalf("Customer must NEVER receive internal note SSE event, got %+v", ev)
	default:
	}
	select {
	case <-chAgent:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for agent SSE notification")
	}

	// 2. Public notification persists for Customer, supports MarkRead & MarkAllRead
	n1, err := svc.CreateAndPush(ctx, custID, "", "Public Reply", "Agent replied to your ticket")
	if err != nil {
		t.Fatalf("CreateAndPush n1: %v", err)
	}
	if _, err := svc.CreateAndPush(ctx, custID, "", "Status Updated", "Ticket moved to Resolved"); err != nil {
		t.Fatalf("CreateAndPush n2: %v", err)
	}

	cnt, err := svc.UnreadCount(ctx, cust)
	if err != nil || cnt != 2 {
		t.Fatalf("expected 2 unread for customer, got %d (err=%v)", cnt, err)
	}

	// Agent cannot mark Customer's notification as read
	if err := svc.MarkRead(ctx, agent, n1.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound when agent marks customer notification read, got %v", err)
	}

	if err := svc.MarkRead(ctx, cust, n1.ID); err != nil {
		t.Fatalf("MarkRead n1: %v", err)
	}
	marked, err := svc.MarkAllRead(ctx, cust)
	if err != nil || marked != 1 {
		t.Fatalf("expected MarkAllRead=1, got %d (err=%v)", marked, err)
	}
	cnt, err = svc.UnreadCount(ctx, cust)
	if err != nil || cnt != 0 {
		t.Fatalf("expected 0 unread after MarkAllRead, got %d (err=%v)", cnt, err)
	}
}
