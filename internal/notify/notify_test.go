package notify

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/db"
)

type captureTransport struct {
	mu   sync.Mutex
	sent []EmailMessage
	err  error
}

func (c *captureTransport) Send(_ context.Context, msg EmailMessage) error {
	if c.err != nil {
		return c.err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent = append(c.sent, msg)
	return nil
}

func TestRenderTemplatesAndEscaping(t *testing.T) {
	subj, txt, html, err := Render(TemplateData{
		Kind:      EventPublicReply,
		TicketUID: 1001,
		Subject:   "VPN Timeout\r\nBcc: evil@example.com",
		ActorName: "Agent A",
		Body:      "<script>alert(1)</script> Please restart client.",
		ActionURL: "https://helpdesk.example.com/tickets/1001",
	})
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	if !strings.HasPrefix(subj, "[#1001] New Reply:") {
		t.Fatalf("unexpected subject: %q", subj)
	}
	if strings.ContainsAny(subj, "\r\n") {
		t.Fatalf("subject must strip CR/LF: %q", subj)
	}
	if !strings.Contains(txt, "Please restart client.") {
		t.Fatalf("plain-text body missing message: %q", txt)
	}
	if strings.Contains(html, "<script>") {
		t.Fatalf("HTML body must escape script tags: %q", html)
	}
}

func TestDispatcherBlocksCustomerInternalNoteAndHandlesSMTPError(t *testing.T) {
	tr := &captureTransport{}
	d := NewDispatcher(tr, slog.Default(), 16)

	// Customer must NEVER receive internal note email
	ok := d.Enqueue(EmailMessage{
		To:             "customer@example.com",
		Subject:        "Internal Note",
		TextBody:       "SECRET",
		IsInternalNote: true,
		RecipientRole:  "customer",
	})
	if ok {
		t.Fatalf("expected internal note email to customer to be blocked")
	}

	// Staff reply email succeeds asynchronously (UAT-08)
	if err := d.EnqueueEvent("agent@example.com", "support_agent", TemplateData{
		Kind:      EventPublicReply,
		TicketUID: 1002,
		Subject:   "Billing Question",
		ActorName: "Customer A",
		Body:      "Here is the invoice screenshot.",
	}); err != nil {
		t.Fatalf("EnqueueEvent failed: %v", err)
	}
	d.Close()

	if len(tr.sent) != 1 || tr.sent[0].To != "agent@example.com" {
		t.Fatalf("unexpected sent emails: %+v", tr.sent)
	}

	// Failing SMTP transport must not panic or block callers
	failing := NewDispatcher(&captureTransport{err: errors.New("connection refused")}, slog.Default(), 4)
	if !failing.Enqueue(EmailMessage{To: "ops@example.com", Subject: "Test", TextBody: "Hi"}) {
		t.Fatalf("expected message to enqueue even when SMTP is down")
	}
	failing.Close()
}

func TestNotifyInternalNoteEmailSQLFilterIntegration(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping PostgreSQL notify integration test")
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

	_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email IN ('p303-cust@example.com', 'p303-agent@example.com')`)
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email IN ('p303-cust@example.com', 'p303-agent@example.com')`)
	}()

	var custID, agentID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT 'p303-cust@example.com', 'p303cust', 'Cust', $1, r.id, TRUE
		FROM roles r WHERE r.normalized = 'customer' RETURNING id::text
	`, pwHash).Scan(&custID); err != nil {
		t.Fatalf("insert cust: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT 'p303-agent@example.com', 'p303agent', 'Agent', $1, r.id, TRUE
		FROM roles r WHERE r.normalized = 'support_agent' RETURNING id::text
	`, pwHash).Scan(&agentID); err != nil {
		t.Fatalf("insert agent: %v", err)
	}

	tr := &captureTransport{}
	d := NewDispatcher(tr, slog.Default(), 16)
	sent, err := d.NotifyInternalNoteEmail(ctx, pool, []string{custID, agentID}, "Internal Note", "Staff only", "")
	d.Close()

	if err != nil {
		t.Fatalf("NotifyInternalNoteEmail: %v", err)
	}
	if sent != 1 || len(tr.sent) != 1 || tr.sent[0].To != "p303-agent@example.com" {
		t.Fatalf("expected only staff email sent, got sent=%d msgs=%+v", sent, tr.sent)
	}
}
