package ticket

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/auth"
	"github.com/doenikoe/trudesk/internal/db"
)

func TestFullTextSearchAndFiltersIntegration(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping PostgreSQL search integration test")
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

	_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email IN ('p301-cust-a@example.com', 'p301-cust-b@example.com', 'p301-admin@example.com')`)
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM tickets WHERE subject LIKE 'P3-01 %'`)
		_, _ = pool.Exec(ctx, `DELETE FROM tags WHERE name = 'p301-network'`)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email IN ('p301-cust-a@example.com', 'p301-cust-b@example.com', 'p301-admin@example.com')`)
	}()

	var custAID, custBID, adminID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT 'p301-cust-a@example.com', 'p301custa', 'Cust A', $1, r.id, TRUE
		FROM roles r WHERE r.normalized = 'customer' RETURNING id::text
	`, pwHash).Scan(&custAID); err != nil {
		t.Fatalf("insert custA: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT 'p301-cust-b@example.com', 'p301custb', 'Cust B', $1, r.id, TRUE
		FROM roles r WHERE r.normalized = 'customer' RETURNING id::text
	`, pwHash).Scan(&custBID); err != nil {
		t.Fatalf("insert custB: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT 'p301-admin@example.com', 'p301admin', 'Admin', $1, r.id, TRUE
		FROM roles r WHERE r.normalized = 'admin' RETURNING id::text
	`, pwHash).Scan(&adminID); err != nil {
		t.Fatalf("insert admin: %v", err)
	}

	var highPrioID, lowPrioID, openStatusID, tagID string
	_ = pool.QueryRow(ctx, `SELECT id::text FROM ticket_priorities WHERE name = 'High' LIMIT 1`).Scan(&highPrioID)
	_ = pool.QueryRow(ctx, `SELECT id::text FROM ticket_priorities WHERE name = 'Low' LIMIT 1`).Scan(&lowPrioID)
	_ = pool.QueryRow(ctx, `SELECT id::text FROM ticket_statuses WHERE name = 'Open' LIMIT 1`).Scan(&openStatusID)
	if err := pool.QueryRow(ctx, `INSERT INTO tags (name) VALUES ('p301-network') RETURNING id::text`).Scan(&tagID); err != nil {
		t.Fatalf("insert tag: %v", err)
	}

	custA := auth.AuthenticatedUser{ID: custAID, RoleNormalized: "customer", IsActive: true}
	custB := auth.AuthenticatedUser{ID: custBID, RoleNormalized: "customer", IsActive: true}
	admin := auth.AuthenticatedUser{ID: adminID, RoleNormalized: "admin", IsAdmin: true, IsAgent: true, IsActive: true}

	svc := NewService(pool)

	t1, err := svc.Create(ctx, custA, CreateInput{
		Subject:    "P3-01 VPN Gateway Timeout",
		Issue:      "WireGuard handshake fails every morning in Jakarta office.",
		PriorityID: highPrioID,
		StatusID:   openStatusID,
		TagIDs:     []string{tagID},
	})
	if err != nil {
		t.Fatalf("create t1: %v", err)
	}
	if _, err := svc.Create(ctx, custA, CreateInput{
		Subject:    "P3-01 VPN Client Icon",
		Issue:      "Minor visual misalignment on the macOS menu bar.",
		PriorityID: lowPrioID,
		StatusID:   openStatusID,
	}); err != nil {
		t.Fatalf("create t2: %v", err)
	}

	// 1. Full-text search matches body keyword ("handshake") (UAT-06)
	res, err := svc.Search(ctx, admin, SearchFilter{Query: "handshake"})
	if err != nil || res.Total != 1 || res.Items[0].ID != t1.ID {
		t.Fatalf("full-text search 'handshake' unexpected: total=%d err=%v", res.Total, err)
	}

	// 2. Combined keyword + Priority + Status + Tag intersection
	nowAfter := time.Now().UTC().Add(-time.Hour)
	res, err = svc.Search(ctx, admin, SearchFilter{
		Query:        "VPN",
		PriorityID:   highPrioID,
		StatusID:     openStatusID,
		TagID:        tagID,
		CreatedAfter: &nowAfter,
	})
	if err != nil || res.Total != 1 || res.Items[0].ID != t1.ID {
		t.Fatalf("combined filter search unexpected: total=%d err=%v", res.Total, err)
	}

	// 3. Exact plain numeric UID lookup (with optional #)
	res, err = svc.Search(ctx, custA, SearchFilter{Query: "#" + strconv.FormatInt(t1.UID, 10)})
	if err != nil || res.Total != 1 || res.Items[0].ID != t1.ID {
		t.Fatalf("UID search unexpected: total=%d err=%v", res.Total, err)
	}

	// 4. Customer B cannot discover Customer A's ticket via search (UAT-04)
	resB, err := svc.Search(ctx, custB, SearchFilter{Query: "VPN"})
	if err != nil || resB.Total != 0 {
		t.Fatalf("UAT-04 violation: Customer B search returned %d tickets (err=%v)", resB.Total, err)
	}
}
