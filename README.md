# Trudesk Go

A lightweight, self-contained open-source help desk and ticketing system built with **Go 1.23+**, **chi**, **templ**, **HTMX**, **Alpine.js**, **Tailwind CSS**, and **PostgreSQL 16**.

## Features

- **Core Ticketing (`internal/ticket`):** Sequential plain numeric ticket IDs (`#1001` via `ticket_uid_seq`), metadata/tags, assignment (`assignee_id`, `team_id`, `department_id`), immutable audit history (`ticket_history`), lifecycle transitions (`Open` -> `Pending` -> `Resolved` -> `Closed`), attachments with MIME sniffing & size limits, and ticket templates.
- **Hard Privacy & RBAC Isolation (`internal/auth`, `internal/org`):** Separate `ticket_comments` (public) and `ticket_notes` (internal staff-only) tables, strict customer isolation (`UAT-04`), server-side SHA-256 sessions, `argon2id` password hashing, CSRF double-submit cookie protection, and trusted-proxy rate limiting.
- **Optional SSO (`internal/auth/oidc.go`, `internal/auth/ldap.go`):** Pluggable Generic OIDC and LDAP adapters toggled purely via environment variables while keeping RBAC strictly in PostgreSQL.
- **Full-Text Search (`internal/ticket/search.go`):** Native PostgreSQL `tsvector` + `pg_trgm` GIN indexes with multi-criteria filters and pagination (no Elasticsearch required).
- **Real-Time & Email (`internal/realtime`, `internal/notify`, `internal/inbound`):** Per-user Server-Sent Events (SSE) hub, persistent notification center, async multipart SMTP dispatcher with header sanitization, and IMAP inbound email-to-ticket polling.
- **Direct Messages (`internal/chat`):** Isolated 1-on-1 conversations with unread counters and real-time hooks.
- **Admin, Reporting & Backups (`internal/settings`, `internal/report`, `internal/notice`, `internal/backup`):** Master data CRUD, JSONB system/SMTP settings, live summary dashboard with lightweight pure-Go PDF 1.4 export, scheduled internal notices, and Admin-only JSON/CSV/ZIP backup archives.
- **Background Task Runner (`internal/taskrunner`):** Pure-Go ticker scheduler for overdue ticket flagging, expired session/token cleanup, and optional IMAP polling.
- **REST API v1 (`internal/api`):** SHA-256 hashed personal access tokens (`Authorization: Bearer <token>` or `accesstoken`), simple `?page=1&limit=20` pagination, and RBAC parity.
- **i18n Foundation (`internal/i18n`):** Embedded JSON catalog (`en` MVP) with precedence-based locale middleware.

## Quickstart

```bash
cp .env.example .env
# Edit .env with your PostgreSQL URL, ADMIN_EMAIL, and a strong ADMIN_PASSWORD
docker compose up -d
```

To run migrations and seed the database manually:

```bash
go run ./cmd/server migrate up
go run ./cmd/server seed
go run ./cmd/server
```

## Documentation

- [Deployment Guide](docs/Deployment-Guide.md)
- [User Manual Quickstart](docs/User-Manual-Quickstart.md)
- [REST API v1](docs/api-v1.md)
- [Backup & Restore](docs/backup-restore.md)
- [Release Gate Checklist](docs/Release-Checklist.md)

## Testing

```bash
go vet ./...
DATABASE_URL="postgres://postgres:postgres@localhost:5432/trudesk_test?sslmode=disable" \
  go test -p 1 -v -race -count=1 ./...
go build ./cmd/server
```

## License

Licensed under the terms in [LICENSE](LICENSE).
