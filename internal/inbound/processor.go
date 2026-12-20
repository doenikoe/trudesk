package inbound

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/auth"
	"github.com/doenikoe/trudesk/internal/db"
	"github.com/doenikoe/trudesk/internal/ticket"
)

// Config holds IMAP polling configuration loaded from environment variables.
type Config struct {
	Enabled      bool
	Host         string
	Port         int
	User         string
	Password     string
	Mailbox      string
	PollInterval time.Duration
}

// ProcessResult describes the outcome of ingesting a single inbound email.
type ProcessResult struct {
	TicketID  string
	TicketUID int64
	CommentID string
	IsReply   bool
	Duplicate bool
}

// Fetcher retrieves unread messages from a mailbox and marks processed messages as read.
type Fetcher interface {
	FetchUnread(ctx context.Context) ([]InboundMessage, error)
	MarkRead(ctx context.Context, messageID string) error
}

// Processor converts parsed inbound emails into new tickets or public replies in ticket_comments.
// Inbound emails NEVER read from or write to ticket_notes.
type Processor struct {
	pool    *pgxpool.Pool
	tickets *ticket.Service
	logger  *slog.Logger
	onReply func(ctx context.Context, res ProcessResult, msg InboundMessage)
}

// NewProcessor constructs a Processor backed by pool and ticket service.
func NewProcessor(pool *pgxpool.Pool, tickets *ticket.Service, logger *slog.Logger) *Processor {
	if logger == nil {
		logger = slog.Default()
	}
	return &Processor{
		pool:    pool,
		tickets: tickets,
		logger:  logger,
	}
}

// SetReplyHook registers an optional callback fired after an inbound reply appends to ticket_comments.
func (p *Processor) SetReplyHook(fn func(ctx context.Context, res ProcessResult, msg InboundMessage)) {
	p.onReply = fn
}

func (p *Processor) resolveOrCreateSender(ctx context.Context, email, name string) (auth.AuthenticatedUser, error) {
	normEmail := strings.ToLower(strings.TrimSpace(email))
	if normEmail == "" {
		return auth.AuthenticatedUser{}, errors.New("sender email is required")
	}

	var u auth.AuthenticatedUser
	err := p.pool.QueryRow(ctx, `
		SELECT u.id::text, u.email, u.username, u.full_name,
		       u.role_id::text, r.normalized, r.is_admin, r.is_agent, u.is_active
		FROM users u
		JOIN roles r ON r.id = u.role_id
		WHERE LOWER(u.email) = $1
		LIMIT 1
	`, normEmail).Scan(
		&u.ID, &u.Email, &u.Username, &u.FullName,
		&u.RoleID, &u.RoleNormalized, &u.IsAdmin, &u.IsAgent, &u.IsActive,
	)
	if err == nil {
		if !u.IsActive {
			return auth.AuthenticatedUser{}, errors.New("sender account is deactivated")
		}
		return u, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return auth.AuthenticatedUser{}, err
	}

	// Provision a new customer account with a random password hash.
	var randBytes [16]byte
	_, _ = rand.Read(randBytes[:])
	randomPass := hex.EncodeToString(randBytes[:])
	pwHash, err := db.HashPassword(randomPass)
	if err != nil {
		return auth.AuthenticatedUser{}, err
	}

	localPart := strings.Split(normEmail, "@")[0]
	username := fmt.Sprintf("%s_%s", localPart, hex.EncodeToString(randBytes[:3]))
	fullName := strings.TrimSpace(name)
	if fullName == "" {
		fullName = localPart
	}

	err = p.pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT $1, $2, $3, $4, r.id, TRUE
		FROM roles r
		WHERE r.normalized = 'customer'
		RETURNING id::text, email, username, full_name, role_id::text, is_active
	`, normEmail, username, fullName, pwHash).Scan(
		&u.ID, &u.Email, &u.Username, &u.FullName, &u.RoleID, &u.IsActive,
	)
	if err != nil {
		return auth.AuthenticatedUser{}, err
	}
	u.RoleNormalized = "customer"
	return u, nil
}

// Process converts a single InboundMessage into either a public comment on an existing ticket
// or a brand-new ticket (with email_message_id deduplication).
func (p *Processor) Process(ctx context.Context, msg InboundMessage) (ProcessResult, error) {
	msgID := strings.TrimSpace(msg.MessageID)
	sender, err := p.resolveOrCreateSender(ctx, msg.FromEmail, msg.FromName)
	if err != nil {
		return ProcessResult{}, err
	}

	cleanBody := StripQuotedReply(msg.Body)
	if cleanBody == "" {
		cleanBody = strings.TrimSpace(msg.Body)
	}
	if cleanBody == "" {
		cleanBody = "(empty email body)"
	}

	// 1. Check if this email references an existing plain numeric ticket UID -> append to ticket_comments.
	if uid, ok := ExtractTicketUID(msg.Subject, msg.InReplyTo, msg.References); ok {
		var ticketID string
		err := p.pool.QueryRow(ctx, `SELECT id::text FROM tickets WHERE uid = $1`, uid).Scan(&ticketID)
		if err == nil {
			comment, err := p.tickets.AddComment(ctx, sender, ticketID, cleanBody)
			if err != nil {
				return ProcessResult{}, err
			}
			res := ProcessResult{
				TicketID:  ticketID,
				TicketUID: uid,
				CommentID: comment.ID,
				IsReply:   true,
			}
			if p.onReply != nil {
				p.onReply(ctx, res, msg)
			}
			return res, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return ProcessResult{}, err
		}
	}

	// 2. Deduplicate new tickets by email_message_id.
	if msgID != "" {
		var existingID string
		var existingUID int64
		err := p.pool.QueryRow(ctx, `SELECT id::text, uid FROM tickets WHERE email_message_id = $1`, msgID).Scan(&existingID, &existingUID)
		if err == nil {
			return ProcessResult{
				TicketID:  existingID,
				TicketUID: existingUID,
				Duplicate: true,
			}, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return ProcessResult{}, err
		}
	}

	// 3. Create new ticket.
	subject := strings.TrimSpace(msg.Subject)
	if subject == "" {
		subject = "(no subject)"
	}
	tkt, err := p.tickets.Create(ctx, sender, ticket.CreateInput{
		Subject: subject,
		Issue:   cleanBody,
	})
	if err != nil {
		return ProcessResult{}, err
	}

	if msgID != "" {
		_, _ = p.pool.Exec(ctx, `UPDATE tickets SET email_message_id = $2 WHERE id = $1`, tkt.ID, msgID)
	}

	return ProcessResult{
		TicketID:  tkt.ID,
		TicketUID: tkt.UID,
		IsReply:   false,
	}, nil
}

// Poller periodically fetches unread emails via Fetcher and ingests them via Processor.
// Errors are logged via slog without crashing the server.
type Poller struct {
	cfg       Config
	fetcher   Fetcher
	processor *Processor
	logger    *slog.Logger
}

// NewPoller constructs an IMAP Poller.
func NewPoller(cfg Config, fetcher Fetcher, processor *Processor, logger *slog.Logger) *Poller {
	if logger == nil {
		logger = slog.Default()
	}
	return &Poller{
		cfg:       cfg,
		fetcher:   fetcher,
		processor: processor,
		logger:    logger,
	}
}

// PollOnce executes a single fetch-process-mark cycle and logs any errors cleanly.
func (pl *Poller) PollOnce(ctx context.Context) int {
	if !pl.cfg.Enabled || pl.fetcher == nil || pl.processor == nil {
		return 0
	}
	msgs, err := pl.fetcher.FetchUnread(ctx)
	if err != nil {
		pl.logger.Error("IMAP fetch unread failed", "error", err)
		return 0
	}

	processed := 0
	for _, msg := range msgs {
		res, err := pl.processor.Process(ctx, msg)
		if err != nil {
			pl.logger.Error("failed to process inbound email", "message_id", msg.MessageID, "from", msg.FromEmail, "error", err)
			continue
		}
		if err := pl.fetcher.MarkRead(ctx, msg.MessageID); err != nil {
			pl.logger.Warn("failed to mark inbound email as read", "message_id", msg.MessageID, "error", err)
		}
		pl.logger.Info("inbound email processed", "message_id", msg.MessageID, "ticket_uid", res.TicketUID, "is_reply", res.IsReply, "duplicate", res.Duplicate)
		processed++
	}
	return processed
}

// Run polls continuously until ctx is canceled.
func (pl *Poller) Run(ctx context.Context) {
	if !pl.cfg.Enabled {
		return
	}
	interval := pl.cfg.PollInterval
	if interval <= 0 {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pl.PollOnce(ctx)
		}
	}
}
