# AGENTS.md — Trudesk Lightweight Port (Go + PostgreSQL)

This document defines the architecture, conventions, branch strategy, and strict scope guardrails for AI coding agents working on the **Trudesk Lightweight Port** (`doenikoe/trudesk`).

---

## 1. Branch Strategy

| Branch | Purpose | Rules |
| :--- | :--- | :--- |
| **`legacy`** | Read-only archive of the original Node.js / MongoDB / Elasticsearch Trudesk codebase. | **Do not modify.** Use only as a functional reference for feature parity. |
| **`development`** | Active integration branch for the Go-based port. | All porting PRs and commits target `development`. Start from Issue `#5` (`[P1-01]`). |
| **`master`** | Default/upstream branch. | Keep untouched unless explicitly instructed to merge/release. |

---

## 2. Target Tech Stack (Mandatory)

| Layer | Technology | Constraint |
| :--- | :--- | :--- |
| **Backend & HTTP** | Go (`chi` or `Fiber`) | Single binary, structured logging via `log/slog`. |
| **Frontend UI** | Go `templ` + HTMX + Alpine.js + Tailwind CSS | Embed compiled static assets via `embed.FS`. **No separate Node.js runtime or SPA build in production.** |
| **Database** | PostgreSQL (`pgx` + `sqlc`) | Use `goose` or `golang-migrate` for migrations. **No MongoDB.** |
| **Full-Text Search** | PostgreSQL FTS (`tsvector` + `pg_trgm` GIN) | **No Elasticsearch.** Maintain full-text + multi-criteria search parity. |
| **Real-Time** | SSE (Server-Sent Events) / native WebSocket | **No Socket.IO.** |
| **Authentication** | Hybrid: Local Auth (default) + optional Generic OIDC (`coreos/go-oidc/v3`) & LDAP (`go-ldap/ldap/v3`) | Zero vendor lock-in; toggleable via `.env`. RBAC strictly in PostgreSQL. |
| **PDF Export** | Go `maroto` or `gofpdf` | **No headless Chromium / Puppeteer.** |
| **Background Tasks** | In-process Go ticker/scheduler wired to `context.Context` | **No Redis / Celery / external cron container.** |
| **i18n** | Embedded JSON/TOML catalog (`locales/en.json`) | English (`en`) enabled for MVP; architecture ready for future locales. |
| **Deployment** | Multi-stage `Dockerfile` + `docker-compose.yml` | App container + `postgres:16-alpine` only. |

---

## 3. Recommended Project Layout

```text
cmd/server/           # Entry point (serve, migrate up/down, seed)
internal/
  auth/               # AuthProvider interface (local, oidc, ldap), sessions, CSRF, rate limit
  ticket/             # Core ticketing, comments, notes, history, templates, attachments
  chat/               # Direct Messages / Live Chat (conversations, messages)
  db/                 # Migrations, sqlc queries & generated code, seeders
  i18n/               # Locale resolution middleware & translation helpers
  notify/             # Outbound SMTP dispatcher & inbound IMAP poller
  realtime/           # SSE/WebSocket hub scoped by user & RBAC
  report/             # Dashboard aggregations & PDF export
  backup/             # Admin JSON/CSV export & logical backup archive
  storage/            # Attachment storage adapter (local disk, optional S3)
  taskrunner/         # Overdue ticket checker, session/token cleanup, IMAP trigger
  web/templates/      # Go templ views & HTMX partials
locales/
  en.json             # English MVP translation catalog (embedded via embed.FS)
```

---

## 4. Non-Negotiable Architecture & Security Rules

1. **Hard Isolation of Internal Notes:** `ticket_comments` (public) and `ticket_notes` (internal staff only) **must** be separate PostgreSQL tables. Customer-facing queries, HTMX partials, REST APIs, search, SSE events, and SMTP notifications must **never** read or leak `ticket_notes`.
2. **Strict Customer Isolation (RBAC):** Customers can only view, search, reply to, and download attachments from their own tickets.
3. **Immutable Audit History:** Every ticket creation, assignment, status, priority, type, or metadata change must append a row to `ticket_history`. History rows cannot be edited or deleted.
4. **No Hardcoded IdP or Secrets:** All credentials, SMTP settings, and optional OIDC/LDAP configs come from environment variables (`.env.example`) or encrypted/admin-protected `settings`.
5. **Security Baseline:** Hash passwords with `bcrypt` (cost >= 10) or `argon2id`; use `HttpOnly`, `SameSite=Lax`, and `Secure` (prod) session cookies; enforce CSRF protection and rate limiting on login/reset endpoints.
6. **1-Click SaaS Friendly:** Do **not** build a legacy web `/install` wizard. Bootstrap the app cleanly via `.env` + idempotent `migrate up` and `seed`.

---

## 5. Backlog & Execution Order

Work sequentially through the 4 Epics and 23 sub-issues on GitHub (`doenikoe/trudesk`):

- **Epic Phase 1 (`#4`):** Foundation, Auth, RBAC, Admin Master Data & i18n (`#5`–`#10`, `#25`)
- **Epic Phase 2 (`#1`):** Core Ticketing, Hard-Isolated Notes, Attachments, Templates & Direct Messages (`#11`–`#15`, `#26`)
- **Epic Phase 3 (`#2`):** PostgreSQL FTS, SSE Notification Center, SMTP, IMAP Email-to-Ticket, REST API v1 & Background Task Runner (`#16`–`#18`, `#22`–`#24`)
- **Epic Phase 4 (`#3`):** Dashboard & PDF Export, Internal Notices, Data Export/Backup & Open-Source Release (`#19`–`#21`, `#27`)

---

## 6. Agent Workflow Checklist

Before marking any issue PR as complete:
- [ ] Every Acceptance Criterion on the linked GitHub Issue is satisfied.
- [ ] No out-of-scope dependencies (Node.js runtime, MongoDB, Elasticsearch, Socket.IO, headless Chrome) were introduced.
- [ ] Unit/integration tests pass for new logic (especially RBAC, customer isolation, and `ticket_notes` privacy).
- [ ] Changes stay focused on the target issue without refactoring unrelated code.
