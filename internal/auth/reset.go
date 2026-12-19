package auth

import (
	"context"
	"errors"
	"fmt"
	"net/smtp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/db"
)

// EmailSender abstracts outbound email delivery for testability (e.g., Mailpit SMTP).
type EmailSender interface {
	Send(ctx context.Context, to, subject, body string) error
}

// ResetService manages single-use, time-limited password reset tokens.
// Tokens are stored strictly as SHA-256 hashes in PostgreSQL.
type ResetService struct {
	pool   *pgxpool.Pool
	ttl    time.Duration
	sender EmailSender
}

// NewResetService creates a ResetService with the given TTL (defaults to 1 hour if <= 0).
func NewResetService(pool *pgxpool.Pool, ttl time.Duration, sender EmailSender) *ResetService {
	if ttl <= 0 {
		ttl = time.Hour
	}
	return &ResetService{pool: pool, ttl: ttl, sender: sender}
}

// RequestReset creates a single-use hashed token for email if an active user exists.
// It intentionally returns nil for unknown/inactive emails to prevent user enumeration.
func (s *ResetService) RequestReset(ctx context.Context, email, baseURL string) (string, error) {
	normalizedEmail := strings.ToLower(strings.TrimSpace(email))
	if normalizedEmail == "" {
		return "", nil
	}

	var userID string
	err := s.pool.QueryRow(ctx, `
		SELECT id FROM users WHERE LOWER(email) = $1 AND is_active = TRUE LIMIT 1
	`, normalizedEmail).Scan(&userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return "", err
	}

	rawToken, err := generateOpaqueToken(32)
	if err != nil {
		return "", err
	}
	tokenHash := HashToken(rawToken)
	expiresAt := time.Now().UTC().Add(s.ttl)

	if _, err := s.pool.Exec(ctx, `
		INSERT INTO password_reset_tokens (user_id, token_hash, expires_at)
		VALUES ($1, $2, $3)
	`, userID, tokenHash, expiresAt); err != nil {
		return "", fmt.Errorf("insert password reset token: %w", err)
	}

	if s.sender != nil {
		resetURL := strings.TrimRight(baseURL, "/") + "/reset-password?token=" + rawToken
		subject := "Password Reset Request"
		body := fmt.Sprintf("Use the link below to reset your password (valid for %s):\n\n%s\n", s.ttl, resetURL)
		if err := s.sender.Send(ctx, normalizedEmail, subject, body); err != nil {
			return rawToken, fmt.Errorf("send reset email: %w", err)
		}
	}

	return rawToken, nil
}

// ConsumeReset atomically validates the token, updates the user's password hash,
// marks the token as used, and revokes all active sessions for that user.
func (s *ResetService) ConsumeReset(ctx context.Context, rawToken, newPassword string) error {
	if strings.TrimSpace(rawToken) == "" || len(newPassword) < 8 {
		return ErrResetTokenInvalid
	}

	tokenHash := HashToken(rawToken)
	newHash, err := db.HashPassword(newPassword)
	if err != nil {
		return err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin reset tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var tokenID, userID string
	err = tx.QueryRow(ctx, `
		SELECT id, user_id
		FROM password_reset_tokens
		WHERE token_hash = $1 AND used_at IS NULL AND expires_at > NOW()
		FOR UPDATE
	`, tokenHash).Scan(&tokenID, &userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrResetTokenInvalid
		}
		return err
	}

	if _, err := tx.Exec(ctx, `
		UPDATE password_reset_tokens SET used_at = NOW() WHERE id = $1
	`, tokenID); err != nil {
		return fmt.Errorf("mark token used: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE users SET password_hash = $1, updated_at = NOW() WHERE id = $2
	`, newHash, userID); err != nil {
		return fmt.Errorf("update user password: %w", err)
	}

	// Revoke all active sessions on password reset per Security Audit Baseline.
	if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, userID); err != nil {
		return fmt.Errorf("revoke user sessions: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit reset tx: %w", err)
	}
	return nil
}

// SMTPSender sends plain-text emails via SMTP (e.g., Mailpit in local/CI testing).
type SMTPSender struct {
	Addr string
	From string
}

// sanitizeHeader strips CR/LF to prevent SMTP header injection.
func sanitizeHeader(v string) string {
	v = strings.ReplaceAll(v, "\r", "")
	v = strings.ReplaceAll(v, "\n", "")
	return v
}

// Send dispatches a plain-text email without TLS auth (suitable for Mailpit/local relay).
func (m SMTPSender) Send(_ context.Context, to, subject, body string) error {
	cleanTo := sanitizeHeader(to)
	cleanFrom := sanitizeHeader(m.From)
	cleanSubject := sanitizeHeader(subject)
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s",
		cleanFrom, cleanTo, cleanSubject, body)
	return smtp.SendMail(m.Addr, nil, cleanFrom, []string{cleanTo}, []byte(msg))
}
