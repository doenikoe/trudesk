package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// SessionCookieName is the default HttpOnly cookie storing the opaque session token.
	SessionCookieName = "trudesk_session"

	defaultSessionTTL = 24 * time.Hour
)

// SessionStore manages server-side sessions stored in PostgreSQL as SHA-256 hashes.
type SessionStore struct {
	pool *pgxpool.Pool
	ttl  time.Duration
}

// NewSessionStore creates a SessionStore with the given TTL (defaults to 24h if <= 0).
func NewSessionStore(pool *pgxpool.Pool, ttl time.Duration) *SessionStore {
	if ttl <= 0 {
		ttl = defaultSessionTTL
	}
	return &SessionStore{pool: pool, ttl: ttl}
}

// HashToken returns the hex-encoded SHA-256 digest of a raw opaque token.
func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func generateOpaqueToken(numBytes int) (string, error) {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate random token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// Create creates a new session row storing only the SHA-256 token hash.
// Returns the plaintext opaque token to set in an HttpOnly cookie.
func (s *SessionStore) Create(ctx context.Context, userID, ipAddress, userAgent string) (string, time.Time, error) {
	rawToken, err := generateOpaqueToken(32)
	if err != nil {
		return "", time.Time{}, err
	}
	tokenHash := HashToken(rawToken)
	expiresAt := time.Now().UTC().Add(s.ttl)

	if _, err := s.pool.Exec(ctx, `
		INSERT INTO sessions (token_hash, user_id, ip_address, user_agent, expires_at)
		VALUES ($1, $2, $3, $4, $5)
	`, tokenHash, userID, ipAddress, userAgent, expiresAt); err != nil {
		return "", time.Time{}, fmt.Errorf("insert session: %w", err)
	}

	return rawToken, expiresAt, nil
}

// Rotate invalidates any previous session token (preventing session fixation) and issues a new one.
func (s *SessionStore) Rotate(ctx context.Context, oldRawToken, userID, ipAddress, userAgent string) (string, time.Time, error) {
	if oldRawToken != "" {
		_ = s.Delete(ctx, oldRawToken)
	}
	return s.Create(ctx, userID, ipAddress, userAgent)
}

// Resolve validates the session token against PostgreSQL and rejects expired tokens or inactive users.
func (s *SessionStore) Resolve(ctx context.Context, rawToken string) (AuthenticatedUser, error) {
	if rawToken == "" {
		return AuthenticatedUser{}, ErrSessionInvalid
	}
	tokenHash := HashToken(rawToken)

	var u AuthenticatedUser
	err := s.pool.QueryRow(ctx, `
		SELECT u.id, u.email, u.username, u.full_name,
		       u.role_id, r.normalized, r.is_admin, r.is_agent, u.is_active
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		JOIN roles r ON r.id = u.role_id
		WHERE s.token_hash = $1 AND s.expires_at > NOW()
		LIMIT 1
	`, tokenHash).Scan(
		&u.ID, &u.Email, &u.Username, &u.FullName,
		&u.RoleID, &u.RoleNormalized, &u.IsAdmin, &u.IsAgent, &u.IsActive,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return AuthenticatedUser{}, ErrSessionInvalid
		}
		return AuthenticatedUser{}, err
	}

	if !u.IsActive {
		// Immediately revoke session for deactivated users.
		_ = s.Delete(ctx, rawToken)
		return AuthenticatedUser{}, ErrSessionInvalid
	}

	return u, nil
}

// Delete invalidates a single session token.
func (s *SessionStore) Delete(ctx context.Context, rawToken string) error {
	if rawToken == "" {
		return nil
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, HashToken(rawToken))
	return err
}

// DeleteAllForUser revokes every active session belonging to userID (e.g., on password reset/change).
func (s *SessionStore) DeleteAllForUser(ctx context.Context, userID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, userID)
	return err
}

// SetSessionCookie writes the session cookie with HttpOnly, SameSite=Lax, and Secure in production.
func SetSessionCookie(w http.ResponseWriter, token string, expiresAt time.Time, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    token,
		Path:     "/",
		Expires:  expiresAt,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// ClearSessionCookie removes the session cookie from the browser.
func ClearSessionCookie(w http.ResponseWriter, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}
