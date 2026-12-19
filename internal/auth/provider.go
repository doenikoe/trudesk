package auth

import (
	"context"
	"errors"
)

var (
	// ErrInvalidCredentials is returned uniformly for unknown emails, wrong passwords, or inactive accounts
	// to prevent user enumeration.
	ErrInvalidCredentials = errors.New("invalid email or password")

	// ErrSessionInvalid is returned when a session token is missing, expired, revoked, or belongs to an inactive user.
	ErrSessionInvalid = errors.New("invalid or expired session")

	// ErrResetTokenInvalid is returned when a password reset token is unknown, expired, or already used.
	ErrResetTokenInvalid = errors.New("invalid or expired password reset token")
)

// AuthenticatedUser represents a verified user loaded from PostgreSQL.
type AuthenticatedUser struct {
	ID             string
	Email          string
	Username       string
	FullName       string
	RoleID         string
	RoleNormalized string
	IsAdmin        bool
	IsAgent        bool
	IsActive       bool
}

// AuthProvider defines the pluggable authentication contract (local, OIDC, LDAP).
type AuthProvider interface {
	Name() string
	Authenticate(ctx context.Context, email, password string) (AuthenticatedUser, error)
}
