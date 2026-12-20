package report

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// DateRange filters report metrics to tickets created within [From, To].
type DateRange struct {
	From *time.Time `json:"from,omitempty"`
	To   *time.Time `json:"to,omitempty"`
}

// BreakdownItem holds a label and its live ticket count.
type BreakdownItem struct {
	Label string `json:"label"`
	Count int    `json:"count"`
}

// Summary contains live PostgreSQL dashboard counts and workload breakdowns (UAT-09).
type Summary struct {
	Period     DateRange       `json:"period"`
	Total      int             `json:"total"`
	Open       int             `json:"open"`
	Pending    int             `json:"pending"`
	Resolved   int             `json:"resolved"`
	Closed     int             `json:"closed"`
	ByAgent    []BreakdownItem `json:"by_agent"`
	ByTeam     []BreakdownItem `json:"by_team"`
	ByPriority []BreakdownItem `json:"by_priority"`
}

// Service computes live dashboard statistics from PostgreSQL.
// Management reports strictly exclude ticket_notes content.
type Service struct {
	pool *pgxpool.Pool
}

// NewService constructs a report Service backed by pool.
func NewService(pool *pgxpool.Pool) *Service {
	return &Service{pool: pool}
}

// GetSummary queries live ticket counts and breakdowns within range.
func (s *Service) GetSummary(ctx context.Context, dr DateRange) (Summary, error) {
	sum := Summary{
		Period:     dr,
		ByAgent:    make([]BreakdownItem, 0),
		ByTeam:     make([]BreakdownItem, 0),
		ByPriority: make([]BreakdownItem, 0),
	}

	// 1. Totals by status
	err := s.pool.QueryRow(ctx, `
		SELECT
			COUNT(*)::int,
			COUNT(*) FILTER (WHERE LOWER(ts.name) = 'open')::int,
			COUNT(*) FILTER (WHERE LOWER(ts.name) = 'pending')::int,
			COUNT(*) FILTER (WHERE ts.is_resolved = TRUE OR LOWER(ts.name) = 'resolved')::int,
			COUNT(*) FILTER (WHERE ts.is_closed = TRUE OR LOWER(ts.name) = 'closed')::int
		FROM tickets t
		JOIN ticket_statuses ts ON ts.id = t.status_id
		WHERE ($1::timestamptz IS NULL OR t.created_at >= $1)
		  AND ($2::timestamptz IS NULL OR t.created_at <= $2)
	`, dr.From, dr.To).Scan(&sum.Total, &sum.Open, &sum.Pending, &sum.Resolved, &sum.Closed)
	if err != nil {
		return Summary{}, err
	}

	// 2. Breakdown by Agent
	sum.ByAgent, err = s.queryBreakdown(ctx, `
		SELECT COALESCE(NULLIF(u.full_name, ''), u.username, 'Unassigned') AS label,
		       COUNT(*)::int AS cnt
		FROM tickets t
		LEFT JOIN users u ON u.id = t.assignee_id
		WHERE ($1::timestamptz IS NULL OR t.created_at >= $1)
		  AND ($2::timestamptz IS NULL OR t.created_at <= $2)
		GROUP BY label
		ORDER BY cnt DESC, label ASC
	`, dr)
	if err != nil {
		return Summary{}, err
	}

	// 3. Breakdown by Team
	sum.ByTeam, err = s.queryBreakdown(ctx, `
		SELECT COALESCE(tm.name, 'Unassigned') AS label,
		       COUNT(*)::int AS cnt
		FROM tickets t
		LEFT JOIN teams tm ON tm.id = t.team_id
		WHERE ($1::timestamptz IS NULL OR t.created_at >= $1)
		  AND ($2::timestamptz IS NULL OR t.created_at <= $2)
		GROUP BY label
		ORDER BY cnt DESC, label ASC
	`, dr)
	if err != nil {
		return Summary{}, err
	}

	// 4. Breakdown by Priority
	sum.ByPriority, err = s.queryBreakdown(ctx, `
		SELECT tp.name AS label,
		       COUNT(*)::int AS cnt
		FROM tickets t
		JOIN ticket_priorities tp ON tp.id = t.priority_id
		WHERE ($1::timestamptz IS NULL OR t.created_at >= $1)
		  AND ($2::timestamptz IS NULL OR t.created_at <= $2)
		GROUP BY tp.name, tp.sort_order
		ORDER BY tp.sort_order ASC, tp.name ASC
	`, dr)
	if err != nil {
		return Summary{}, err
	}

	return sum, nil
}

func (s *Service) queryBreakdown(ctx context.Context, query string, dr DateRange) ([]BreakdownItem, error) {
	rows, err := s.pool.Query(ctx, query, dr.From, dr.To)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]BreakdownItem, 0)
	for rows.Next() {
		var it BreakdownItem
		if err := rows.Scan(&it.Label, &it.Count); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}
