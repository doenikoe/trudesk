package inbound

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/auth"
	"github.com/doenikoe/trudesk/internal/db"
	"github.com/doenikoe/trudesk/internal/ticket"
)

func TestExtractTicketUIDAndStripQuotedReply(t *testing.T) {
	tests := []struct {
		subject string
		inReply string
		refs    string
		wantUID int64
		wantOK  bool
	}{
		{"Re: [#1001] VPN Timeout", "", "", 1001, true},
		{"Follow up", "<msg-1@example.com>", "ref-[#2045]@example.com", 2045, true},
		{"Help with #3009", "", "", 3009, true},
		{"Brand new support request", "", "", 0, false},
	}
	for _, tc := range tests {
		got, ok := ExtractTicketUID(tc.subject, tc.inReply, tc.refs)
		if ok != tc.wantOK || got != tc.wantUID {
			t.Errorf("ExtractTicketUID(%q, %q, %q) = (%d, %v), want (%d, %v)",
				tc.subject, tc.inReply, tc.refs, got, ok, tc.wantUID, tc.wantOK)
		}
	}

	raw := "Thanks, restarting fixed it.\n\nOn Sun, Dec 20, 2026 at 9:00 AM Agent wrote:\n> Please restart your VPN client.\n> Let us know."
	got := StripQuotedReply(raw)
	if got != "Thanks, restarting fixed it." {
		t.Fatalf("StripQuotedReply = %q, want %q", got, "Thanks, restarting fixed it.")
	}
}

type mockFetcher struct {
	msgs   []InboundMessage
	err    error
	marked []string
}

func (m *mockFetcher) FetchUnread(_ context.Context) ([]InboundMessage, error) {
	if m.err != nil {
		return nil, m.err
	}
	return m.msgs, nil
}

func (m *mockFetcher) MarkRead(_ context.Context, messageID string) error {
	m.marked = append(m.marked, messageID)
	return nil
}

func TestPollerLogsErrorsWithoutCrashing(t *testing.T) {
	f := &mockFetcher{err: errors.New("imap timeout")}
	pl := NewPoller(Config{Enabled: true}, f, &Processor{}, slog.Default())
	if n := pl.PollOnce(context.Background()); n != 0 {
		t.Fatalf("expected 0 processed on fetch error, got %d", n)
	}
}

func TestInboundEmailToTicketIntegration(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping PostgreSQL inbound IMAP integration test")
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	defer pool.Close()

	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatalf("MigrateUp: %v", err)
	}
	if err := db.Seed(ctx, pool, db.SeedOptions{
		AdminEmail:    "admin@example.com",
		AdminPassword: "InitialPassword!123",
	}); err != nil {
		t.Fatalf("Seed: %v", err)
	}

	senderEmail := "p304-customer@example.com"
	_, _ = pool.Exec(ctx, `DELETE FROM tickets WHERE email_message_id = '<p304-msg-1@example.com>'`)
	_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email = $1`, senderEmail)
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM tickets WHERE email_message_id = '<p304-msg-1@example.com>'`)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email = $1`, senderEmail)
	}()

	tktSvc := ticket.NewService(pool)
	proc := NewProcessor(pool, tktSvc, slog.Default())

	replyHookFired := false
	proc.SetReplyHook(func(_ context.Context, res ProcessResult, _ InboundMessage) {
		if res.IsReply {
			replyHookFired = true
		}
	})

	// 1. New inbound email creates ticket and auto-provisions customer account
	res1, err := proc.Process(ctx, InboundMessage{
		MessageID: "<p304-msg-1@example.com>",
		FromEmail: senderEmail,
		FromName:  "Email Customer",
		Subject:   "P3-04 Printer offline",
		Body:      "Office printer stopped responding.",
	})
	if err != nil {
		t.Fatalf("Process new ticket: %v", err)
	}
	if res1.IsReply || res1.Duplicate || res1.TicketUID < 1001 {
		t.Fatalf("unexpected create result: %+v", res1)
	}

	// 2. Duplicate Message-ID is skipped safely
	dup, err := proc.Process(ctx, InboundMessage{
		MessageID: "<p304-msg-1@example.com>",
		FromEmail: senderEmail,
		Subject:   "P3-04 Printer offline",
		Body:      "Office printer stopped responding.",
	})
	if err != nil || !dup.Duplicate || dup.TicketID != res1.TicketID {
		t.Fatalf("expected duplicate detection, got %+v err=%v", dup, err)
	}

	// 3. Reply email referencing [#UID] appends to ticket_comments (never ticket_notes)
	resReply, err := proc.Process(ctx, InboundMessage{
		MessageID: "<p304-msg-2@example.com>",
		FromEmail: senderEmail,
		Subject:   fmt.Sprintf("Re: [#%d] P3-04 Printer offline", res1.TicketUID),
		Body:      "I rebooted it and got code E-42.\n\nOn Sun, Dec 20, 2026 Agent wrote:\n> Did you reboot?",
	})
	if err != nil {
		t.Fatalf("Process reply: %v", err)
	}
	if !resReply.IsReply || resReply.TicketID != res1.TicketID || !replyHookFired {
		t.Fatalf("unexpected reply result: %+v hook=%v", resReply, replyHookFired)
	}

	var senderID string
	_ = pool.QueryRow(ctx, `SELECT id::text FROM users WHERE email = $1`, senderEmail).Scan(&senderID)
	cust := auth.AuthenticatedUser{ID: senderID, RoleNormalized: "customer", IsActive: true}

	comments, err := tktSvc.ListComments(ctx, cust, res1.TicketID)
	if err != nil || len(comments) != 1 || !strings.Contains(comments[0].Body, "code E-42") || strings.Contains(comments[0].Body, "Did you reboot?") {
		t.Fatalf("unexpected comments after inbound reply: %+v err=%v", comments, err)
	}
	var noteCount int
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM ticket_notes WHERE ticket_id = $1`, res1.TicketID).Scan(&noteCount)
	if noteCount != 0 {
		t.Fatalf("inbound email must never write to ticket_notes, got %d", noteCount)
	}
}
