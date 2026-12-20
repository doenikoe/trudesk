package ticket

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

func TestTransitionStatusValidation(t *testing.T) {
	h := NewHandler(NewService(nil))
	router := h.LifecycleRouter(nil)
	user := auth.AuthenticatedUser{ID: "agent-1", RoleNormalized: "support_agent", IsAgent: true, IsActive: true}

	req := httptest.NewRequest(http.MethodPost, "/tkt-1/status", bytes.NewBufferString(`{"status_id":""}`))
	req = req.WithContext(auth.WithUser(req.Context(), user))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty status_id HTTP status = %d, want 400", rec.Code)
	}
}

func TestTicketLifecycleTransitionsIntegration(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping PostgreSQL lifecycle integration test")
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

	_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email IN ('p204-cust@example.com', 'p204-agent@example.com')`)
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM tickets WHERE subject = 'P2-04 Lifecycle Ticket'`)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email IN ('p204-cust@example.com', 'p204-agent@example.com')`)
	}()

	var custID, agentID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT 'p204-cust@example.com', 'p204cust', 'Customer', $1, r.id, TRUE
		FROM roles r WHERE r.normalized = 'customer' RETURNING id::text
	`, pwHash).Scan(&custID); err != nil {
		t.Fatalf("insert cust: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT 'p204-agent@example.com', 'p204agent', 'Agent', $1, r.id, TRUE
		FROM roles r WHERE r.normalized = 'support_agent' RETURNING id::text
	`, pwHash).Scan(&agentID); err != nil {
		t.Fatalf("insert agent: %v", err)
	}

	// Lookup seeded status IDs
	statusIDs := make(map[string]string)
	rows, err := pool.Query(ctx, `SELECT name, id::text FROM ticket_statuses`)
	if err != nil {
		t.Fatalf("query statuses: %v", err)
	}
	for rows.Next() {
		var name, id string
		if err := rows.Scan(&name, &id); err != nil {
			t.Fatalf("scan status: %v", err)
		}
		statusIDs[name] = id
	}
	rows.Close()

	cust := auth.AuthenticatedUser{ID: custID, RoleNormalized: "customer", IsActive: true}
	agent := auth.AuthenticatedUser{ID: agentID, RoleNormalized: "support_agent", IsAgent: true, IsActive: true}

	svc := NewService(pool)
	tkt, err := svc.Create(ctx, cust, CreateInput{
		Subject: "P2-04 Lifecycle Ticket",
		Issue:   "Testing Open -> Pending -> Resolved -> Closed.",
	})
	if err != nil {
		t.Fatalf("Create ticket: %v", err)
	}
	if _, err := svc.Assign(ctx, agent, tkt.ID, AssignInput{AssigneeID: &agentID}); err != nil {
		t.Fatalf("Assign: %v", err)
	}

	var events []StatusEvent
	hook := func(_ context.Context, ev StatusEvent) {
		events = append(events, ev)
	}

	// 1. Agent transitions: Open -> Pending -> Resolved (UAT-05)
	if _, err := svc.TransitionStatus(ctx, agent, tkt.ID, statusIDs["Pending"], hook); err != nil {
		t.Fatalf("transition to Pending: %v", err)
	}
	resResolved, err := svc.TransitionStatus(ctx, agent, tkt.ID, statusIDs["Resolved"], hook)
	if err != nil {
		t.Fatalf("transition to Resolved: %v", err)
	}
	if !resResolved.IsResolved || resResolved.ClosedAt != nil {
		t.Fatalf("unexpected Resolved result: %+v", resResolved)
	}

	// 2. Customer cannot transition to Pending (only Close allowed for Customer)
	if _, err := svc.TransitionStatus(ctx, cust, tkt.ID, statusIDs["Pending"], hook); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden when customer sets Pending, got %v", err)
	}

	// 3. Customer closes own resolved ticket -> closed_at populated
	resClosed, err := svc.TransitionStatus(ctx, cust, tkt.ID, statusIDs["Closed"], hook)
	if err != nil {
		t.Fatalf("customer closing own ticket failed: %v", err)
	}
	if !resClosed.IsClosed || resClosed.ClosedAt == nil {
		t.Fatalf("expected closed_at to be populated on Closed, got %+v", resClosed)
	}

	// 4. Hook emitted 3 events and ticket_history recorded all 3 status transitions
	if len(events) != 3 {
		t.Fatalf("expected 3 hook events, got %d", len(events))
	}
	history, err := svc.ListHistory(ctx, agent, tkt.ID)
	if err != nil {
		t.Fatalf("ListHistory: %v", err)
	}
	statusHistoryCount := 0
	for _, h := range history {
		if h.Action == "status_changed" {
			statusHistoryCount++
		}
	}
	if statusHistoryCount != 3 {
		t.Fatalf("expected 3 status_changed history records, got %d", statusHistoryCount)
	}
}
