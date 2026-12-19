package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/db"
)

func TestVerifyPassword(t *testing.T) {
	hash, err := db.HashPassword("StrongPassword!123")
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}

	ok, err := VerifyPassword("StrongPassword!123", hash)
	if err != nil || !ok {
		t.Fatalf("expected valid password to pass (ok=%v, err=%v)", ok, err)
	}

	ok, err = VerifyPassword("WrongPassword", hash)
	if err != nil || ok {
		t.Fatalf("expected wrong password to fail (ok=%v, err=%v)", ok, err)
	}
}

func TestCSRFMiddleware(t *testing.T) {
	handler := CSRFMiddleware(false)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// 1. GET issues CSRF cookie
	getReq := httptest.NewRequest(http.MethodGet, "/login", nil)
	getRec := httptest.NewRecorder()
	handler.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", getRec.Code)
	}
	var csrfCookie *http.Cookie
	for _, c := range getRec.Result().Cookies() {
		if c.Name == CSRFCookieName {
			csrfCookie = c
		}
	}
	if csrfCookie == nil || csrfCookie.Value == "" {
		t.Fatalf("expected CSRF cookie to be set on GET")
	}

	// 2. POST without CSRF token is blocked (403)
	badReq := httptest.NewRequest(http.MethodPost, "/login", nil)
	badReq.AddCookie(csrfCookie)
	badRec := httptest.NewRecorder()
	handler.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("POST without CSRF token status = %d, want 403", badRec.Code)
	}

	// 3. POST with matching X-CSRF-Token header succeeds (200)
	okReq := httptest.NewRequest(http.MethodPost, "/login", nil)
	okReq.AddCookie(csrfCookie)
	okReq.Header.Set(CSRFHeaderName, csrfCookie.Value)
	okRec := httptest.NewRecorder()
	handler.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("POST with valid X-CSRF-Token status = %d, want 200", okRec.Code)
	}
}

func TestRateLimiterAndTrustedProxies(t *testing.T) {
	rl := NewRateLimiter(2, time.Minute, []string{"127.0.0.1"})

	// Untrusted proxy cannot spoof X-Forwarded-For
	spoofReq := httptest.NewRequest(http.MethodPost, "/login", nil)
	spoofReq.RemoteAddr = "203.0.113.10:12345"
	spoofReq.Header.Set("X-Forwarded-For", "198.51.100.1")
	if got := rl.ClientIP(spoofReq); got != "203.0.113.10" {
		t.Fatalf("untrusted proxy ClientIP = %q, want 203.0.113.10", got)
	}

	// Trusted proxy can supply X-Forwarded-For
	proxyReq := httptest.NewRequest(http.MethodPost, "/login", nil)
	proxyReq.RemoteAddr = "127.0.0.1:54321"
	proxyReq.Header.Set("X-Forwarded-For", "198.51.100.42, 127.0.0.1")
	if got := rl.ClientIP(proxyReq); got != "198.51.100.42" {
		t.Fatalf("trusted proxy ClientIP = %q, want 198.51.100.42", got)
	}

	// Middleware throttles 3rd attempt with 429
	handler := rl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	for i := 1; i <= 3; i++ {
		req := httptest.NewRequest(http.MethodPost, "/login", nil)
		req.RemoteAddr = "192.0.2.9:1111"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		want := http.StatusOK
		if i == 3 {
			want = http.StatusTooManyRequests
		}
		if rec.Code != want {
			t.Fatalf("attempt %d: status = %d, want %d", i, rec.Code, want)
		}
	}
}

func TestHeaderInjectionSanitization(t *testing.T) {
	dirty := "user@example.com\r\nBcc: attacker@evil.com"
	got := sanitizeHeader(dirty)
	if strings.ContainsAny(got, "\r\n") {
		t.Fatalf("expected CR/LF to be stripped, got %q", got)
	}
}

type captureSender struct {
	lastTo      string
	lastSubject string
	lastBody    string
}

func (c *captureSender) Send(_ context.Context, to, subject, body string) error {
	c.lastTo = to
	c.lastSubject = subject
	c.lastBody = body
	return nil
}

func TestLocalAuthSessionsAndResetIntegration(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping PostgreSQL auth integration test")
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	defer pool.Close()

	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatalf("MigrateUp failed: %v", err)
	}
	if err := db.Seed(ctx, pool, db.SeedOptions{
		AdminEmail:    "auth-test-admin@example.com",
		AdminPassword: "InitialPassword!123",
	}); err != nil {
		t.Fatalf("Seed failed: %v", err)
	}

	email := "auth-user-test@example.com"
	password := "UserPass!123"
	pwHash, err := db.HashPassword(password)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}

	// Clean up test user before & after
	_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email = $1`, email)
	defer func() { _, _ = pool.Exec(ctx, `DELETE FROM users WHERE email = $1`, email) }()

	var userID string
	err = pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT $1, 'authtestuser', 'Auth Test User', $2, r.id, TRUE
		FROM roles r WHERE r.normalized = 'customer'
		RETURNING id
	`, email, pwHash).Scan(&userID)
	if err != nil {
		t.Fatalf("insert test user: %v", err)
	}

	provider := NewLocalProvider(pool)
	sessions := NewSessionStore(pool, time.Hour)

	// 1. Valid login succeeds
	u, err := provider.Authenticate(ctx, email, password)
	if err != nil {
		t.Fatalf("Authenticate valid user failed: %v", err)
	}
	if u.ID != userID || u.RoleNormalized != "customer" {
		t.Fatalf("unexpected authenticated user: %+v", u)
	}

	// 2. Invalid password returns uniform ErrInvalidCredentials
	if _, err := provider.Authenticate(ctx, email, "wrong-password"); err != ErrInvalidCredentials {
		t.Fatalf("expected ErrInvalidCredentials, got %v", err)
	}

	// 3. Create & resolve session, then rotate
	tok1, _, err := sessions.Create(ctx, userID, "127.0.0.1", "test-agent")
	if err != nil {
		t.Fatalf("Create session: %v", err)
	}
	if _, err := sessions.Resolve(ctx, tok1); err != nil {
		t.Fatalf("Resolve valid session: %v", err)
	}
	tok2, _, err := sessions.Rotate(ctx, tok1, userID, "127.0.0.1", "test-agent")
	if err != nil {
		t.Fatalf("Rotate session: %v", err)
	}
	if _, err := sessions.Resolve(ctx, tok1); err != ErrSessionInvalid {
		t.Fatalf("expected old session token to be invalidated after rotation, got %v", err)
	}
	if _, err := sessions.Resolve(ctx, tok2); err != nil {
		t.Fatalf("expected rotated session token to be valid, got %v", err)
	}

	// 4. Password reset flow (single-use + revokes all sessions)
	sender := &captureSender{}
	resetSvc := NewResetService(pool, time.Hour, sender)

	// Unknown email returns nil error (no enumeration)
	if tok, err := resetSvc.RequestReset(ctx, "nobody@example.com", "http://localhost:8080"); err != nil || tok != "" {
		t.Fatalf("unknown email reset should silently succeed with empty token (tok=%q, err=%v)", tok, err)
	}

	rawResetTok, err := resetSvc.RequestReset(ctx, email, "http://localhost:8080")
	if err != nil || rawResetTok == "" {
		t.Fatalf("RequestReset failed: tok=%q err=%v", rawResetTok, err)
	}
	if !strings.Contains(sender.lastBody, rawResetTok) {
		t.Fatalf("expected reset email body to contain token")
	}

	// Verify plaintext token is NOT stored in DB
	var storedHash string
	if err := pool.QueryRow(ctx, `SELECT token_hash FROM password_reset_tokens WHERE user_id = $1 LIMIT 1`, userID).Scan(&storedHash); err != nil {
		t.Fatalf("query token_hash: %v", err)
	}
	if storedHash == rawResetTok || storedHash != HashToken(rawResetTok) {
		t.Fatalf("expected SHA-256 token hash in DB, not plaintext")
	}

	newPassword := "NewStrongPass!456"
	if err := resetSvc.ConsumeReset(ctx, rawResetTok, newPassword); err != nil {
		t.Fatalf("ConsumeReset failed: %v", err)
	}
	// Reused token is rejected
	if err := resetSvc.ConsumeReset(ctx, rawResetTok, "AnotherPass!789"); err != ErrResetTokenInvalid {
		t.Fatalf("expected reused reset token to fail with ErrResetTokenInvalid, got %v", err)
	}
	// Existing sessions were revoked on reset
	if _, err := sessions.Resolve(ctx, tok2); err != ErrSessionInvalid {
		t.Fatalf("expected session to be revoked after password reset, got %v", err)
	}
	// New password works
	if _, err := provider.Authenticate(ctx, email, newPassword); err != nil {
		t.Fatalf("expected login with new password to succeed, got %v", err)
	}

	// 5. Deactivated user cannot log in and existing session is immediately rejected
	tok3, _, err := sessions.Create(ctx, userID, "127.0.0.1", "test-agent")
	if err != nil {
		t.Fatalf("Create session tok3: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET is_active = FALSE WHERE id = $1`, userID); err != nil {
		t.Fatalf("deactivate user: %v", err)
	}
	if _, err := provider.Authenticate(ctx, email, newPassword); err != ErrInvalidCredentials {
		t.Fatalf("expected deactivated user login to fail, got %v", err)
	}
	if _, err := sessions.Resolve(ctx, tok3); err != ErrSessionInvalid {
		t.Fatalf("expected deactivated user session to be rejected, got %v", err)
	}
}
