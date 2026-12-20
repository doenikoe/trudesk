package db

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// SeedOptions holds bootstrap admin credentials for initial seeding.
type SeedOptions struct {
	AdminEmail    string
	AdminPassword string
}

// Seed populates default roles, statuses, priorities, ticket types, and the initial Admin account.
// It is idempotent and fails fast if AdminPassword is empty.
func Seed(ctx context.Context, pool *pgxpool.Pool, opts SeedOptions) error {
	if strings.TrimSpace(opts.AdminPassword) == "" {
		return errors.New("ADMIN_PASSWORD must not be empty when seeding")
	}
	adminEmail := strings.TrimSpace(opts.AdminEmail)
	if adminEmail == "" {
		adminEmail = "admin@example.com"
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin seed tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 1. Default Roles
	roles := []struct {
		name        string
		normalized  string
		description string
		isAdmin     bool
		isAgent     bool
	}{
		{"Admin", "admin", "Full system administrator access", true, true},
		{"Supervisor", "supervisor", "Department supervision and reporting access", false, true},
		{"Support Agent", "support_agent", "Handle assigned and department tickets", false, true},
		{"Customer", "customer", "Submit and manage own tickets", false, false},
	}
	for _, r := range roles {
		if _, err := tx.Exec(ctx, `
			INSERT INTO roles (name, normalized, description, is_admin, is_agent)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (normalized) DO NOTHING
		`, r.name, r.normalized, r.description, r.isAdmin, r.isAgent); err != nil {
			return fmt.Errorf("seed role %s: %w", r.name, err)
		}
	}

	// 2. Default Ticket Statuses (including is_resolved for Resolved)
	statuses := []struct {
		name       string
		color      string
		sortOrder  int
		isResolved bool
		isClosed   bool
		isDefault  bool
	}{
		{"Open", "#2563eb", 1, false, false, true},
		{"Pending", "#d97706", 2, false, false, false},
		{"Resolved", "#16a34a", 3, true, false, false},
		{"Closed", "#64748b", 4, false, true, false},
	}
	for _, s := range statuses {
		if _, err := tx.Exec(ctx, `
			INSERT INTO ticket_statuses (name, html_color, sort_order, is_resolved, is_closed, is_default)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (name) DO UPDATE SET is_resolved = EXCLUDED.is_resolved
		`, s.name, s.color, s.sortOrder, s.isResolved, s.isClosed, s.isDefault); err != nil {
			return fmt.Errorf("seed status %s: %w", s.name, err)
		}
	}

	// 3. Default Ticket Priorities
	priorities := []struct {
		name      string
		color     string
		overdue   int
		sortOrder int
		isDefault bool
	}{
		{"Low", "#64748b", 2880, 1, false},
		{"Normal", "#2563eb", 1440, 2, true},
		{"High", "#d97706", 480, 3, false},
		{"Urgent", "#dc2626", 120, 4, false},
	}
	for _, p := range priorities {
		if _, err := tx.Exec(ctx, `
			INSERT INTO ticket_priorities (name, html_color, overdue_in_minutes, sort_order, is_default)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (name) DO NOTHING
		`, p.name, p.color, p.overdue, p.sortOrder, p.isDefault); err != nil {
			return fmt.Errorf("seed priority %s: %w", p.name, err)
		}
	}

	// 4. Default Ticket Types
	types := []struct {
		name      string
		isDefault bool
	}{
		{"Support", true},
		{"Bug", false},
		{"Feature Request", false},
		{"Incident", false},
	}
	for _, t := range types {
		if _, err := tx.Exec(ctx, `
			INSERT INTO ticket_types (name, is_default)
			VALUES ($1, $2)
			ON CONFLICT (name) DO NOTHING
		`, t.name, t.isDefault); err != nil {
			return fmt.Errorf("seed ticket type %s: %w", t.name, err)
		}
	}

	// 5. Initial Admin User (idempotent across both email and username unique constraints)
	passwordHash, err := HashPassword(opts.AdminPassword)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT $1, 'admin', 'System Administrator', $2, r.id, TRUE
		FROM roles r
		WHERE r.normalized = 'admin'
		ON CONFLICT DO NOTHING
	`, adminEmail, passwordHash); err != nil {
		return fmt.Errorf("seed admin user: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit seed tx: %w", err)
	}
	return nil
}
