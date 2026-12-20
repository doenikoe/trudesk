package taskrunner

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/inbound"
)

// OverdueTicket describes a ticket newly flagged as overdue by CheckOverdueTickets.
type OverdueTicket struct {
	ID         string
	UID        int64
	Subject    string
	AssigneeID string
}

// CleanupResult summarizes rows deleted by CleanupExpiredSessionsAndTokens.
type CleanupResult struct {
	ExpiredSessions    int64
	ExpiredResetTokens int64
}

// CheckOverdueTickets flags open (non-resolved, non-closed) tickets whose age exceeds
// their priority's overdue_in_minutes threshold. Newly flagged tickets are passed to onOverdue.
func CheckOverdueTickets(ctx context.Context, pool *pgxpool.Pool, onOverdue func(ctx context.Context, t OverdueTicket)) ([]OverdueTicket, error) {
	// Clear overdue flag on resolved/closed tickets.
	if _, err := pool.Exec(ctx, `
		UPDATE tickets t
		SET is_overdue = FALSE, overdue_at = NULL
		FROM ticket_statuses ts
		WHERE t.status_id = ts.id
		  AND t.is_overdue = TRUE
		  AND (ts.is_closed = TRUE OR ts.is_resolved = TRUE)
	`); err != nil {
		return nil, err
	}

	rows, err := pool.Query(ctx, `
		UPDATE tickets t
		SET is_overdue = TRUE, overdue_at = NOW(), updated_at = NOW()
		FROM ticket_priorities tp, ticket_statuses ts
		WHERE t.priority_id = tp.id
		  AND t.status_id = ts.id
		  AND t.is_overdue = FALSE
		  AND ts.is_closed = FALSE
		  AND ts.is_resolved = FALSE
		  AND NOW() > (t.created_at + make_interval(mins => tp.overdue_in_minutes))
		RETURNING t.id::text, t.uid, t.subject, COALESCE(t.assignee_id::text, '')
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	flagged := make([]OverdueTicket, 0)
	for rows.Next() {
		var ot OverdueTicket
		if err := rows.Scan(&ot.ID, &ot.UID, &ot.Subject, &ot.AssigneeID); err != nil {
			return nil, err
		}
		flagged = append(flagged, ot)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if onOverdue != nil {
		for _, ot := range flagged {
			onOverdue(ctx, ot)
		}
	}
	return flagged, nil
}

// CleanupExpiredSessionsAndTokens deletes expired sessions and used/expired password reset tokens
// without touching active sessions or valid unused reset tokens.
func CleanupExpiredSessionsAndTokens(ctx context.Context, pool *pgxpool.Pool) (CleanupResult, error) {
	var res CleanupResult

	ctSess, err := pool.Exec(ctx, `DELETE FROM sessions WHERE expires_at <= NOW()`)
	if err != nil {
		return res, err
	}
	res.ExpiredSessions = ctSess.RowsAffected()

	ctTok, err := pool.Exec(ctx, `DELETE FROM password_reset_tokens WHERE expires_at <= NOW() OR used_at IS NOT NULL`)
	if err != nil {
		return res, err
	}
	res.ExpiredResetTokens = ctTok.RowsAffected()

	return res, nil
}

// NewIMAPPollJob wraps an inbound.Poller so it runs on the background task runner schedule.
func NewIMAPPollJob(poller *inbound.Poller, interval time.Duration, logger *slog.Logger) Job {
	if interval <= 0 {
		interval = time.Minute
	}
	if logger == nil {
		logger = slog.Default()
	}
	return Job{
		Name:     "imap_mail_check",
		Interval: interval,
		Run: func(ctx context.Context) error {
			if poller == nil {
				return nil
			}
			processed := poller.PollOnce(ctx)
			if processed > 0 {
				logger.Info("IMAP background poll completed", "processed", processed)
			}
			return nil
		},
	}
}
