package auth

import (
	"context"
	"errors"
	"strings"
)

// LDAPConfig holds optional LDAP/Active Directory settings loaded from .env.
type LDAPConfig struct {
	Enabled      bool
	URL          string
	BindDN       string
	BindPassword string
	BaseDN       string
}

// Validate checks required LDAP configuration when enabled.
func (c LDAPConfig) Validate() error {
	if !c.Enabled {
		return nil
	}
	if strings.TrimSpace(c.URL) == "" || strings.TrimSpace(c.BaseDN) == "" {
		return errors.New("LDAP_URL and LDAP_BASE_DN are required when AUTH_LDAP_ENABLED=true")
	}
	return nil
}

// LDAPBinder abstracts the LDAP bind verification (e.g., go-ldap/ldap/v3 in production or mock in tests).
type LDAPBinder func(ctx context.Context, escapedUsername, password string) (subjectID, email string, err error)

// LDAPProvider implements AuthProvider using optional LDAP bind authentication.
// Authorization remains strictly in PostgreSQL via resolve.
type LDAPProvider struct {
	cfg     LDAPConfig
	bind    LDAPBinder
	resolve OIDCUserResolver
}

// NewLDAPProvider constructs an LDAPProvider.
func NewLDAPProvider(cfg LDAPConfig, bind LDAPBinder, resolve OIDCUserResolver) *LDAPProvider {
	return &LDAPProvider{
		cfg:     cfg,
		bind:    bind,
		resolve: resolve,
	}
}

// Name returns the provider identifier.
func (p *LDAPProvider) Name() string {
	return "ldap"
}

// EscapeLDAPFilter escapes special RFC 4515 filter characters to prevent LDAP injection.
func EscapeLDAPFilter(input string) string {
	replacer := strings.NewReplacer(
		`\`, `\5c`,
		`*`, `\2a`,
		`(`, `\28`,
		`)`, `\29`,
		"\x00", `\00`,
	)
	return replacer.Replace(input)
}

// Authenticate verifies credentials against LDAP and resolves the user's local PostgreSQL account and RBAC role.
func (p *LDAPProvider) Authenticate(ctx context.Context, username, password string) (AuthenticatedUser, error) {
	if !p.cfg.Enabled || p.bind == nil || p.resolve == nil {
		return AuthenticatedUser{}, ErrInvalidCredentials
	}
	if strings.TrimSpace(username) == "" || password == "" {
		return AuthenticatedUser{}, ErrInvalidCredentials
	}

	escapedUser := EscapeLDAPFilter(strings.TrimSpace(username))
	subjectID, email, err := p.bind(ctx, escapedUser, password)
	if err != nil {
		return AuthenticatedUser{}, ErrInvalidCredentials
	}

	return p.resolve(ctx, p.Name(), subjectID, email)
}
