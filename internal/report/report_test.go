package report

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/auth"
	"github.com/doenikoe/trudesk/internal/db"
)

func TestReportRBACAndPDFOutput(t *testing.T) {
	h := NewHandler(NewService(nil))
	router := h.Router()

	for _, tc := range []struct {
		name string
		user auth.AuthenticatedUser
		want int
	}{
		{"customer forbidden", auth.AuthenticatedUser{ID: "c1", RoleNormalized: "customer", IsActive: true}, http.StatusForbidden},
		{"agent forbidden", auth.AuthenticatedUser{ID: "a1", RoleNormalized: "support_agent", IsAgent: true, IsActive: true}, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/summary", nil)
			req = req.WithContext(auth.WithUser(req.Context(), tc.user))
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d", rec.Code, tc.want)
			}
		})
	}

	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	pdf := RenderPDF(Summary{
		Period:     DateRange{From: &now, To: &now},
		Total:      10,
		Open:       4,
		Pending:    2,
		Resolved:   3,
		Closed:     1,
		ByPriority: []BreakdownItem{{Label: "High", Count: 5}},
		ByAgent:    []BreakdownItem{{Label: "Agent A", Count: 6}},
		ByTeam:     []BreakdownItem{{Label: "Tier 1", Count: 10}},
	})
	if !bytes.HasPrefix(pdf, []byte("%PDF-1.4")) || !bytes.Contains(pdf, []byte("Total: 10")) || !bytes.Contains(pdf, []byte("Agent A: 6")) {
		t.Fatalf("unexpected PDF output: %s", string(pdf))
	}
}

func TestReportSummaryIntegration(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping PostgreSQL report integration test")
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
		_, _ = pool.Exec(ctx, `DELETE FROM tickets WHERE subject LIKE 'P4-01 Report %'`)
	}()

	_, err = pool.Exec(ctx, `
		INSERT INTO tickets (subject, issue, owner_id, status_id, priority_id, type_id)
		SELECT 'P4-01 Report Open', 'Body', $1,
		       (SELECT id FROM ticket_statuses WHERE name = 'Open' LIMIT 1),
		       (SELECT id FROM ticket_priorities WHERE name = 'High' LIMIT 1),
		       (SELECT id FROM ticket_types WHERE is_default LIMIT 1)
	`, adminID)
	if err != nil {
		t.Fatalf("insert open ticket: %v", err)
	}

	svc := NewService(pool)
	sum, err := svc.GetSummary(ctx, DateRange{})
	if err != nil {
		t.Fatalf("GetSummary: %v", err)
	}
	if sum.Total < 1 || sum.Open < 1 {
		t.Fatalf("expected live counts >= 1, got %+v", sum)
	}
	pdf := RenderPDF(sum)
	if !bytes.HasPrefix(pdf, []byte("%PDF-1.4")) {
		t.Fatalf("expected valid PDF 1.4 header")
	}
}
