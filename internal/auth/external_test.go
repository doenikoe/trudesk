package auth

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/db"
)

type stubOIDCExchanger struct {
	identity OIDCIdentity
	err      error
}

func (s stubOIDCExchanger) AuthCodeURL(state, nonce string) string {
	return "https://idp.example.com/authorize?state=" + state + "&nonce=" + nonce
}

func (s stubOIDCExchanger) ExchangeAndVerify(_ context.Context, code, expectedNonce string) (OIDCIdentity, error) {
	if code == "bad-code" {
		return OIDCIdentity{}, errors.New("invalid code")
	}
	if s.err != nil {
		return OIDCIdentity{}, s.err
	}
	return s.identity, nil
}

func TestOIDCAdapterFlow(t *testing.T) {
	cfg := OIDCConfig{
		Enabled:      true,
		ProviderName: "Casdoor",
		IssuerURL:    "https://auth.example.com",
		ClientID:     "client-123",
		RedirectURL:  "https://helpdesk.example.com/auth/oidc/callback",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected valid OIDCConfig, got %v", err)
	}

	stub := stubOIDCExchanger{
		identity: OIDCIdentity{
			Subject:       "sub-abc-123",
			Email:         "agent@example.com",
			EmailVerified: true,
		},
	}
	resolver := func(_ context.Context, provider, sub, email string) (AuthenticatedUser, error) {
		return AuthenticatedUser{
			ID:             "u-1",
			Email:          email,
			RoleNormalized: "support_agent",
			IsAgent:        true,
			IsActive:       true,
		}, nil
	}

	adapter := NewOIDCAdapter(cfg, stub, resolver)

	authURL, state, nonce, err := adapter.StartAuth()
	if err != nil {
		t.Fatalf("StartAuth failed: %v", err)
	}
	if !strings.Contains(authURL, state) || !strings.Contains(authURL, nonce) {
		t.Fatalf("expected authURL to include state and nonce, got %q", authURL)
	}

	// Mismatched state must be rejected
	if _, err := adapter.HandleCallback(context.Background(), state, "wrong-state", nonce, "valid-code"); err == nil {
		t.Fatalf("expected mismatched state to fail")
	}

	// Valid callback resolves local RBAC user
	u, err := adapter.HandleCallback(context.Background(), state, state, nonce, "valid-code")
	if err != nil {
		t.Fatalf("HandleCallback failed: %v", err)
	}
	if u.RoleNormalized != "support_agent" || !u.IsActive {
		t.Fatalf("unexpected resolved user: %+v", u)
	}

	// Unverified email claim must be rejected
	unverified := NewOIDCAdapter(cfg, stubOIDCExchanger{
		identity: OIDCIdentity{Subject: "sub-2", Email: "x@example.com", EmailVerified: false},
	}, resolver)
	if _, err := unverified.HandleCallback(context.Background(), state, state, nonce, "valid-code"); err == nil {
		t.Fatalf("expected unverified email claim to fail")
	}
}

func TestLDAPFilterEscapingAndBind(t *testing.T) {
	dirty := `admin)(|(uid=*))`
	escaped := EscapeLDAPFilter(dirty)
	if strings.ContainsAny(escaped, "()*") {
		t.Fatalf("expected special LDAP chars to be escaped, got %q", escaped)
	}

	cfg := LDAPConfig{
		Enabled: true,
		URL:     "ldaps://ldap.example.com:636",
		BaseDN:  "dc=example,dc=com",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected valid LDAPConfig, got %v", err)
	}

	var receivedUser string
	provider := NewLDAPProvider(cfg, func(_ context.Context, escapedUsername, password string) (string, string, error) {
		receivedUser = escapedUsername
		if password != "secret" {
			return "", "", errors.New("invalid bind")
		}
		return "uid=alice,dc=example,dc=com", "alice@example.com", nil
	}, func(_ context.Context, provider, sub, email string) (AuthenticatedUser, error) {
		return AuthenticatedUser{ID: "u-alice", Email: email, RoleNormalized: "customer", IsActive: true}, nil
	})

	u, err := provider.Authenticate(context.Background(), dirty, "secret")
	if err != nil {
		t.Fatalf("LDAP Authenticate failed: %v", err)
	}
	if strings.ContainsAny(receivedUser, "()*") {
		t.Fatalf("expected binder to receive escaped username, got %q", receivedUser)
	}
	if u.Email != "alice@example.com" {
		t.Fatalf("unexpected LDAP user: %+v", u)
	}
	if _, err := provider.Authenticate(context.Background(), "alice", "wrong"); err != ErrInvalidCredentials {
		t.Fatalf("expected ErrInvalidCredentials on bad password, got %v", err)
	}
}

func TestResolveExternalUserIntegration(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping PostgreSQL external identity integration test")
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

	email := "sso-test-user@example.com"
	pwHash, err := db.HashPassword("UnusedExternalPass!123")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}

	_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email = $1`, email)
	defer func() { _, _ = pool.Exec(ctx, `DELETE FROM users WHERE email = $1`, email) }()

	var userID string
	err = pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT $1, 'ssotestuser', 'SSO Test User', $2, r.id, TRUE
		FROM roles r WHERE r.normalized = 'customer'
		RETURNING id
	`, email, pwHash).Scan(&userID)
	if err != nil {
		t.Fatalf("insert test user: %v", err)
	}

	// 1. Matches by verified email and links external_subject_id
	u, err := ResolveExternalUser(ctx, pool, "oidc", "oidc-sub-999", email)
	if err != nil {
		t.Fatalf("ResolveExternalUser by email failed: %v", err)
	}
	if u.ID != userID || u.RoleNormalized != "customer" {
		t.Fatalf("unexpected resolved user: %+v", u)
	}

	// 2. Subsequent login matches directly by external_subject_id
	u2, err := ResolveExternalUser(ctx, pool, "oidc", "oidc-sub-999", "")
	if err != nil || u2.ID != userID {
		t.Fatalf("ResolveExternalUser by subject failed (u=%+v, err=%v)", u2, err)
	}

	// 3. Unknown external user is rejected
	if _, err := ResolveExternalUser(ctx, pool, "oidc", "unknown-sub", "nobody@example.com"); err != ErrExternalUserNotProvisioned {
		t.Fatalf("expected ErrExternalUserNotProvisioned, got %v", err)
	}

	// 4. Deactivated user cannot bypass is_active check via external SSO
	if _, err := pool.Exec(ctx, `UPDATE users SET is_active = FALSE WHERE id = $1`, userID); err != nil {
		t.Fatalf("deactivate user: %v", err)
	}
	if _, err := ResolveExternalUser(ctx, pool, "oidc", "oidc-sub-999", email); err != ErrInvalidCredentials {
		t.Fatalf("expected deactivated SSO user to be rejected, got %v", err)
	}
}
