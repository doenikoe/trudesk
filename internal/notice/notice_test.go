package notice

import (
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

func TestAdminNoticesRBAC(t *testing.T) {
	h := NewHandler(NewService(nil))
	router := h.AdminRouter()

	for _, tc := range []struct {
		name string
		user auth.AuthenticatedUser
		want int
	}{
		{"customer forbidden", auth.AuthenticatedUser{ID: "c1", RoleNormalized: "customer", IsActive: true}, http.StatusForbidden},
		{"agent forbidden", auth.AuthenticatedUser{ID: "a1", RoleNormalized: "support_agent", IsAgent: true, IsActive: true}, http.StatusForbidden},
		{"supervisor forbidden", auth.AuthenticatedUser{ID: "s1", RoleNormalized: "supervisor", IsAgent: true, IsActive: true}, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req = req.WithContext(auth.WithUser(req.Context(), tc.user))
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d", rec.Code, tc.want)
			}
		})
	}
}

func TestNoticesScheduleAndToggleIntegration(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping PostgreSQL notices integration test")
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
		_, _ = pool.Exec(ctx, `DELETE FROM notices WHERE title LIKE 'P4-02 %'`)
	}()

	svc := NewService(pool)
	now := time.Now().UTC()
	pastStart := now.Add(-time.Hour)
	futureEnd := now.Add(time.Hour)
	pastEnd := now.Add(-5 * time.Minute)

	// 1. Currently active scheduled notice (UAT-10)
	live, err := svc.Create(ctx, adminID, CreateInput{
		Title:    "P4-02 Live Maintenance",
		Message:  "System maintenance tonight.",
		IsActive: true,
		StartsAt: &pastStart,
		EndsAt:   &futureEnd,
	})
	if err != nil {
		t.Fatalf("create live notice: %v", err)
	}

	// 2. Expired notice (should NOT appear in ListActive)
	expired, err := svc.Create(ctx, adminID, CreateInput{
		Title:    "P4-02 Expired Outage",
		Message:  "Old outage.",
		IsActive: true,
		EndsAt:   &pastEnd,
	})
	if err != nil {
		t.Fatalf("create expired notice: %v", err)
	}

	active, err := svc.ListActive(ctx)
	if err != nil {
		t.Fatalf("ListActive: %v", err)
	}
	foundLive, foundExpired := false, false
	for _, n := range active {
		if n.ID == live.ID {
			foundLive = true
		}
		if n.ID == expired.ID {
			foundExpired = true
		}
	}
	if !foundLive || foundExpired {
		t.Fatalf("unexpected active notices: foundLive=%v foundExpired=%v", foundLive, foundExpired)
	}

	// 3. Deactivating live notice hides it immediately without restart
	if _, err := svc.SetActive(ctx, live.ID, false); err != nil {
		t.Fatalf("SetActive(false): %v", err)
	}
	activeAfter, err := svc.ListActive(ctx)
	if err != nil {
		t.Fatalf("ListActive after deactivate: %v", err)
	}
	for _, n := range activeAfter {
		if n.ID == live.ID {
			t.Fatalf("deactivated notice must stop appearing immediately")
		}
	}
}
