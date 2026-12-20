package api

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
	"github.com/doenikoe/trudesk/internal/ticket"
)

func TestExtractTokenAndPagination(t *testing.T) {
	r1 := httptest.NewRequest(http.MethodGet, "/api/v1/tickets?page=2&limit=15", nil)
	r1.Header.Set("Authorization", "Bearer td_secret123")
	if got := ExtractToken(r1); got != "td_secret123" {
		t.Fatalf("ExtractToken Bearer = %q, want td_secret123", got)
	}
	page, limit, offset := ParsePagination(r1)
	if page != 2 || limit != 15 || offset != 15 {
		t.Fatalf("ParsePagination = (%d,%d,%d), want (2,15,15)", page, limit, offset)
	}

	r2 := httptest.NewRequest(http.MethodGet, "/api/v1/tickets", nil)
	r2.Header.Set("accesstoken", "td_legacy456")
	if got := ExtractToken(r2); got != "td_legacy456" {
		t.Fatalf("ExtractToken accesstoken = %q, want td_legacy456", got)
	}
}

func TestAPIv1TokensAndRBACIntegration(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping PostgreSQL API v1 integration test")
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

	_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email IN ('p305-cust@example.com', 'p305-agent@example.com')`)
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email IN ('p305-cust@example.com', 'p305-agent@example.com')`)
	}()

	var custID, agentID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT 'p305-cust@example.com', 'p305cust', 'Cust', $1, r.id, TRUE
		FROM roles r WHERE r.normalized = 'customer' RETURNING id::text
	`, pwHash).Scan(&custID); err != nil {
		t.Fatalf("insert cust: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT 'p305-agent@example.com', 'p305agent', 'Agent', $1, r.id, TRUE
		FROM roles r WHERE r.normalized = 'support_agent' RETURNING id::text
	`, pwHash).Scan(&agentID); err != nil {
		t.Fatalf("insert agent: %v", err)
	}

	tokenSvc := NewTokenService(pool)
	srv := NewServer(pool, tokenSvc, ticket.NewService(pool))
	router := srv.Router()

	// 1. Create Customer token & verify raw token is hashed in DB
	custRaw, custMeta, err := tokenSvc.Create(ctx, custID, "CLI Token", nil)
	if err != nil {
		t.Fatalf("Create customer token: %v", err)
	}
	var storedHash string
	if err := pool.QueryRow(ctx, `SELECT token_hash FROM api_tokens WHERE id = $1`, custMeta.ID).Scan(&storedHash); err != nil {
		t.Fatalf("query token_hash: %v", err)
	}
	if storedHash == custRaw || storedHash != auth.HashToken(custRaw) {
		t.Fatalf("expected SHA-256 token hash in DB, not plaintext")
	}

	// 2. Customer token can list statuses (200) but is blocked from /users (403)
	reqOK := httptest.NewRequest(http.MethodGet, "/statuses?page=1&limit=10", nil)
	reqOK.Header.Set("Authorization", "Bearer "+custRaw)
	recOK := httptest.NewRecorder()
	router.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("GET /statuses status = %d, want 200", recOK.Code)
	}

	reqUsers := httptest.NewRequest(http.MethodGet, "/users", nil)
	reqUsers.Header.Set("Authorization", "Bearer "+custRaw)
	recUsers := httptest.NewRecorder()
	router.ServeHTTP(recUsers, reqUsers)
	if recUsers.Code != http.StatusForbidden {
		t.Fatalf("customer GET /users status = %d, want 403", recUsers.Code)
	}

	// 3. Revoked token returns 401 Unauthorized
	if err := tokenSvc.Revoke(ctx, custID, custMeta.ID); err != nil {
		t.Fatalf("Revoke token: %v", err)
	}
	reqRevoked := httptest.NewRequest(http.MethodGet, "/statuses", nil)
	reqRevoked.Header.Set("Authorization", "Bearer "+custRaw)
	recRevoked := httptest.NewRecorder()
	router.ServeHTTP(recRevoked, reqRevoked)
	if recRevoked.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token status = %d, want 401", recRevoked.Code)
	}

	// 4. Expired token returns 401 Unauthorized
	past := time.Now().UTC().Add(-time.Hour)
	expRaw, _, err := tokenSvc.Create(ctx, agentID, "Expired", &past)
	if err != nil {
		t.Fatalf("Create expired token: %v", err)
	}
	reqExp := httptest.NewRequest(http.MethodGet, "/statuses", nil)
	reqExp.Header.Set("accesstoken", expRaw)
	recExp := httptest.NewRecorder()
	router.ServeHTTP(recExp, reqExp)
	if recExp.Code != http.StatusUnauthorized {
		t.Fatalf("expired token status = %d, want 401", recExp.Code)
	}
}
