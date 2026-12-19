package settings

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

type stubEmailSender struct {
	lastTo      string
	lastSubject string
}

func (s *stubEmailSender) Send(_ context.Context, to, subject, _ string) error {
	s.lastTo = to
	s.lastSubject = subject
	return nil
}

func TestAdminSettingsRBAC(t *testing.T) {
	h := NewHandler(nil, &stubEmailSender{})
	router := h.Router()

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
			req := httptest.NewRequest(http.MethodGet, "/types", nil)
			req = req.WithContext(auth.WithUser(req.Context(), tc.user))
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d", rec.Code, tc.want)
			}
		})
	}
}

func TestMasterDataAndSettingsIntegration(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping PostgreSQL settings integration test")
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
	sender := &stubEmailSender{}
	admin := auth.AuthenticatedUser{ID: "admin-id", RoleNormalized: "admin", IsAdmin: true, IsAgent: true, IsActive: true}
	router := NewHandler(svc, sender).Router()

	// Clean up test records
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM tickets WHERE subject = 'FK Guard Test Ticket'`)
		_, _ = pool.Exec(ctx, `DELETE FROM ticket_types WHERE name IN ('Test Hardware', 'Test Unused Type')`)
		_, _ = pool.Exec(ctx, `DELETE FROM ticket_priorities WHERE name = 'Test Critical'`)
		_, _ = pool.Exec(ctx, `DELETE FROM ticket_statuses WHERE name = 'Test Awaiting Vendor'`)
		_, _ = pool.Exec(ctx, `DELETE FROM tags WHERE name = 'test-vip'`)
		_, _ = pool.Exec(ctx, `DELETE FROM settings WHERE key IN ('general', 'smtp')`)
	}()

	// 1. Create Type, Priority, Status (with is_resolved), Tag
	tt, err := svc.CreateTicketType(ctx, "Test Hardware", false)
	if err != nil {
		t.Fatalf("CreateTicketType: %v", err)
	}
	prio, err := svc.CreateTicketPriority(ctx, TicketPriority{Name: "Test Critical", HTMLColor: "#ef4444", OverdueInMinutes: 60, SortOrder: 10})
	if err != nil {
		t.Fatalf("CreateTicketPriority: %v", err)
	}
	st, err := svc.CreateTicketStatus(ctx, TicketStatus{Name: "Test Awaiting Vendor", HTMLColor: "#f59e0b", SortOrder: 10, IsResolved: true})
	if err != nil {
		t.Fatalf("CreateTicketStatus: %v", err)
	}
	if !st.IsResolved {
		t.Fatalf("expected is_resolved = true")
	}
	tag, err := svc.CreateTag(ctx, "test-vip")
	if err != nil {
		t.Fatalf("CreateTag: %v", err)
	}

	// 2. Reference the type in a ticket -> Delete must return ErrInUse / HTTP 409 Conflict
	_, err = pool.Exec(ctx, `
		INSERT INTO tickets (subject, issue, owner_id, status_id, priority_id, type_id)
		SELECT 'FK Guard Test Ticket', 'Body', u.id, $1, $2, $3
		FROM users u WHERE u.email = 'admin@example.com' LIMIT 1
	`, st.ID, prio.ID, tt.ID)
	if err != nil {
		t.Fatalf("insert test ticket: %v", err)
	}

	if err := svc.DeleteTicketType(ctx, tt.ID); !errors.Is(err, ErrInUse) {
		t.Fatalf("expected ErrInUse deleting referenced ticket_type, got %v", err)
	}
	delReq := httptest.NewRequest(http.MethodDelete, "/types/"+tt.ID, nil)
	delReq = delReq.WithContext(auth.WithUser(delReq.Context(), admin))
	delRec := httptest.NewRecorder()
	router.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusConflict {
		t.Fatalf("DELETE referenced type status = %d, want 409", delRec.Code)
	}

	// Unreferenced tag deletes cleanly
	if err := svc.DeleteTag(ctx, tag.ID); err != nil {
		t.Fatalf("DeleteTag: %v", err)
	}

	// 3. General & SMTP settings round-trip + test email action
	if err := svc.SaveGeneralSettings(ctx, GeneralSettings{SiteTitle: "Acme Helpdesk", DefaultLocale: "en", TimeZone: "Asia/Jakarta"}); err != nil {
		t.Fatalf("SaveGeneralSettings: %v", err)
	}
	gotGen, err := svc.GetGeneralSettings(ctx)
	if err != nil || gotGen.SiteTitle != "Acme Helpdesk" {
		t.Fatalf("GetGeneralSettings: got=%+v err=%v", gotGen, err)
	}

	if err := svc.SaveSMTPSettings(ctx, SMTPSettings{Host: "localhost", Port: 1025, From: "support@example.com", Password: "secret", TLSMode: "none"}); err != nil {
		t.Fatalf("SaveSMTPSettings: %v", err)
	}

	testEmailReq := httptest.NewRequest(http.MethodPost, "/smtp/test", bytes.NewBufferString(`{"to":"ops@example.com"}`))
	testEmailReq = testEmailReq.WithContext(auth.WithUser(testEmailReq.Context(), admin))
	testEmailRec := httptest.NewRecorder()
	router.ServeHTTP(testEmailRec, testEmailReq)
	if testEmailRec.Code != http.StatusOK {
		t.Fatalf("POST /smtp/test status = %d, want 200", testEmailRec.Code)
	}
	if sender.lastTo != "ops@example.com" {
		t.Fatalf("expected test email to ops@example.com, got %q", sender.lastTo)
	}
}
