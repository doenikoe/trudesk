package auth

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// LocalProvider authenticates users against PostgreSQL using argon2id password hashes.
type LocalProvider struct {
	pool *pgxpool.Pool
}

// NewLocalProvider creates a LocalProvider backed by pool.
func NewLocalProvider(pool *pgxpool.Pool) *LocalProvider {
	return &LocalProvider{pool: pool}
}

// Name returns the provider identifier.
func (p *LocalProvider) Name() string {
	return "local"
}

// Authenticate verifies email and password against PostgreSQL.
// Inactive accounts (is_active = false) and bad credentials both return ErrInvalidCredentials.
func (p *LocalProvider) Authenticate(ctx context.Context, email, password string) (AuthenticatedUser, error) {
	normalizedEmail := strings.ToLower(strings.TrimSpace(email))
	if normalizedEmail == "" || password == "" {
		return AuthenticatedUser{}, ErrInvalidCredentials
	}

	var u AuthenticatedUser
	var passwordHash string
	err := p.pool.QueryRow(ctx, `
		SELECT u.id, u.email, u.username, u.full_name, u.password_hash,
		       u.role_id, r.normalized, r.is_admin, r.is_agent, u.is_active
		FROM users u
		JOIN roles r ON r.id = u.role_id
		WHERE LOWER(u.email) = $1
		LIMIT 1
	`, normalizedEmail).Scan(
		&u.ID, &u.Email, &u.Username, &u.FullName, &passwordHash,
		&u.RoleID, &u.RoleNormalized, &u.IsAdmin, &u.IsAgent, &u.IsActive,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return AuthenticatedUser{}, ErrInvalidCredentials
		}
		return AuthenticatedUser{}, err
	}

	if !u.IsActive {
		return AuthenticatedUser{}, ErrInvalidCredentials
	}

	ok, err := VerifyPassword(password, passwordHash)
	if err != nil || !ok {
		return AuthenticatedUser{}, ErrInvalidCredentials
	}

	return u, nil
}
