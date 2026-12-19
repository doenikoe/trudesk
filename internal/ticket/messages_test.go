package ticket

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/auth"
	"github.com/doenikoe/trudesk/internal/db"
)

func TestNotesEndpointsBlockCustomer(t *testing.T) {
	h := NewHandler(NewService(nil))
	router := h.MessagesRouter()
	cust := auth.AuthenticatedUser{ID: "cust-1", RoleNormalized: "customer", IsActive: true}

	for _, tc := range []struct {
		method string
		body   string
	}{
		{http.MethodGet, ""},
		{http.MethodPost, `{"body":"Trying to read/write internal notes"}`},
	} {
		req := httptest.NewRequest(tc.method, "/tkt-1/notes", bytes.NewBufferString(tc.body))
		req = req.WithContext(auth.WithUser(req.Context(), cust))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s /notes for customer status = %d, want 403", tc.method, rec.Code)
		}
	}
}

func TestPublicRepliesVsInternalNotesHardIsolationIntegration(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping PostgreSQL replies/notes integration test")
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

	_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email IN ('p203-cust@example.com', 'p203-agent@example.com')`)
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM tickets WHERE subject = 'P2-03 Isolation Ticket'`)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email IN ('p203-cust@example.com', 'p203-agent@example.com')`)
	}()

	var custID, agentID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT 'p203-cust@example.com', 'p203cust', 'Customer', $1, r.id, TRUE
		FROM roles r WHERE r.normalized = 'customer' RETURNING id::text
	`, pwHash).Scan(&custID); err != nil {
		t.Fatalf("insert cust: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT 'p203-agent@example.com', 'p203agent', 'Agent', $1, r.id, TRUE
		FROM roles r WHERE r.normalized = 'support_agent' RETURNING id::text
	`, pwHash).Scan(&agentID); err != nil {
		t.Fatalf("insert agent: %v", err)
	}

	cust := auth.AuthenticatedUser{ID: custID, RoleNormalized: "customer", IsActive: true}
	agent := auth.AuthenticatedUser{ID: agentID, RoleNormalized: "support_agent", IsAgent: true, IsActive: true}

	svc := NewService(pool)
	tkt, err := svc.Create(ctx, cust, CreateInput{
		Subject: "P2-03 Isolation Ticket",
		Issue:   "Testing public reply vs internal note isolation.",
	})
	if err != nil {
		t.Fatalf("Create ticket: %v", err)
	}

	// Assign ticket to Agent so Agent has access
	if _, err := svc.Assign(ctx, agent, tkt.ID, AssignInput{AssigneeID: &agentID}); err != nil {
		t.Fatalf("Assign: %v", err)
	}

	const publicText = "Hello! We are looking into your issue."
	const secretNote = "INTERNAL_SECRET_DO_NOT_LEAK_TO_CUSTOMER"

	// 1. Agent posts a public reply -> visible to Customer (UAT-03)
	if _, err := svc.AddComment(ctx, agent, tkt.ID, publicText); err != nil {
		t.Fatalf("AddComment: %v", err)
	}

	// 2. Agent posts an internal note -> stored strictly in ticket_notes
	if _, err := svc.AddNote(ctx, agent, tkt.ID, secretNote); err != nil {
		t.Fatalf("AddNote: %v", err)
	}

	// 3. Customer sees only public reply in ListComments
	comments, err := svc.ListComments(ctx, cust, tkt.ID)
	if err != nil {
		t.Fatalf("ListComments (customer): %v", err)
	}
	if len(comments) != 1 || comments[0].Body != publicText {
		t.Fatalf("unexpected customer comments: %+v", comments)
	}

	// 4. Customer is strictly blocked from ListNotes and AddNote
	if _, err := svc.ListNotes(ctx, cust, tkt.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden on ListNotes for customer, got %v", err)
	}
	if _, err := svc.AddNote(ctx, cust, tkt.ID, "sneaky"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden on AddNote for customer, got %v", err)
	}

	// 5. Staff sees internal note via ListNotes
	notes, err := svc.ListNotes(ctx, agent, tkt.ID)
	if err != nil {
		t.Fatalf("ListNotes (agent): %v", err)
	}
	if len(notes) != 1 || notes[0].Body != secretNote {
		t.Fatalf("unexpected agent notes: %+v", notes)
	}

	// 6. Audit history visible to Customer must not leak internal note body
	history, err := svc.ListHistory(ctx, cust, tkt.ID)
	if err != nil {
		t.Fatalf("ListHistory (customer): %v", err)
	}
	for _, h := range history {
		if strings.Contains(h.Description, secretNote) || strings.Contains(h.NewValue, secretNote) {
			t.Fatalf("UAT-03 violation: internal note leaked into ticket_history: %+v", h)
		}
	}
}
