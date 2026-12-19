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

func TestFormatTicketNumber(t *testing.T) {
	if got := FormatTicketNumber(1001); got != "1001" {
		t.Fatalf("FormatTicketNumber(1001) = %q, want 1001", got)
	}
	if got := FormatSubjectTag(1001); got != "[#1001]" {
		t.Fatalf("FormatSubjectTag(1001) = %q, want [#1001]", got)
	}
}

func TestTicketValidationRejectsEmptyFields(t *testing.T) {
	h := NewHandler(NewService(nil))
	router := h.Router()
	user := auth.AuthenticatedUser{ID: "cust-1", RoleNormalized: "customer", IsActive: true}

	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(`{"subject":"","issue":"Help me"}`))
	req = req.WithContext(auth.WithUser(req.Context(), user))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST missing subject status = %d, want 400", rec.Code)
	}
}

func TestTicketCRUDAndIsolationIntegration(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping PostgreSQL ticket integration test")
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

	_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email IN ('tkt-cust-a@example.com', 'tkt-cust-b@example.com')`)
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM tickets WHERE subject LIKE 'P2-01 Test%' OR subject LIKE 'Updated P2-01%'`)
		_, _ = pool.Exec(ctx, `DELETE FROM tags WHERE name IN ('p2-01-tag-a', 'p2-01-tag-b')`)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email IN ('tkt-cust-a@example.com', 'tkt-cust-b@example.com')`)
	}()

	var custAID, custBID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT 'tkt-cust-a@example.com', 'tktcusta', 'Cust A', $1, r.id, TRUE
		FROM roles r WHERE r.normalized = 'customer' RETURNING id::text
	`, pwHash).Scan(&custAID); err != nil {
		t.Fatalf("insert custA: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT 'tkt-cust-b@example.com', 'tktcustb', 'Cust B', $1, r.id, TRUE
		FROM roles r WHERE r.normalized = 'customer' RETURNING id::text
	`, pwHash).Scan(&custBID); err != nil {
		t.Fatalf("insert custB: %v", err)
	}

	var tagAID, tagBID string
	if err := pool.QueryRow(ctx, `INSERT INTO tags (name) VALUES ('p2-01-tag-a') RETURNING id::text`).Scan(&tagAID); err != nil {
		t.Fatalf("insert tagA: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO tags (name) VALUES ('p2-01-tag-b') RETURNING id::text`).Scan(&tagBID); err != nil {
		t.Fatalf("insert tagB: %v", err)
	}

	custA := auth.AuthenticatedUser{ID: custAID, RoleNormalized: "customer", IsActive: true}
	custB := auth.AuthenticatedUser{ID: custBID, RoleNormalized: "customer", IsActive: true}

	svc := NewService(pool)

	// 1. Create ticket generates plain numeric uid >= 1001 and attaches tags (UAT-01)
	created, err := svc.Create(ctx, custA, CreateInput{
		Subject: "P2-01 Test Ticket",
		Issue:   "Cannot access billing invoice.",
		TagIDs:  []string{tagAID},
	})
	if err != nil {
		t.Fatalf("Create ticket: %v", err)
	}
	if created.UID < 1001 {
		t.Fatalf("expected plain numeric uid >= 1001, got %d", created.UID)
	}
	if len(created.TagIDs) != 1 || created.TagIDs[0] != tagAID {
		t.Fatalf("unexpected tags: %v", created.TagIDs)
	}

	// 2. Customer A sees own ticket; Customer B cannot list or open it (UAT-04)
	listA, err := svc.List(ctx, custA, ListFilter{})
	if err != nil || len(listA) != 1 || listA[0].ID != created.ID {
		t.Fatalf("Customer A list unexpected: len=%d err=%v", len(listA), err)
	}
	listB, err := svc.List(ctx, custB, ListFilter{})
	if err != nil || len(listB) != 0 {
		t.Fatalf("UAT-04 violation: Customer B should see 0 tickets, got %d (err=%v)", len(listB), err)
	}
	if _, err := svc.GetByID(ctx, custB, created.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("UAT-04 violation: Customer B GetByID should return ErrForbidden, got %v", err)
	}

	// 3. Update subject & replace tags
	newSubj := "Updated P2-01 Subject"
	updated, err := svc.Update(ctx, custA, created.ID, UpdateInput{
		Subject:     &newSubj,
		TagIDs:      []string{tagBID},
		ReplaceTags: true,
	})
	if err != nil {
		t.Fatalf("Update ticket: %v", err)
	}
	if updated.Subject != newSubj || len(updated.TagIDs) != 1 || updated.TagIDs[0] != tagBID {
		t.Fatalf("unexpected updated ticket: %+v", updated)
	}
}
