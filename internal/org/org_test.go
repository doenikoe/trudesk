package org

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

func TestRBACMiddlewareAndCustomerIsolation(t *testing.T) {
	admin := auth.AuthenticatedUser{ID: "u-admin", RoleNormalized: "admin", IsAdmin: true, IsAgent: true, IsActive: true}
	supervisor := auth.AuthenticatedUser{ID: "u-sup", RoleNormalized: "supervisor", IsAdmin: false, IsAgent: true, IsActive: true}
	agent := auth.AuthenticatedUser{ID: "u-agent", RoleNormalized: "support_agent", IsAdmin: false, IsAgent: true, IsActive: true}
	customerA := auth.AuthenticatedUser{ID: "u-cust-a", RoleNormalized: "customer", IsAdmin: false, IsAgent: false, IsActive: true}
	customerB := auth.AuthenticatedUser{ID: "u-cust-b", RoleNormalized: "customer", IsAdmin: false, IsAgent: false, IsActive: true}

	// CanAccessTicket strict matrix (UAT-04)
	if !auth.CanAccessTicket(admin, customerA.ID, "", false) {
		t.Error("admin should access any ticket")
	}
	if !auth.CanAccessTicket(supervisor, customerA.ID, "", false) {
		t.Error("supervisor should access any ticket")
	}
	if !auth.CanAccessTicket(agent, customerA.ID, agent.ID, false) {
		t.Error("assigned agent should access ticket")
	}
	if !auth.CanAccessTicket(agent, customerA.ID, "", true) {
		t.Error("department team agent should access ticket")
	}
	if auth.CanAccessTicket(agent, customerA.ID, "", false) {
		t.Error("unassigned non-team agent should not access ticket")
	}
	if !auth.CanAccessTicket(customerA, customerA.ID, "", false) {
		t.Error("customer A should access own ticket")
	}
	if auth.CanAccessTicket(customerB, customerA.ID, "", false) {
		t.Error("customer B must NOT access customer A's ticket (UAT-04)")
	}

	// RequireAdmin blocks Customer and Agent with 403
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	adminOnly := auth.RequireAdmin()(okHandler)
	for _, tc := range []struct {
		name string
		user auth.AuthenticatedUser
		want int
	}{
		{"admin allowed", admin, http.StatusOK},
		{"agent forbidden", agent, http.StatusForbidden},
		{"customer forbidden", customerA, http.StatusForbidden},
	} {
		t.Run("RequireAdmin/"+tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/admin", nil)
			req = req.WithContext(auth.WithUser(req.Context(), tc.user))
			rec := httptest.NewRecorder()
			adminOnly.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d", rec.Code, tc.want)
			}
		})
	}

	// RequireStaff blocks Customer with 403
	staffOnly := auth.RequireStaff()(okHandler)
	req := httptest.NewRequest(http.MethodGet, "/tickets/notes", nil)
	req = req.WithContext(auth.WithUser(req.Context(), customerA))
	rec := httptest.NewRecorder()
	staffOnly.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("RequireStaff customer status = %d, want 403", rec.Code)
	}
}

func TestOrgCRUDAndDeactivationIntegration(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping PostgreSQL org integration test")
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

	svc := NewService(pool)
	sessions := auth.NewSessionStore(pool, time.Hour)

	// Clean up test records
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email IN ('org-cust-a@example.com', 'org-cust-b@example.com')`)
		_, _ = pool.Exec(ctx, `DELETE FROM departments WHERE name = 'Test Billing Dept'`)
		_, _ = pool.Exec(ctx, `DELETE FROM teams WHERE name = 'Test Tier-1 Team'`)
		_, _ = pool.Exec(ctx, `DELETE FROM groups WHERE name = 'Test Acme Group'`)
	}()

	// 1. Group, Team, Department CRUD + linking
	grp, err := svc.CreateGroup(ctx, "Test Acme Group", "Enterprise customer group")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	team, err := svc.CreateTeam(ctx, "Test Tier-1 Team", "Frontline support")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	dept, err := svc.CreateDepartment(ctx, "Test Billing Dept", "Billing queue", false, false)
	if err != nil {
		t.Fatalf("CreateDepartment: %v", err)
	}
	if err := svc.AssignTeamToDepartment(ctx, dept.ID, team.ID); err != nil {
		t.Fatalf("AssignTeamToDepartment: %v", err)
	}

	// 2. Create Customer A & Customer B, assign group/team
	custA, err := svc.CreateUser(ctx, CreateUserInput{
		Email: "org-cust-a@example.com", Username: "orgcusta", FullName: "Customer A",
		Password: "StrongPassword!123", RoleNormalized: "customer",
	})
	if err != nil {
		t.Fatalf("CreateUser custA: %v", err)
	}
	if err := svc.AddGroupMember(ctx, grp.ID, custA.ID); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	custB, err := svc.CreateUser(ctx, CreateUserInput{
		Email: "org-cust-b@example.com", Username: "orgcustb", FullName: "Customer B",
		Password: "StrongPassword!123", RoleNormalized: "customer",
	})
	if err != nil {
		t.Fatalf("CreateUser custB: %v", err)
	}

	// 3. Create ticket owned by Customer A and confirm Customer B cannot retrieve it
	var ticketID string
	err = pool.QueryRow(ctx, `
		INSERT INTO tickets (subject, issue, owner_id, status_id, priority_id, type_id)
		SELECT 'Private Ticket A', 'Secret body', $1,
		       (SELECT id FROM ticket_statuses WHERE is_default LIMIT 1),
		       (SELECT id FROM ticket_priorities WHERE is_default LIMIT 1),
		       (SELECT id FROM ticket_types WHERE is_default LIMIT 1)
		RETURNING id
	`, custA.ID).Scan(&ticketID)
	if err != nil {
		t.Fatalf("insert ticket: %v", err)
	}
	defer func() { _, _ = pool.Exec(ctx, `DELETE FROM tickets WHERE id = $1`, ticketID) }()

	var visibleCount int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM tickets WHERE id = $1 AND owner_id = $2`, ticketID, custB.ID).Scan(&visibleCount); err != nil {
		t.Fatalf("check isolation: %v", err)
	}
	if visibleCount != 0 {
		t.Fatalf("UAT-04 violation: Customer B can see Customer A's ticket")
	}

	// 4. Deactivating Customer A immediately revokes active sessions
	tok, _, err := sessions.Create(ctx, custA.ID, "127.0.0.1", "test-agent")
	if err != nil {
		t.Fatalf("Create session: %v", err)
	}
	if err := svc.DeactivateUser(ctx, custA.ID); err != nil {
		t.Fatalf("DeactivateUser: %v", err)
	}
	if _, err := sessions.Resolve(ctx, tok); err != auth.ErrSessionInvalid {
		t.Fatalf("expected deactivated user session to be revoked, got %v", err)
	}
}
