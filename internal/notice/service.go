package notice

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	// ErrNotFound is returned when a notice does not exist.
	ErrNotFound = errors.New("notice not found")

	// ErrInvalidInput is returned when required notice fields or schedule windows are invalid.
	ErrInvalidInput = errors.New("invalid notice input")
)

// Notice represents a system-wide announcement stored in the notices table (UAT-10).
type Notice struct {
	ID        string     `json:"id"`
	Title     string     `json:"title"`
	Message   string     `json:"message"`
	HTMLColor string     `json:"html_color"`
	IsActive  bool       `json:"is_active"`
	OwnerID   string     `json:"owner_id,omitempty"`
	StartsAt  *time.Time `json:"starts_at,omitempty"`
	EndsAt    *time.Time `json:"ends_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

// CreateInput holds parameters for creating a notice.
type CreateInput struct {
	Title     string     `json:"title"`
	Message   string     `json:"message"`
	HTMLColor string     `json:"html_color,omitempty"`
	IsActive  bool       `json:"is_active"`
	StartsAt  *time.Time `json:"starts_at,omitempty"`
	EndsAt    *time.Time `json:"ends_at,omitempty"`
}

// UpdateInput holds editable fields for an existing notice.
type UpdateInput struct {
	Title     *string    `json:"title,omitempty"`
	Message   *string    `json:"message,omitempty"`
	HTMLColor *string    `json:"html_color,omitempty"`
	IsActive  *bool      `json:"is_active,omitempty"`
	StartsAt  *time.Time `json:"starts_at,omitempty"`
	EndsAt    *time.Time `json:"ends_at,omitempty"`
}

// Service manages CRUD and live schedule filtering for system-wide notices.
type Service struct {
	pool *pgxpool.Pool
}

// NewService constructs a notice Service backed by pool.
func NewService(pool *pgxpool.Pool) *Service {
	return &Service{pool: pool}
}

func nullableUUID(v string) any {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" {
		return nil
	}
	return trimmed
}

func validateWindow(startsAt, endsAt *time.Time) error {
	if startsAt != nil && endsAt != nil && endsAt.Before(*startsAt) {
		return fmt.Errorf("%w: ends_at must not be earlier than starts_at", ErrInvalidInput)
	}
	return nil
}

// Create persists a new notice.
func (s *Service) Create(ctx context.Context, ownerID string, in CreateInput) (Notice, error) {
	title := strings.TrimSpace(in.Title)
	message := strings.TrimSpace(in.Message)
	if title == "" {
		return Notice{}, fmt.Errorf("%w: title is required", ErrInvalidInput)
	}
	if message == "" {
		return Notice{}, fmt.Errorf("%w: message is required", ErrInvalidInput)
	}
	if err := validateWindow(in.StartsAt, in.EndsAt); err != nil {
		return Notice{}, err
	}
	color := strings.TrimSpace(in.HTMLColor)
	if color == "" {
		color = "#0ea5e9"
	}

	var n Notice
	var oid *string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO notices (title, message, html_color, active, owner_id, starts_at, ends_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id::text, title, message, html_color, active, owner_id::text, starts_at, ends_at, created_at, updated_at
	`, title, message, color, in.IsActive, nullableUUID(ownerID), in.StartsAt, in.EndsAt).Scan(
		&n.ID, &n.Title, &n.Message, &n.HTMLColor, &n.IsActive, &oid,
		&n.StartsAt, &n.EndsAt, &n.CreatedAt, &n.UpdatedAt,
	)
	if err != nil {
		return Notice{}, err
	}
	if oid != nil {
		n.OwnerID = *oid
	}
	return n, nil
}

// GetByID fetches a single notice by ID.
func (s *Service) GetByID(ctx context.Context, id string) (Notice, error) {
	var n Notice
	var oid *string
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, title, message, html_color, active, owner_id::text, starts_at, ends_at, created_at, updated_at
		FROM notices
		WHERE id = $1
	`, id).Scan(
		&n.ID, &n.Title, &n.Message, &n.HTMLColor, &n.IsActive, &oid,
		&n.StartsAt, &n.EndsAt, &n.CreatedAt, &n.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Notice{}, ErrNotFound
		}
		return Notice{}, err
	}
	if oid != nil {
		n.OwnerID = *oid
	}
	return n, nil
}

// Update modifies an existing notice.
func (s *Service) Update(ctx context.Context, id string, in UpdateInput) (Notice, error) {
	cur, err := s.GetByID(ctx, id)
	if err != nil {
		return Notice{}, err
	}
	if in.Title != nil {
		v := strings.TrimSpace(*in.Title)
		if v == "" {
			return Notice{}, fmt.Errorf("%w: title cannot be empty", ErrInvalidInput)
		}
		cur.Title = v
	}
	if in.Message != nil {
		v := strings.TrimSpace(*in.Message)
		if v == "" {
			return Notice{}, fmt.Errorf("%w: message cannot be empty", ErrInvalidInput)
		}
		cur.Message = v
	}
	if in.HTMLColor != nil && strings.TrimSpace(*in.HTMLColor) != "" {
		cur.HTMLColor = strings.TrimSpace(*in.HTMLColor)
	}
	if in.IsActive != nil {
		cur.IsActive = *in.IsActive
	}
	if in.StartsAt != nil {
		cur.StartsAt = in.StartsAt
	}
	if in.EndsAt != nil {
		cur.EndsAt = in.EndsAt
	}
	if err := validateWindow(cur.StartsAt, cur.EndsAt); err != nil {
		return Notice{}, err
	}

	var oid *string
	err = s.pool.QueryRow(ctx, `
		UPDATE notices
		SET title = $2, message = $3, html_color = $4, active = $5,
		    starts_at = $6, ends_at = $7, updated_at = NOW()
		WHERE id = $1
		RETURNING id::text, title, message, html_color, active, owner_id::text, starts_at, ends_at, created_at, updated_at
	`, cur.ID, cur.Title, cur.Message, cur.HTMLColor, cur.IsActive, cur.StartsAt, cur.EndsAt).Scan(
		&cur.ID, &cur.Title, &cur.Message, &cur.HTMLColor, &cur.IsActive, &oid,
		&cur.StartsAt, &cur.EndsAt, &cur.CreatedAt, &cur.UpdatedAt,
	)
	if err != nil {
		return Notice{}, err
	}
	if oid != nil {
		cur.OwnerID = *oid
	}
	return cur, nil
}

// SetActive toggles a notice's active state immediately without server restart.
func (s *Service) SetActive(ctx context.Context, id string, active bool) (Notice, error) {
	return s.Update(ctx, id, UpdateInput{IsActive: &active})
}

// Delete removes a notice by ID.
func (s *Service) Delete(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `DELETE FROM notices WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListAll returns all notices for Admin management screens.
func (s *Service) ListAll(ctx context.Context) ([]Notice, error) {
	return s.queryList(ctx, `
		SELECT id::text, title, message, html_color, active, owner_id::text, starts_at, ends_at, created_at, updated_at
		FROM notices
		ORDER BY created_at DESC
	`)
}

// ListActive returns only notices currently active and within their optional [starts_at, ends_at] window.
func (s *Service) ListActive(ctx context.Context) ([]Notice, error) {
	return s.queryList(ctx, `
		SELECT id::text, title, message, html_color, active, owner_id::text, starts_at, ends_at, created_at, updated_at
		FROM notices
		WHERE active = TRUE
		  AND (starts_at IS NULL OR starts_at <= NOW())
		  AND (ends_at IS NULL OR ends_at >= NOW())
		ORDER BY created_at DESC
	`)
}

func (s *Service) queryList(ctx context.Context, query string) ([]Notice, error) {
	rows, err := s.pool.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]Notice, 0)
	for rows.Next() {
		var n Notice
		var oid *string
		if err := rows.Scan(
			&n.ID, &n.Title, &n.Message, &n.HTMLColor, &n.IsActive, &oid,
			&n.StartsAt, &n.EndsAt, &n.CreatedAt, &n.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if oid != nil {
			n.OwnerID = *oid
		}
		items = append(items, n)
	}
	return items, rows.Err()
}
