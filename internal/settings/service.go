package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/auth"
)

var (
	// ErrNotFound is returned when a lookup item or setting key does not exist.
	ErrNotFound = errors.New("not found")

	// ErrInUse is returned when attempting to delete a lookup item referenced by existing tickets.
	ErrInUse = errors.New("cannot delete item because it is currently referenced by one or more tickets")

	// ErrInvalidInput is returned when required fields are missing or invalid.
	ErrInvalidInput = errors.New("invalid input")
)

const (
	SettingKeyGeneral = "general"
	SettingKeySMTP    = "smtp"
)

// TicketType represents a row in ticket_types.
type TicketType struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	IsDefault bool   `json:"is_default"`
}

// TicketPriority represents a row in ticket_priorities.
type TicketPriority struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	HTMLColor        string `json:"html_color"`
	OverdueInMinutes int    `json:"overdue_in_minutes"`
	SortOrder        int    `json:"sort_order"`
	IsDefault        bool   `json:"is_default"`
}

// TicketStatus represents a row in ticket_statuses.
type TicketStatus struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	HTMLColor  string `json:"html_color"`
	SortOrder  int    `json:"sort_order"`
	IsResolved bool   `json:"is_resolved"`
	IsClosed   bool   `json:"is_closed"`
	IsDefault  bool   `json:"is_default"`
}

// Tag represents a row in tags.
type Tag struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// GeneralSettings represents general helpdesk configuration stored in settings.value JSONB.
type GeneralSettings struct {
	SiteTitle     string `json:"site_title"`
	SiteURL       string `json:"site_url"`
	DefaultLocale string `json:"default_locale"`
	TimeZone      string `json:"time_zone"`
}

// SMTPSettings represents outbound SMTP configuration stored in settings.value JSONB.
// Password is omitted from JSON responses when masked; callers should handle encryption at rest.
type SMTPSettings struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password,omitempty"`
	From     string `json:"from"`
	TLSMode  string `json:"tls_mode"`
}

// Service manages Admin master data and system settings in PostgreSQL.
type Service struct {
	pool *pgxpool.Pool
}

// NewService constructs a settings Service backed by pool.
func NewService(pool *pgxpool.Pool) *Service {
	return &Service{pool: pool}
}

func isForeignKeyViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

// --- Ticket Types ---

func (s *Service) ListTicketTypes(ctx context.Context) ([]TicketType, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name, is_default FROM ticket_types ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []TicketType
	for rows.Next() {
		var t TicketType
		if err := rows.Scan(&t.ID, &t.Name, &t.IsDefault); err != nil {
			return nil, err
		}
		items = append(items, t)
	}
	return items, rows.Err()
}

func (s *Service) CreateTicketType(ctx context.Context, name string, isDefault bool) (TicketType, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return TicketType{}, fmt.Errorf("%w: name is required", ErrInvalidInput)
	}
	var t TicketType
	err := s.pool.QueryRow(ctx, `
		INSERT INTO ticket_types (name, is_default) VALUES ($1, $2)
		RETURNING id, name, is_default
	`, name, isDefault).Scan(&t.ID, &t.Name, &t.IsDefault)
	return t, err
}

func (s *Service) UpdateTicketType(ctx context.Context, id, name string, isDefault bool) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("%w: name is required", ErrInvalidInput)
	}
	ct, err := s.pool.Exec(ctx, `
		UPDATE ticket_types SET name = $2, is_default = $3 WHERE id = $1
	`, id, name, isDefault)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Service) DeleteTicketType(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `DELETE FROM ticket_types WHERE id = $1`, id)
	if err != nil {
		if isForeignKeyViolation(err) {
			return ErrInUse
		}
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Ticket Priorities ---

func (s *Service) ListTicketPriorities(ctx context.Context) ([]TicketPriority, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, html_color, overdue_in_minutes, sort_order, is_default
		FROM ticket_priorities
		ORDER BY sort_order ASC, name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []TicketPriority
	for rows.Next() {
		var p TicketPriority
		if err := rows.Scan(&p.ID, &p.Name, &p.HTMLColor, &p.OverdueInMinutes, &p.SortOrder, &p.IsDefault); err != nil {
			return nil, err
		}
		items = append(items, p)
	}
	return items, rows.Err()
}

func (s *Service) CreateTicketPriority(ctx context.Context, in TicketPriority) (TicketPriority, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return TicketPriority{}, fmt.Errorf("%w: name is required", ErrInvalidInput)
	}
	if strings.TrimSpace(in.HTMLColor) == "" {
		in.HTMLColor = "#3b82f6"
	}
	if in.OverdueInMinutes <= 0 {
		in.OverdueInMinutes = 1440
	}

	var p TicketPriority
	err := s.pool.QueryRow(ctx, `
		INSERT INTO ticket_priorities (name, html_color, overdue_in_minutes, sort_order, is_default)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, name, html_color, overdue_in_minutes, sort_order, is_default
	`, in.Name, in.HTMLColor, in.OverdueInMinutes, in.SortOrder, in.IsDefault).Scan(
		&p.ID, &p.Name, &p.HTMLColor, &p.OverdueInMinutes, &p.SortOrder, &p.IsDefault,
	)
	return p, err
}

func (s *Service) UpdateTicketPriority(ctx context.Context, id string, in TicketPriority) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return fmt.Errorf("%w: name is required", ErrInvalidInput)
	}
	ct, err := s.pool.Exec(ctx, `
		UPDATE ticket_priorities
		SET name = $2, html_color = $3, overdue_in_minutes = $4, sort_order = $5, is_default = $6
		WHERE id = $1
	`, id, in.Name, in.HTMLColor, in.OverdueInMinutes, in.SortOrder, in.IsDefault)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Service) DeleteTicketPriority(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `DELETE FROM ticket_priorities WHERE id = $1`, id)
	if err != nil {
		if isForeignKeyViolation(err) {
			return ErrInUse
		}
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Ticket Statuses ---

func (s *Service) ListTicketStatuses(ctx context.Context) ([]TicketStatus, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, html_color, sort_order, is_resolved, is_closed, is_default
		FROM ticket_statuses
		ORDER BY sort_order ASC, name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []TicketStatus
	for rows.Next() {
		var st TicketStatus
		if err := rows.Scan(&st.ID, &st.Name, &st.HTMLColor, &st.SortOrder, &st.IsResolved, &st.IsClosed, &st.IsDefault); err != nil {
			return nil, err
		}
		items = append(items, st)
	}
	return items, rows.Err()
}

func (s *Service) CreateTicketStatus(ctx context.Context, in TicketStatus) (TicketStatus, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return TicketStatus{}, fmt.Errorf("%w: name is required", ErrInvalidInput)
	}
	if strings.TrimSpace(in.HTMLColor) == "" {
		in.HTMLColor = "#64748b"
	}

	var st TicketStatus
	err := s.pool.QueryRow(ctx, `
		INSERT INTO ticket_statuses (name, html_color, sort_order, is_resolved, is_closed, is_default)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, name, html_color, sort_order, is_resolved, is_closed, is_default
	`, in.Name, in.HTMLColor, in.SortOrder, in.IsResolved, in.IsClosed, in.IsDefault).Scan(
		&st.ID, &st.Name, &st.HTMLColor, &st.SortOrder, &st.IsResolved, &st.IsClosed, &st.IsDefault,
	)
	return st, err
}

func (s *Service) UpdateTicketStatus(ctx context.Context, id string, in TicketStatus) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return fmt.Errorf("%w: name is required", ErrInvalidInput)
	}
	ct, err := s.pool.Exec(ctx, `
		UPDATE ticket_statuses
		SET name = $2, html_color = $3, sort_order = $4, is_resolved = $5, is_closed = $6, is_default = $7
		WHERE id = $1
	`, id, in.Name, in.HTMLColor, in.SortOrder, in.IsResolved, in.IsClosed, in.IsDefault)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Service) DeleteTicketStatus(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `DELETE FROM ticket_statuses WHERE id = $1`, id)
	if err != nil {
		if isForeignKeyViolation(err) {
			return ErrInUse
		}
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Tags ---

func (s *Service) ListTags(ctx context.Context) ([]Tag, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name FROM tags ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []Tag
	for rows.Next() {
		var t Tag
		if err := rows.Scan(&t.ID, &t.Name); err != nil {
			return nil, err
		}
		items = append(items, t)
	}
	return items, rows.Err()
}

func (s *Service) CreateTag(ctx context.Context, name string) (Tag, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Tag{}, fmt.Errorf("%w: name is required", ErrInvalidInput)
	}
	var t Tag
	err := s.pool.QueryRow(ctx, `
		INSERT INTO tags (name) VALUES ($1) RETURNING id, name
	`, name).Scan(&t.ID, &t.Name)
	return t, err
}

func (s *Service) DeleteTag(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `DELETE FROM tags WHERE id = $1`, id)
	if err != nil {
		if isForeignKeyViolation(err) {
			return ErrInUse
		}
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// --- System & SMTP Settings (JSONB) ---

func (s *Service) SaveJSONSetting(ctx context.Context, key string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("marshal setting %q: %w", key, err)
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO settings (key, value, updated_at)
		VALUES ($1, $2::jsonb, NOW())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()
	`, key, string(raw))
	return err
}

func (s *Service) LoadJSONSetting(ctx context.Context, key string, dst any) error {
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT value FROM settings WHERE key = $1 LIMIT 1`, key).Scan(&raw)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	return json.Unmarshal(raw, dst)
}

func (s *Service) SaveGeneralSettings(ctx context.Context, cfg GeneralSettings) error {
	return s.SaveJSONSetting(ctx, SettingKeyGeneral, cfg)
}

func (s *Service) GetGeneralSettings(ctx context.Context) (GeneralSettings, error) {
	var cfg GeneralSettings
	err := s.LoadJSONSetting(ctx, SettingKeyGeneral, &cfg)
	if errors.Is(err, ErrNotFound) {
		return GeneralSettings{SiteTitle: "Trudesk Go", DefaultLocale: "en", TimeZone: "UTC"}, nil
	}
	return cfg, err
}

func (s *Service) SaveSMTPSettings(ctx context.Context, cfg SMTPSettings) error {
	if strings.TrimSpace(cfg.Host) == "" || cfg.Port <= 0 {
		return fmt.Errorf("%w: SMTP host and valid port are required", ErrInvalidInput)
	}
	return s.SaveJSONSetting(ctx, SettingKeySMTP, cfg)
}

func (s *Service) GetSMTPSettings(ctx context.Context) (SMTPSettings, error) {
	var cfg SMTPSettings
	err := s.LoadJSONSetting(ctx, SettingKeySMTP, &cfg)
	if errors.Is(err, ErrNotFound) {
		return SMTPSettings{Port: 1025, TLSMode: "none"}, nil
	}
	return cfg, err
}

// SendTestEmail dispatches a verification message using the provided EmailSender.
func (s *Service) SendTestEmail(ctx context.Context, sender auth.EmailSender, to string) error {
	to = strings.TrimSpace(to)
	if to == "" {
		return fmt.Errorf("%w: recipient email is required", ErrInvalidInput)
	}
	if sender == nil {
		return errors.New("email sender is not configured")
	}
	return sender.Send(ctx, to, "Trudesk Go — SMTP Test Email", "Your outbound SMTP configuration is working properly.")
}
