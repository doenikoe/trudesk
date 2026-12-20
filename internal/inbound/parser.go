package inbound

import (
	"regexp"
	"strconv"
	"strings"
)

// InboundMessage represents a parsed email fetched from an IMAP mailbox.
type InboundMessage struct {
	MessageID  string
	FromEmail  string
	FromName   string
	Subject    string
	Body       string
	InReplyTo  string
	References string
}

var (
	// Matches [#1001] in email subject or headers (plain numeric UID, no prefix).
	bracketUIDPattern = regexp.MustCompile(`\[#(\d+)\]`)
	// Matches standalone #1001 reference.
	hashUIDPattern = regexp.MustCompile(`(?:^|\s)#(\d+)\b`)
	// Matches common "On <date> <person> wrote:" quote header.
	onWrotePattern = regexp.MustCompile(`(?i)^on .+ wrote:\s*$`)
)

// ExtractTicketUID extracts a plain numeric ticket UID from subject, In-Reply-To, or References headers.
// Returns (uid, true) when a positive numeric UID is found, otherwise (0, false).
func ExtractTicketUID(subject, inReplyTo, references string) (int64, bool) {
	for _, field := range []string{subject, inReplyTo, references} {
		if m := bracketUIDPattern.FindStringSubmatch(field); len(m) == 2 {
			if uid, err := strconv.ParseInt(m[1], 10, 64); err == nil && uid > 0 {
				return uid, true
			}
		}
	}
	if m := hashUIDPattern.FindStringSubmatch(subject); len(m) == 2 {
		if uid, err := strconv.ParseInt(m[1], 10, 64); err == nil && uid > 0 {
			return uid, true
		}
	}
	return 0, false
}

// StripQuotedReply removes common quoted email history lines while preserving the sender's new text.
func StripQuotedReply(body string) string {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if onWrotePattern.MatchString(trimmed) || strings.HasPrefix(trimmed, "-----Original Message-----") {
			break
		}
		if strings.HasPrefix(trimmed, ">") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}
