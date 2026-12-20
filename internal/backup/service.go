package backup

import (
	"archive/zip"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// TicketExportRow represents a portable ticket record for JSON/CSV exports.
type TicketExportRow struct {
	ID           string     `json:"id"`
	UID          int64      `json:"uid"`
	Subject      string     `json:"subject"`
	Issue        string     `json:"issue"`
	OwnerID      string     `json:"owner_id"`
	AssigneeID   string     `json:"assignee_id,omitempty"`
	DepartmentID string     `json:"department_id,omitempty"`
	TeamID       string     `json:"team_id,omitempty"`
	StatusID     string     `json:"status_id"`
	PriorityID   string     `json:"priority_id"`
	TypeID       string     `json:"type_id"`
	IsOverdue    bool       `json:"is_overdue"`
	ClosedAt     *time.Time `json:"closed_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// ArchiveManifest records metadata inside a logical backup .zip archive.
type ArchiveManifest struct {
	GeneratedAt time.Time      `json:"generated_at"`
	Version     string         `json:"version"`
	Counts      map[string]int `json:"counts"`
}

// Service generates Admin-only JSON, CSV, and .zip logical backup exports from PostgreSQL.
type Service struct {
	pool   *pgxpool.Pool
	logger *slog.Logger
}

// NewService constructs a backup Service.
func NewService(pool *pgxpool.Pool, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{pool: pool, logger: logger}
}

// queryTickets loads tickets ordered by UID for consistent exports.
func (s *Service) queryTickets(ctx context.Context) ([]TicketExportRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, uid, subject, issue, owner_id::text,
		       COALESCE(assignee_id::text, ''), COALESCE(department_id::text, ''),
		       COALESCE(team_id::text, ''), status_id::text, priority_id::text,
		       type_id::text, is_overdue, closed_at, created_at, updated_at
		FROM tickets
		ORDER BY uid ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]TicketExportRow, 0)
	for rows.Next() {
		var r TicketExportRow
		if err := rows.Scan(
			&r.ID, &r.UID, &r.Subject, &r.Issue, &r.OwnerID,
			&r.AssigneeID, &r.DepartmentID, &r.TeamID, &r.StatusID,
			&r.PriorityID, &r.TypeID, &r.IsOverdue, &r.ClosedAt,
			&r.CreatedAt, &r.UpdatedAt,
		); err != nil {
			return nil, err
		}
		items = append(items, r)
	}
	return items, rows.Err()
}

// ExportTicketsJSON writes all tickets as a formatted JSON array to w.
func (s *Service) ExportTicketsJSON(ctx context.Context, w io.Writer) (int, error) {
	items, err := s.queryTickets(ctx)
	if err != nil {
		return 0, err
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(items); err != nil {
		return 0, err
	}
	return len(items), nil
}

// csvSafe neutralizes spreadsheet formula injection for untrusted text fields.
func csvSafe(val string) string {
	if val == "" {
		return ""
	}
	switch val[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + val
	default:
		return val
	}
}

// ExportTicketsCSV writes all tickets as UTF-8 CSV to w.
func (s *Service) ExportTicketsCSV(ctx context.Context, w io.Writer) (int, error) {
	items, err := s.queryTickets(ctx)
	if err != nil {
		return 0, err
	}

	cw := csv.NewWriter(w)
	header := []string{
		"id", "uid", "subject", "issue", "owner_id", "assignee_id",
		"department_id", "team_id", "status_id", "priority_id", "type_id",
		"is_overdue", "closed_at", "created_at", "updated_at",
	}
	if err := cw.Write(header); err != nil {
		return 0, err
	}

	for _, r := range items {
		closedAt := ""
		if r.ClosedAt != nil {
			closedAt = r.ClosedAt.UTC().Format(time.RFC3339)
		}
		row := []string{
			r.ID,
			strconv.FormatInt(r.UID, 10),
			csvSafe(r.Subject),
			csvSafe(r.Issue),
			r.OwnerID,
			r.AssigneeID,
			r.DepartmentID,
			r.TeamID,
			r.StatusID,
			r.PriorityID,
			r.TypeID,
			strconv.FormatBool(r.IsOverdue),
			closedAt,
			r.CreatedAt.UTC().Format(time.RFC3339),
			r.UpdatedAt.UTC().Format(time.RFC3339),
		}
		if err := cw.Write(row); err != nil {
			return 0, err
		}
	}
	cw.Flush()
	return len(items), cw.Error()
}

// WriteArchiveZip streams a logical backup .zip archive containing JSON exports for core entities
// (with sensitive user password_hash omitted) plus a manifest.json summary.
func (s *Service) WriteArchiveZip(ctx context.Context, w io.Writer) (ArchiveManifest, error) {
	zw := zip.NewWriter(w)
	manifest := ArchiveManifest{
		GeneratedAt: time.Now().UTC(),
		Version:     "1",
		Counts:      make(map[string]int),
	}

	writeJSONFile := func(name string, payload any) error {
		fw, err := zw.Create(name)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(fw)
		enc.SetIndent("", "  ")
		return enc.Encode(payload)
	}

	// 1. Tickets
	tickets, err := s.queryTickets(ctx)
	if err != nil {
		return manifest, err
	}
	manifest.Counts["tickets"] = len(tickets)
	if err := writeJSONFile("tickets.json", tickets); err != nil {
		return manifest, err
	}

	// 2. Allowlisted generic JSON exports (excluding password_hash & sensitive secrets)
	type entityQuery struct {
		name  string
		query string
	}
	entities := []entityQuery{
		{
			name:  "ticket_comments",
			query: `SELECT COALESCE(json_agg(t), '[]'::json) FROM (SELECT id, ticket_id, owner_id, body, created_at, updated_at FROM ticket_comments ORDER BY created_at ASC) t`,
		},
		{
			name:  "ticket_notes",
			query: `SELECT COALESCE(json_agg(t), '[]'::json) FROM (SELECT id, ticket_id, owner_id, body, created_at, updated_at FROM ticket_notes ORDER BY created_at ASC) t`,
		},
		{
			name:  "users",
			query: `SELECT COALESCE(json_agg(t), '[]'::json) FROM (SELECT id, email, username, full_name, role_id, is_active, preferred_locale, auth_provider, created_at, updated_at FROM users ORDER BY email ASC) t`,
		},
		{
			name:  "groups",
			query: `SELECT COALESCE(json_agg(t), '[]'::json) FROM (SELECT id, name, description, created_at, updated_at FROM groups ORDER BY name ASC) t`,
		},
		{
			name:  "teams",
			query: `SELECT COALESCE(json_agg(t), '[]'::json) FROM (SELECT id, name, description, created_at, updated_at FROM teams ORDER BY name ASC) t`,
		},
		{
			name:  "departments",
			query: `SELECT COALESCE(json_agg(t), '[]'::json) FROM (SELECT id, name, description, all_groups, public_groups, created_at, updated_at FROM departments ORDER BY name ASC) t`,
		},
		{
			name:  "tags",
			query: `SELECT COALESCE(json_agg(t), '[]'::json) FROM (SELECT id, name, created_at FROM tags ORDER BY name ASC) t`,
		},
		{
			name:  "ticket_attachments",
			query: `SELECT COALESCE(json_agg(t), '[]'::json) FROM (SELECT id, ticket_id, owner_id, storage_key, display_name, content_type, size_bytes, created_at FROM ticket_attachments ORDER BY created_at ASC) t`,
		},
		{
			name:  "settings",
			query: `SELECT COALESCE(json_agg(t), '[]'::json) FROM (SELECT key, CASE WHEN key = 'smtp' THEN value - 'password' ELSE value END AS value, updated_at FROM settings ORDER BY key ASC) t`,
		},
	}

	for _, e := range entities {
		var raw []byte
		if err := s.pool.QueryRow(ctx, e.query).Scan(&raw); err != nil {
			return manifest, fmt.Errorf("export %s: %w", e.name, err)
		}
		var rows []json.RawMessage
		if err := json.Unmarshal(raw, &rows); err == nil {
			manifest.Counts[e.name] = len(rows)
		}
		fw, err := zw.Create(e.name + ".json")
		if err != nil {
			return manifest, err
		}
		if _, err := fw.Write(append([]byte(strings.TrimSpace(string(raw))), '\n')); err != nil {
			return manifest, err
		}
	}

	if err := writeJSONFile("manifest.json", manifest); err != nil {
		return manifest, err
	}
	if err := zw.Close(); err != nil {
		return manifest, err
	}
	return manifest, nil
}
