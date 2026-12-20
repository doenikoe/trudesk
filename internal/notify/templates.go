package notify

import (
	"bytes"
	"fmt"
	"html/template"
	"strings"
)

// EventKind identifies the type of transactional email notification.
type EventKind string

const (
	EventTicketCreated  EventKind = "ticket_created"
	EventTicketAssigned EventKind = "ticket_assigned"
	EventPublicReply    EventKind = "public_reply"
	EventStatusChanged  EventKind = "status_changed"
	EventPasswordReset  EventKind = "password_reset"
)

// TemplateData holds fields rendered into plain-text and HTML email templates.
type TemplateData struct {
	Kind      EventKind
	TicketUID int64
	Subject   string
	ActorName string
	Status    string
	Body      string
	ActionURL string
}

var htmlBaseTmpl = template.Must(template.New("email").Parse(`<!DOCTYPE html>
<html lang="en">
<head><meta charset="UTF-8"><title>{{.EmailSubject}}</title></head>
<body style="font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif; color: #0f172a; line-height: 1.5; max-width: 600px; margin: 0 auto; padding: 16px;">
  <h2 style="margin: 0 0 12px; font-size: 18px;">{{.Heading}}</h2>
  {{if .Intro}}<p style="margin: 0 0 12px;">{{.Intro}}</p>{{end}}
  {{if .Body}}<div style="background: #f8fafc; border-left: 3px solid #2563eb; padding: 12px; margin: 12px 0; white-space: pre-wrap;">{{.Body}}</div>{{end}}
  {{if .ActionURL}}<p style="margin: 16px 0;"><a href="{{.ActionURL}}" style="background: #2563eb; color: #ffffff; text-decoration: none; padding: 8px 14px; border-radius: 6px; display: inline-block;">Open Link</a></p>{{end}}
  <hr style="border: none; border-top: 1px solid #e2e8f0; margin: 20px 0;">
  <p style="font-size: 12px; color: #64748b; margin: 0;">Trudesk Go Notification</p>
</body>
</html>`))

func subjectTag(uid int64) string {
	if uid <= 0 {
		return ""
	}
	return fmt.Sprintf("[#%d] ", uid)
}

// Render builds the email subject, plain-text body, and escaped HTML body for data.Kind.
func Render(data TemplateData) (subject, textBody, htmlBody string, err error) {
	tag := subjectTag(data.TicketUID)
	var heading, intro string

	switch data.Kind {
	case EventTicketCreated:
		subject = fmt.Sprintf("%sNew Ticket: %s", tag, strings.TrimSpace(data.Subject))
		heading = "New Ticket Created"
		intro = fmt.Sprintf("Ticket %s%s was created by %s.", tag, data.Subject, data.ActorName)
	case EventTicketAssigned:
		subject = fmt.Sprintf("%sTicket Assigned: %s", tag, strings.TrimSpace(data.Subject))
		heading = "Ticket Assigned"
		intro = fmt.Sprintf("Ticket %s%s has been assigned by %s.", tag, data.Subject, data.ActorName)
	case EventPublicReply:
		subject = fmt.Sprintf("%sNew Reply: %s", tag, strings.TrimSpace(data.Subject))
		heading = "New Public Reply"
		intro = fmt.Sprintf("%s posted a public reply on ticket %s%s.", data.ActorName, tag, data.Subject)
	case EventStatusChanged:
		subject = fmt.Sprintf("%sStatus Updated (%s): %s", tag, strings.TrimSpace(data.Status), strings.TrimSpace(data.Subject))
		heading = "Ticket Status Updated"
		intro = fmt.Sprintf("Ticket %s%s was moved to %s by %s.", tag, data.Subject, data.Status, data.ActorName)
	case EventPasswordReset:
		subject = "Password Reset Request"
		heading = "Password Reset Request"
		intro = "Use the link below to reset your password."
	default:
		return "", "", "", fmt.Errorf("unsupported email event kind: %q", data.Kind)
	}

	var txt strings.Builder
	txt.WriteString(heading)
	txt.WriteString("\n\n")
	if intro != "" {
		txt.WriteString(intro)
		txt.WriteString("\n\n")
	}
	if strings.TrimSpace(data.Body) != "" {
		txt.WriteString(data.Body)
		txt.WriteString("\n\n")
	}
	if strings.TrimSpace(data.ActionURL) != "" {
		txt.WriteString("Link: ")
		txt.WriteString(data.ActionURL)
		txt.WriteString("\n")
	}

	var htmlBuf bytes.Buffer
	err = htmlBaseTmpl.Execute(&htmlBuf, struct {
		EmailSubject string
		Heading      string
		Intro        string
		Body         string
		ActionURL    string
	}{
		EmailSubject: subject,
		Heading:      heading,
		Intro:        intro,
		Body:         data.Body,
		ActionURL:    data.ActionURL,
	})
	if err != nil {
		return "", "", "", fmt.Errorf("render html template: %w", err)
	}

	return sanitizeHeader(subject), txt.String(), htmlBuf.String(), nil
}
