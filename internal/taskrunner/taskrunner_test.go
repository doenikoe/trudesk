package taskrunner

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/auth"
	"github.com/doenikoe/trudesk/internal/db"
)

func TestRunnerGracefulShutdownAndErrorResilience(t *testing.T) {
	r := NewRunner(slog.Default())

	var runs atomic.Int32
	r.Register(Job{
		Name:     "counter_job",
		Interval: 20 * time.Millisecond,
		Run: func(_ context.Context) error {
			runs.Add(1)
			return nil
		},
	})
	r.Register(Job{
		Name:     "failing_job",
		Interval: 20 * time.Millisecond,
		Run: func(_ context.Context) error {
			return errors.New("temporary failure")
		},
	})
	r.Register(Job{
		Name:     "panicking_job",
		Interval: 20 * time.Millisecond,
		Run: func(_ context.Context) error {
			panic("boom")
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	r.Start(ctx)
	time.Sleep(65 * time.Millisecond)
	cancel()

	done := make(chan struct{})
	go func() {
		r.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Runner.Wait timed out after context cancel")
	}

	if runs.Load() < 1 {
		t.Fatalf("expected counter_job to run at least once, got %d", runs.Load())
	}
}

func TestOverdueCheckerAndCleanupIntegration(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping PostgreSQL taskrunner integration test")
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

	var adminID string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM users WHERE email = 'admin@example.com' LIMIT 1`).Scan(&adminID); err != nil {
		t.Fatalf("lookup admin: %v", err)
	}

	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM tickets WHERE subject LIKE 'P3-06 %'`)
		_, _ = pool.Exec(ctx, `DELETE FROM sessions WHERE token_hash LIKE 'p306-%'`)
		_, _ = pool.Exec(ctx, `DELETE FROM password_reset_tokens WHERE token_hash LIKE 'p306-%'`)
	}()

	// 1. Seed expired + active sessions and used/expired + valid reset tokens
	_, err = pool.Exec(ctx, `
		INSERT INTO sessions (token_hash, user_id, expires_at) VALUES
		('p306-expired-sess', $1, NOW() - INTERVAL '1 hour'),
		('p306-active-sess',  $1, NOW() + INTERVAL '2 hours')
	`, adminID)
	if err != nil {
		t.Fatalf("insert sessions: %v", err)
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO password_reset_tokens (user_id, token_hash, expires_at, used_at) VALUES
		($1, 'p306-expired-tok', NOW() - INTERVAL '10 minutes', NULL),
		($1, 'p306-used-tok',    NOW() + INTERVAL '1 hour', NOW()),
		($1, 'p306-valid-tok',   NOW() + INTERVAL '1 hour', NULL)
	`, adminID)
	if err != nil {
		t.Fatalf("insert reset tokens: %v", err)
	}

	cleaned, err := CleanupExpiredSessionsAndTokens(ctx, pool)
	if err != nil {
		t.Fatalf("CleanupExpiredSessionsAndTokens: %v", err)
	}
	if cleaned.ExpiredSessions < 1 || cleaned.ExpiredResetTokens < 2 {
		t.Fatalf("unexpected cleanup result: %+v", cleaned)
	}

	var activeSessCount, validTokCount int
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM sessions WHERE token_hash = 'p306-active-sess'`).Scan(&activeSessCount)
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM password_reset_tokens WHERE token_hash = 'p306-valid-tok'`).Scan(&validTokCount)
	if activeSessCount != 1 || validTokCount != 1 {
		t.Fatalf("active rows must remain untouched: sessions=%d tokens=%d", activeSessCount, validTokCount)
	}

	// 2. Seed one overdue Open ticket (Urgent = 120 min) and one fresh Open ticket
	var overdueID, freshID string
	err = pool.QueryRow(ctx, `
		INSERT INTO tickets (subject, issue, owner_id, status_id, priority_id, type_id, created_at)
		SELECT 'P3-06 Overdue Ticket', 'Too old', $1,
		       (SELECT id FROM ticket_statuses WHERE name = 'Open' LIMIT 1),
		       (SELECT id FROM ticket_priorities WHERE name = 'Urgent' LIMIT 1),
		       (SELECT id FROM ticket_types WHERE is_default LIMIT 1),
		       NOW() - INTERVAL '5 hours'
		RETURNING id::text
	`, adminID).Scan(&overdueID)
	if err != nil {
		t.Fatalf("insert overdue ticket: %v", err)
	}
	err = pool.QueryRow(ctx, `
		INSERT INTO tickets (subject, issue, owner_id, status_id, priority_id, type_id, created_at)
		SELECT 'P3-06 Fresh Ticket', 'Just created', $1,
		       (SELECT id FROM ticket_statuses WHERE name = 'Open' LIMIT 1),
		       (SELECT id FROM ticket_priorities WHERE name = 'Urgent' LIMIT 1),
		       (SELECT id FROM ticket_types WHERE is_default LIMIT 1),
		       NOW()
		RETURNING id::text
	`, adminID).Scan(&freshID)
	if err != nil {
		t.Fatalf("insert fresh ticket: %v", err)
	}

	var callbackCount int
	flagged, err := CheckOverdueTickets(ctx, pool, func(_ context.Context, _ OverdueTicket) {
		callbackCount++
	})
	if err != nil {
		t.Fatalf("CheckOverdueTickets: %v", err)
	}
	if len(flagged) < 1 || callbackCount != len(flagged) {
		t.Fatalf("expected overdue ticket flagged & callback fired, got flagged=%d cb=%d", len(flagged), callbackCount)
	}

	var overdueFlag, freshFlag bool
	_ = pool.QueryRow(ctx, `SELECT is_overdue FROM tickets WHERE id = $1`, overdueID).Scan(&overdueFlag)
	_ = pool.QueryRow(ctx, `SELECT is_overdue FROM tickets WHERE id = $1`, freshID).Scan(&freshFlag)
	if !overdueFlag || freshFlag {
		t.Fatalf("unexpected overdue flags: overdue=%v fresh=%v", overdueFlag, freshFlag)
	}

	// Keep unused import check happy when building auth-free tests
	_ = auth.SessionCookieName
}
