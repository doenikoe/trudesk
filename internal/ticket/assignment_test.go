package ticket

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/auth"
	"github.com/doenikoe/trudesk/internal/db"
)

func TestAssignCustomerForbiddenAndHistoryImmutable(t *testing.T) {
	h := NewHandler(NewService(nil))
	router := h.AssignmentRouter()
	cust := auth.AuthenticatedUser{ID: "cust-1", RoleNormalized: "customer", IsActive: true}

	// Customer cannot assign tickets
	req := httptest.NewRequest(http.MethodPost, "/tkt-1/assign", bytes.NewBufferString(`{"assignee_id":"agent-1"}`))
	req = req.WithContext(auth.WithUser(req.Context(), cust))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("customer POST /assign status = %d, want 403", rec.Code)
	}

	// History cannot be modified or deleted via HTTP (405 Method Not Allowed)
	for _, method := range []string{http.MethodPut, http.MethodPatch, http.MethodDelete} {
		mReq := httptest.NewRequest(method, "/tkt-1/history", nil)
		mRec := httptest.NewRecorder()
		router.ServeHTTP(mRec, mReq)
		if mRec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s /history status = %d, want 405", method, mRec.Code)
		}
	}
}

func TestAssignmentAndAuditHistoryIntegration(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping PostgreSQL assignment integration test")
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

	_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email IN ('p202-cust@example.com', 'p202-agent@example.com', 'p202-sup@example.com')`)
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM tickets WHERE subject = 'P2-02 Assign Test Ticket'`)
		_, _ = pool.Exec(ctx, `DELETE FROM departments WHERE name = 'P2-02 Test Dept'`)
		_, _ = pool.Exec(ctx, `DELETE FROM teams WHERE name = 'P2-02 Test Team'`)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email IN ('p202-cust@example.com', 'p202-agent@example.com', 'p202-sup@example.com')`)
	}()

	var custID, agentID, supID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT 'p202-cust@example.com', 'p202cust', 'Customer', $1, r.id, TRUE
		FROM roles r WHERE r.normalized = 'customer' RETURNING id::text
	`, pwHash).Scan(&custID); err != nil {
		t.Fatalf("insert cust: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT 'p202-agent@example.com', 'p202agent', 'Agent A', $1, r.id, TRUE
		FROM roles r WHERE r.normalized = 'support_agent' RETURNING id::text
	`, pwHash).Scan(&agentID); err != nil {
		t.Fatalf("insert agent: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT 'p202-sup@example.com', 'p202sup', 'Supervisor', $1, r.id, TRUE
		FROM roles r WHERE r.normalized = 'supervisor' RETURNING id::text
	`, pwHash).Scan(&supID); err != nil {
		t.Fatalf("insert supervisor: %v", err)
	}

	var teamID, deptID string
	if err := pool.QueryRow(ctx, `INSERT INTO teams (name) VALUES ('P2-02 Test Team') RETURNING id::text`).Scan(&teamID); err != nil {
		t.Fatalf("insert team: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO departments (name) VALUES ('P2-02 Test Dept') RETURNING id::text`).Scan(&deptID); err != nil {
		t.Fatalf("insert dept: %v", err)
	}

	cust := auth.AuthenticatedUser{ID: custID, RoleNormalized: "customer", IsActive: true}
	sup := auth.AuthenticatedUser{ID: supID, RoleNormalized: "supervisor", IsAgent: true, IsActive: true}
	agent := auth.AuthenticatedUser{ID: agentID, RoleNormalized: "support_agent", IsAgent: true, IsActive: true}

	svc := NewService(pool)
	tkt, err := svc.Create(ctx, cust, CreateInput{
		Subject: "P2-02 Assign Test Ticket",
		Issue:   "Needs supervisor assignment.",
	})
	if err != nil {
		t.Fatalf("Create ticket: %v", err)
	}

	// Supervisor assigns ticket to Agent A, Team, and Department (UAT-02)
	res, err := svc.Assign(ctx, sup, tkt.ID, AssignInput{
		AssigneeID:   &agentID,
		TeamID:       &teamID,
		DepartmentID: &deptID,
	})
	if err != nil {
		t.Fatalf("Assign: %v", err)
	}
	if res.AssigneeID != agentID || res.TeamID != teamID || res.DepartmentID != deptID {
		t.Fatalf("unexpected assignment result: %+v", res)
	}
	if len(res.History) != 3 {
		t.Fatalf("expected 3 immutable history entries, got %d", len(res.History))
	}

	// Verify history timeline is readable by assigned Agent A
	timeline, err := svc.ListHistory(ctx, agent, tkt.ID)
	if err != nil {
		t.Fatalf("ListHistory: %v", err)
	}
	if len(timeline) != 3 {
		t.Fatalf("expected 3 history timeline rows, got %d", len(timeline))
	}
	for _, entry := range timeline {
		if entry.ActorID != supID || entry.NewValue == "" {
			t.Fatalf("unexpected history entry: %+v", entry)
		}
	}
}
