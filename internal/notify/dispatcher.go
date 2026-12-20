package notify

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/smtp"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"
)

const defaultQueueSize = 128

// EmailMessage represents an outbound multipart (plain-text + HTML) email message.
type EmailMessage struct {
	To             string
	Subject        string
	TextBody       string
	HTMLBody       string
	IsInternalNote bool
	RecipientRole  string
}

// Transport sends a prepared EmailMessage over SMTP (or a mock in tests).
type Transport interface {
	Send(ctx context.Context, msg EmailMessage) error
}

// sanitizeHeader strips CR/LF to prevent SMTP header injection.
func sanitizeHeader(v string) string {
	v = strings.ReplaceAll(v, "\r", "")
	v = strings.ReplaceAll(v, "\n", "")
	return strings.TrimSpace(v)
}

// SMTPTransport dispatches multipart/alternative emails via SMTP (e.g., Mailpit in dev/CI).
type SMTPTransport struct {
	Addr string
	From string
	Auth smtp.Auth
}

// Send formats and delivers msg via SMTP.
func (t SMTPTransport) Send(_ context.Context, msg EmailMessage) error {
	cleanTo := sanitizeHeader(msg.To)
	cleanFrom := sanitizeHeader(t.From)
	cleanSubject := sanitizeHeader(msg.Subject)
	if cleanTo == "" || cleanFrom == "" {
		return errors.New("recipient and sender addresses are required")
	}

	var b [12]byte
	_, _ = rand.Read(b[:])
	boundary := "trudesk-" + hex.EncodeToString(b[:])

	var raw strings.Builder
	fmt.Fprintf(&raw, "From: %s\r\n", cleanFrom)
	fmt.Fprintf(&raw, "To: %s\r\n", cleanTo)
	fmt.Fprintf(&raw, "Subject: %s\r\n", cleanSubject)
	raw.WriteString("MIME-Version: 1.0\r\n")
	fmt.Fprintf(&raw, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", boundary)
	fmt.Fprintf(&raw, "--%s\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s\r\n", boundary, msg.TextBody)
	fmt.Fprintf(&raw, "--%s\r\nContent-Type: text/html; charset=UTF-8\r\n\r\n%s\r\n", boundary, msg.HTMLBody)
	fmt.Fprintf(&raw, "--%s--\r\n", boundary)

	return smtp.SendMail(t.Addr, t.Auth, cleanFrom, []string{cleanTo}, []byte(raw.String()))
}

// Dispatcher queues and sends email notifications asynchronously so HTTP requests
// are never blocked or failed by temporary SMTP outages.
type Dispatcher struct {
	transport Transport
	logger    *slog.Logger
	queue     chan EmailMessage
	wg        sync.WaitGroup
	once      sync.Once
	closed    bool
	mu        sync.RWMutex
}

// NewDispatcher creates and starts a background async email worker.
func NewDispatcher(transport Transport, logger *slog.Logger, queueSize int) *Dispatcher {
	if queueSize <= 0 {
		queueSize = defaultQueueSize
	}
	if logger == nil {
		logger = slog.Default()
	}
	d := &Dispatcher{
		transport: transport,
		logger:    logger,
		queue:     make(chan EmailMessage, queueSize),
	}
	d.wg.Add(1)
	go d.worker()
	return d
}

func (d *Dispatcher) worker() {
	defer d.wg.Done()
	for msg := range d.queue {
		if d.transport == nil {
			continue
		}
		if err := d.transport.Send(context.Background(), msg); err != nil {
			d.logger.Error("failed to send SMTP notification",
				"to", msg.To,
				"subject", msg.Subject,
				"error", err,
			)
		}
	}
}

// Enqueue schedules msg for asynchronous delivery.
// Hard Privacy Rule: internal note messages addressed to a Customer are strictly dropped and logged.
// Returns false if the message was dropped (privacy rule, full queue, or closed dispatcher).
func (d *Dispatcher) Enqueue(msg EmailMessage) bool {
	if msg.IsInternalNote && strings.EqualFold(strings.TrimSpace(msg.RecipientRole), "customer") {
		d.logger.Warn("blocked internal note email to customer recipient", "to", msg.To)
		return false
	}

	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.closed {
		return false
	}

	select {
	case d.queue <- msg:
		return true
	default:
		d.logger.Warn("email notification queue full; dropping message", "to", msg.To, "subject", msg.Subject)
		return false
	}
}

// EnqueueEvent renders a template and enqueues it for async delivery.
func (d *Dispatcher) EnqueueEvent(to, recipientRole string, data TemplateData) error {
	subj, txt, html, err := Render(data)
	if err != nil {
		return err
	}
	d.Enqueue(EmailMessage{
		To:            to,
		Subject:       subj,
		TextBody:      txt,
		HTMLBody:      html,
		RecipientRole: recipientRole,
	})
	return nil
}

// NotifyInternalNoteEmail filters candidateUserIDs at the SQL level so only active staff
// (Admin, Supervisor, Support Agent) receive internal note email alerts.
// Customers are strictly excluded from ever receiving ticket_notes emails.
func (d *Dispatcher) NotifyInternalNoteEmail(ctx context.Context, pool *pgxpool.Pool, candidateUserIDs []string, subject, body, actionURL string) (int, error) {
	if len(candidateUserIDs) == 0 {
		return 0, nil
	}

	rows, err := pool.Query(ctx, `
		SELECT u.email, r.normalized
		FROM users u
		JOIN roles r ON r.id = u.role_id
		WHERE u.id::text = ANY($1)
		  AND u.is_active = TRUE
		  AND (r.is_admin = TRUE OR r.is_agent = TRUE)
	`, candidateUserIDs)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	enqueued := 0
	for rows.Next() {
		var email, role string
		if err := rows.Scan(&email, &role); err != nil {
			return enqueued, err
		}
		if d.Enqueue(EmailMessage{
			To:             email,
			Subject:        sanitizeHeader(subject),
			TextBody:       body + "\n" + actionURL,
			HTMLBody:       "<p>" + body + "</p>",
			IsInternalNote: true,
			RecipientRole:  role,
		}) {
			enqueued++
		}
	}
	return enqueued, rows.Err()
}

// Close stops accepting new messages and waits for queued emails to drain.
func (d *Dispatcher) Close() {
	d.once.Do(func() {
		d.mu.Lock()
		d.closed = true
		close(d.queue)
		d.mu.Unlock()
	})
	d.wg.Wait()
}
