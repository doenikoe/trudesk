package ticket

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/auth"
	"github.com/doenikoe/trudesk/internal/db"
	"github.com/doenikoe/trudesk/internal/storage"
)

func TestAttachmentsAndTemplatesIntegration(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping PostgreSQL attachments/templates integration test")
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

	_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email IN ('p205-cust-a@example.com', 'p205-cust-b@example.com', 'p205-sup@example.com')`)
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM tickets WHERE subject = 'P2-05 Attachment Ticket'`)
		_, _ = pool.Exec(ctx, `DELETE FROM ticket_templates WHERE name = 'P2-05 VPN Template'`)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email IN ('p205-cust-a@example.com', 'p205-cust-b@example.com', 'p205-sup@example.com')`)
	}()

	var custAID, custBID, supID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT 'p205-cust-a@example.com', 'p205custa', 'Cust A', $1, r.id, TRUE
		FROM roles r WHERE r.normalized = 'customer' RETURNING id::text
	`, pwHash).Scan(&custAID); err != nil {
		t.Fatalf("insert custA: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT 'p205-cust-b@example.com', 'p205custb', 'Cust B', $1, r.id, TRUE
		FROM roles r WHERE r.normalized = 'customer' RETURNING id::text
	`, pwHash).Scan(&custBID); err != nil {
		t.Fatalf("insert custB: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT 'p205-sup@example.com', 'p205sup', 'Supervisor', $1, r.id, TRUE
		FROM roles r WHERE r.normalized = 'supervisor' RETURNING id::text
	`, pwHash).Scan(&supID); err != nil {
		t.Fatalf("insert supervisor: %v", err)
	}

	custA := auth.AuthenticatedUser{ID: custAID, RoleNormalized: "customer", IsActive: true}
	custB := auth.AuthenticatedUser{ID: custBID, RoleNormalized: "customer", IsActive: true}
	sup := auth.AuthenticatedUser{ID: supID, RoleNormalized: "supervisor", IsAgent: true, IsActive: true}

	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}

	svc := NewService(pool)
	tkt, err := svc.Create(ctx, custA, CreateInput{
		Subject: "P2-05 Attachment Ticket",
		Issue:   "See attached log file.",
	})
	if err != nil {
		t.Fatalf("Create ticket: %v", err)
	}

	// 1. Valid upload persists metadata & bytes
	att, err := svc.UploadAttachment(ctx, custA, store, tkt.ID, "debug.log", "text/plain", strings.NewReader("error=timeout\n"), 1024*1024)
	if err != nil {
		t.Fatalf("UploadAttachment: %v", err)
	}
	if att.DisplayName != "debug.log" || att.ContentType != "text/plain" {
		t.Fatalf("unexpected attachment: %+v", att)
	}

	// 2. Customer A can download; Customer B is blocked with ErrForbidden (UAT-04)
	_, rc, err := svc.OpenAttachment(ctx, custA, store, tkt.ID, att.ID)
	if err != nil {
		t.Fatalf("OpenAttachment (custA): %v", err)
	}
	content, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(content) != "error=timeout\n" {
		t.Fatalf("unexpected downloaded content: %q", string(content))
	}
	if _, _, err := svc.OpenAttachment(ctx, custB, store, tkt.ID, att.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for Customer B download, got %v", err)
	}

	// 3. Disallowed MIME type rejected
	if _, err := svc.UploadAttachment(ctx, custA, store, tkt.ID, "evil.html", "text/html", strings.NewReader("<html><script>x</script></html>"), 1024); !errors.Is(err, storage.ErrInvalidFileType) {
		t.Fatalf("expected ErrInvalidFileType, got %v", err)
	}

	// 4. Ticket templates CRUD (Supervisor allowed, Customer forbidden) (UAT-11)
	if _, err := svc.CreateTemplate(ctx, custA, "Blocked", "S", "I", ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for Customer CreateTemplate, got %v", err)
	}
	tpl, err := svc.CreateTemplate(ctx, sup, "P2-05 VPN Template", "VPN Access Issue", "Please attach your client log.", "")
	if err != nil {
		t.Fatalf("CreateTemplate: %v", err)
	}
	gotTpl, err := svc.GetTemplate(ctx, tpl.ID)
	if err != nil || gotTpl.Subject != "VPN Access Issue" {
		t.Fatalf("GetTemplate unexpected: %+v err=%v", gotTpl, err)
	}
	if err := svc.DeleteTemplate(ctx, sup, tpl.ID); err != nil {
		t.Fatalf("DeleteTemplate: %v", err)
	}
}
