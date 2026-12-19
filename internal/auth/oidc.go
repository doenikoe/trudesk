package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/url"
	"strings"
)

// OIDCConfig holds provider-agnostic OpenID Connect settings loaded from .env.
// Zero lock-in: compatible with Casdoor, Keycloak, Google Workspace, Entra ID, Okta, etc.
type OIDCConfig struct {
	Enabled      bool
	ProviderName string
	IssuerURL    string
	ClientID     string
	ClientSecret string
	RedirectURL  string
}

// OIDCIdentity represents verified claims extracted from an OIDC ID token.
type OIDCIdentity struct {
	Subject       string
	Email         string
	EmailVerified bool
}

// OIDCExchanger abstracts the OAuth2 code exchange and ID token verification step
// (e.g., backed by coreos/go-oidc/v3 + golang.org/x/oauth2 in production or a mock in tests).
type OIDCExchanger interface {
	AuthCodeURL(state, nonce string) string
	ExchangeAndVerify(ctx context.Context, code, expectedNonce string) (OIDCIdentity, error)
}

// OIDCUserResolver maps verified external identities to local PostgreSQL accounts.
type OIDCUserResolver func(ctx context.Context, provider, subjectID, email string) (AuthenticatedUser, error)

// OIDCAdapter handles generic OIDC authorization URL generation and callback verification.
type OIDCAdapter struct {
	cfg       OIDCConfig
	exchanger OIDCExchanger
	resolve   OIDCUserResolver
}

// NewOIDCAdapter constructs an OIDCAdapter.
func NewOIDCAdapter(cfg OIDCConfig, exchanger OIDCExchanger, resolve OIDCUserResolver) *OIDCAdapter {
	if strings.TrimSpace(cfg.ProviderName) == "" {
		cfg.ProviderName = "SSO"
	}
	return &OIDCAdapter{
		cfg:       cfg,
		exchanger: exchanger,
		resolve:   resolve,
	}
}

// Name returns the adapter identifier.
func (a *OIDCAdapter) Name() string {
	return "oidc"
}

// Validate checks required OIDC configuration when enabled.
func (c OIDCConfig) Validate() error {
	if !c.Enabled {
		return nil
	}
	if strings.TrimSpace(c.IssuerURL) == "" || strings.TrimSpace(c.ClientID) == "" || strings.TrimSpace(c.RedirectURL) == "" {
		return errors.New("OIDC_ISSUER_URL, OIDC_CLIENT_ID, and OIDC_REDIRECT_URL are required when AUTH_OIDC_ENABLED=true")
	}
	if _, err := url.ParseRequestURI(c.IssuerURL); err != nil {
		return errors.New("OIDC_ISSUER_URL must be a valid URL")
	}
	return nil
}

// StartAuth generates a cryptographically random state and nonce and returns the IdP redirect URL.
func (a *OIDCAdapter) StartAuth() (authURL, state, nonce string, err error) {
	if !a.cfg.Enabled || a.exchanger == nil {
		return "", "", "", errors.New("OIDC authentication is disabled")
	}
	state, err = generateOpaqueToken(24)
	if err != nil {
		return "", "", "", err
	}
	nonce, err = generateOpaqueToken(24)
	if err != nil {
		return "", "", "", err
	}
	return a.exchanger.AuthCodeURL(state, nonce), state, nonce, nil
}

// HandleCallback validates the CSRF state parameter, verifies the ID token via the exchanger,
// and resolves the user strictly against PostgreSQL RBAC and is_active state.
func (a *OIDCAdapter) HandleCallback(ctx context.Context, expectedState, receivedState, expectedNonce, code string) (AuthenticatedUser, error) {
	if !a.cfg.Enabled || a.exchanger == nil || a.resolve == nil {
		return AuthenticatedUser{}, errors.New("OIDC authentication is disabled")
	}
	if expectedState == "" || subtle.ConstantTimeCompare([]byte(expectedState), []byte(receivedState)) != 1 {
		return AuthenticatedUser{}, errors.New("invalid OIDC state parameter")
	}
	if strings.TrimSpace(code) == "" {
		return AuthenticatedUser{}, errors.New("missing OIDC authorization code")
	}

	id, err := a.exchanger.ExchangeAndVerify(ctx, code, expectedNonce)
	if err != nil {
		return AuthenticatedUser{}, err
	}
	if !id.EmailVerified {
		return AuthenticatedUser{}, errors.New("OIDC email claim is not verified")
	}

	return a.resolve(ctx, a.Name(), id.Subject, id.Email)
}
