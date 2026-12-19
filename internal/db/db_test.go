package db

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMigrationsAndIdempotentSeed(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping PostgreSQL integration test")
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	defer pool.Close()

	// Ensure clean state -> Up -> Down -> Up
	if err := MigrateUp(ctx, pool); err != nil {
		t.Fatalf("initial MigrateUp failed: %v", err)
	}
	if err := MigrateDown(ctx, pool); err != nil {
		t.Fatalf("MigrateDown failed: %v", err)
	}
	if err := MigrateUp(ctx, pool); err != nil {
		t.Fatalf("second MigrateUp failed: %v", err)
	}

	// Verify all required core tables exist (including hard-isolated ticket_comments & ticket_notes)
	requiredTables := []string{
		"users", "roles", "role_permissions",
		"groups", "group_members", "teams", "team_members",
		"departments", "department_teams",
		"tickets", "ticket_statuses", "ticket_priorities", "ticket_types",
		"ticket_comments", "ticket_notes", "ticket_attachments", "ticket_history",
		"ticket_subscribers", "ticket_tags", "tags", "ticket_templates",
		"notices", "notifications", "settings", "sessions",
	}
	for _, tbl := range requiredTables {
		var exists bool
		err := pool.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM information_schema.tables
				WHERE table_schema = 'public' AND table_name = $1
			)
		`, tbl).Scan(&exists)
		if err != nil || !exists {
			t.Fatalf("expected table %q to exist (exists=%v, err=%v)", tbl, exists, err)
		}
	}

	// Fail-fast check when ADMIN_PASSWORD is empty
	if err := Seed(ctx, pool, SeedOptions{AdminEmail: "admin@example.com", AdminPassword: ""}); err == nil {
		t.Fatalf("expected Seed to fail when ADMIN_PASSWORD is empty")
	}

	// Idempotent seed check (run twice)
	opts := SeedOptions{AdminEmail: "admin@example.com", AdminPassword: "TestStrongPassword!123"}
	if err := Seed(ctx, pool, opts); err != nil {
		t.Fatalf("first Seed failed: %v", err)
	}
	if err := Seed(ctx, pool, opts); err != nil {
		t.Fatalf("second Seed (idempotency) failed: %v", err)
	}

	var roleCount, statusCount, priorityCount, typeCount, adminCount int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM roles`).Scan(&roleCount); err != nil {
		t.Fatalf("count roles: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM ticket_statuses`).Scan(&statusCount); err != nil {
		t.Fatalf("count statuses: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM ticket_priorities`).Scan(&priorityCount); err != nil {
		t.Fatalf("count priorities: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM ticket_types`).Scan(&typeCount); err != nil {
		t.Fatalf("count types: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM users WHERE email = $1`, opts.AdminEmail).Scan(&adminCount); err != nil {
		t.Fatalf("count admin user: %v", err)
	}

	if roleCount != 4 || statusCount != 4 || priorityCount != 4 || typeCount != 4 || adminCount != 1 {
		t.Fatalf("unexpected seeded counts: roles=%d statuses=%d priorities=%d types=%d admin=%d",
			roleCount, statusCount, priorityCount, typeCount, adminCount)
	}
}
