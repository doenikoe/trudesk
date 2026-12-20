package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/auth"
)

// ErrTokenInvalid is returned when an API token is missing, unknown, expired, revoked,
// or belongs to a deactivated user.
var ErrTokenInvalid = errors.New("invalid, expired, or revoked API token")

// ErrNotFound is returned when an API token does not exist for the calling user.
var ErrNotFound = errors.New("api token not found")

// TokenMetadata describes a stored personal API access token (never includes raw secret or hash).
type TokenMetadata struct {
	ID         string     `json:"id"`
	UserID     string     `json:"user_id"`
	Label      string     `json:"label"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

// TokenService manages personal API access tokens stored as SHA-256 hashes in PostgreSQL.
type TokenService struct {
	pool *pgxpool.Pool
}

// NewTokenService constructs a TokenService backed by pool.
func NewTokenService(pool *pgxpool.Pool) *TokenService {
	return &TokenService{pool: pool}
}

func generateAPIToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate api token: %w", err)
	}
	return "td_" + base64.RawURLEncoding.EncodeToString(b), nil
}

// Create generates a new API token for userID, persists only its SHA-256 hash,
// and returns the plaintext token once along with its metadata.
func (s *TokenService) Create(ctx context.Context, userID, label string, expiresAt *time.Time) (rawToken string, meta TokenMetadata, err error) {
	label = strings.TrimSpace(label)
	if label == "" {
		return "", TokenMetadata{}, errors.New("token label is required")
	}

	rawToken, err = generateAPIToken()
	if err != nil {
		return "", TokenMetadata{}, err
	}
	tokenHash := auth.HashToken(rawToken)

	err = s.pool.QueryRow(ctx, `
		INSERT INTO api_tokens (user_id, label, token_hash, expires_at)
		VALUES ($1, $2, $3, $4)
		RETURNING id::text, user_id::text, label, last_used_at, expires_at, revoked_at, created_at
	`, userID, label, tokenHash, expiresAt).Scan(
		&meta.ID, &meta.UserID, &meta.Label, &meta.LastUsedAt, &meta.ExpiresAt, &meta.RevokedAt, &meta.CreatedAt,
	)
	if err != nil {
		return "", TokenMetadata{}, err
	}
	return rawToken, meta, nil
}

// List returns all API token metadata rows belonging to userID.
func (s *TokenService) List(ctx context.Context, userID string) ([]TokenMetadata, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, user_id::text, label, last_used_at, expires_at, revoked_at, created_at
		FROM api_tokens
		WHERE user_id = $1
		ORDER BY created_at DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]TokenMetadata, 0)
	for rows.Next() {
		var m TokenMetadata
		if err := rows.Scan(&m.ID, &m.UserID, &m.Label, &m.LastUsedAt, &m.ExpiresAt, &m.RevokedAt, &m.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, m)
	}
	return items, rows.Err()
}

// Revoke marks an API token owned by userID as revoked.
func (s *TokenService) Revoke(ctx context.Context, userID, tokenID string) error {
	ct, err := s.pool.Exec(ctx, `
		UPDATE api_tokens
		SET revoked_at = NOW()
		WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL
	`, tokenID, userID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Authenticate validates a raw token against PostgreSQL, rejects revoked/expired tokens
// or deactivated users, and updates last_used_at.
func (s *TokenService) Authenticate(ctx context.Context, rawToken string) (auth.AuthenticatedUser, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return auth.AuthenticatedUser{}, ErrTokenInvalid
	}
	tokenHash := auth.HashToken(rawToken)

	var tokenID string
	var u auth.AuthenticatedUser
	err := s.pool.QueryRow(ctx, `
		SELECT t.id::text, u.id::text, u.email, u.username, u.full_name,
		       u.role_id::text, r.normalized, r.is_admin, r.is_agent, u.is_active
		FROM api_tokens t
		JOIN users u ON u.id = t.user_id
		JOIN roles r ON r.id = u.role_id
		WHERE t.token_hash = $1
		  AND t.revoked_at IS NULL
		  AND (t.expires_at IS NULL OR t.expires_at > NOW())
		LIMIT 1
	`, tokenHash).Scan(
		&tokenID, &u.ID, &u.Email, &u.Username, &u.FullName,
		&u.RoleID, &u.RoleNormalized, &u.IsAdmin, &u.IsAgent, &u.IsActive,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return auth.AuthenticatedUser{}, ErrTokenInvalid
		}
		return auth.AuthenticatedUser{}, err
	}
	if !u.IsActive {
		return auth.AuthenticatedUser{}, ErrTokenInvalid
	}

	_, _ = s.pool.Exec(ctx, `UPDATE api_tokens SET last_used_at = NOW() WHERE id = $1`, tokenID)
	return u, nil
}

// ExtractToken reads a token from Authorization: Bearer <token> or legacy accesstoken header.
func ExtractToken(r *http.Request) string {
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authHeader) > 7 && strings.EqualFold(authHeader[:7], "Bearer ") {
		return strings.TrimSpace(authHeader[7:])
	}
	return strings.TrimSpace(r.Header.Get("accesstoken"))
}

// RequireToken middleware authenticates API v1 requests using personal access tokens.
func RequireToken(tokens *TokenService) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw := ExtractToken(r)
			if raw == "" {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing API token"})
				return
			}
			user, err := tokens.Authenticate(r.Context(), raw)
			if err != nil {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": ErrTokenInvalid.Error()})
				return
			}
			next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), user)))
		})
	}
}
