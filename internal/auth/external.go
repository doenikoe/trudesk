package auth

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrExternalUserNotProvisioned is returned when an external identity does not map
// to an existing active user in PostgreSQL.
var ErrExternalUserNotProvisioned = errors.New("external account is not provisioned or is inactive")

// AuthCapabilities reports which login methods should be displayed on the login UI.
type AuthCapabilities struct {
	LocalEnabled     bool
	OIDCEnabled      bool
	OIDCProviderName string
	LDAPEnabled      bool
}

// ResolveExternalUser maps an authenticated external identity (OIDC sub or LDAP dn/uid)
// to a local PostgreSQL user record and RBAC role.
// External identity providers never bypass local is_active checks or PostgreSQL RBAC roles.
func ResolveExternalUser(ctx context.Context, pool *pgxpool.Pool, provider, subjectID, email string) (AuthenticatedUser, error) {
	subject := strings.TrimSpace(subjectID)
	normalizedEmail := strings.ToLower(strings.TrimSpace(email))
	if subject == "" && normalizedEmail == "" {
		return AuthenticatedUser{}, ErrExternalUserNotProvisioned
	}

	var u AuthenticatedUser
	var err error

	if subject != "" {
		err = pool.QueryRow(ctx, `
			SELECT u.id, u.email, u.username, u.full_name,
			       u.role_id, r.normalized, r.is_admin, r.is_agent, u.is_active
			FROM users u
			JOIN roles r ON r.id = u.role_id
			WHERE u.external_subject_id = $1
			LIMIT 1
		`, subject).Scan(
			&u.ID, &u.Email, &u.Username, &u.FullName,
			&u.RoleID, &u.RoleNormalized, &u.IsAdmin, &u.IsAgent, &u.IsActive,
		)
	}

	// Fall back to matching verified email if subject ID was not yet linked.
	if (subject == "" || errors.Is(err, pgx.ErrNoRows)) && normalizedEmail != "" {
		err = pool.QueryRow(ctx, `
			SELECT u.id, u.email, u.username, u.full_name,
			       u.role_id, r.normalized, r.is_admin, r.is_agent, u.is_active
			FROM users u
			JOIN roles r ON r.id = u.role_id
			WHERE LOWER(u.email) = $1
			LIMIT 1
		`, normalizedEmail).Scan(
			&u.ID, &u.Email, &u.Username, &u.FullName,
			&u.RoleID, &u.RoleNormalized, &u.IsAdmin, &u.IsAgent, &u.IsActive,
		)
		if err == nil && subject != "" {
			// Best-effort link external_subject_id and auth_provider for future logins.
			_, _ = pool.Exec(ctx, `
				UPDATE users
				SET external_subject_id = $1, auth_provider = $2, updated_at = NOW()
				WHERE id = $3 AND external_subject_id IS NULL
			`, subject, strings.TrimSpace(provider), u.ID)
		}
	}

	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return AuthenticatedUser{}, ErrExternalUserNotProvisioned
		}
		return AuthenticatedUser{}, err
	}

	if !u.IsActive {
		return AuthenticatedUser{}, ErrInvalidCredentials
	}

	return u, nil
}
