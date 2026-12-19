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

## 2. Target Tech Stack (Final & Mandatory)

| Layer | Technology | Constraint |
| :--- | :--- | :--- |
| **Backend & HTTP** | Go + **`chi`** (`go-chi/chi/v5`) | Single binary, 100% `net/http` compatible, structured logging via `log/slog`. |
| **Frontend UI** | Go **`templ`** + HTMX + Alpine.js + **Tailwind CSS (Standalone CLI)** | Build minified CSS with Tailwind Standalone CLI (no `package.json`/`npm`/`node_modules`); commit `internal/web/assets/app.css` and embed all static assets via `embed.FS`. **No Node.js runtime or SPA build in production.** |
| **Database** | PostgreSQL (`pgx` + `sqlc`) | Use **`goose`** (embedded SQL migrations) for `up`/`down`. **No MongoDB.** |
| **Full-Text Search** | PostgreSQL FTS (`tsvector` + `pg_trgm` GIN) | **No Elasticsearch.** Maintain full-text + multi-criteria search parity. |
| **Real-Time** | **SSE (Server-Sent Events)** | Server → client updates via SSE (`EventSource` / `hx-ext="sse"`); client → server actions via standard HTMX `POST`. **No Socket.IO or WebSocket.** |
| **Authentication** | Hybrid: Local Auth (default) + optional Generic OIDC (`coreos/go-oidc/v3`) & LDAP (`go-ldap/ldap/v3`) | Zero vendor lock-in; toggleable via `.env`. RBAC strictly in PostgreSQL. |
| **Password Hashing** | **`argon2id`** | Conservative VPS-friendly parameters (e.g., 32–64 MiB memory). |
| **PDF Export** | **`maroto` v2** | Grid-based PDF reports for dashboard exports. **No headless Chromium / Puppeteer.** |
| **Background Tasks** | In-process Go ticker/scheduler wired to `context.Context` | **No Redis / Celery / external cron container.** |
| **i18n** | Embedded JSON/TOML catalog (`locales/en.json`) | English (`en`) enabled for MVP; architecture ready for future locales. |
| **Deployment** | Multi-stage `Dockerfile` + `docker-compose.yml` | Builder stage uses Tailwind Standalone CLI + `templ generate` + `go build`; runtime runs app binary + `postgres:16-alpine` only. |

---

## 3. Recommended Project Layout

```text
cmd/server/           # Entry point (serve, migrate up/down, seed)
internal/
  auth/               # AuthProvider interface (local, oidc, ldap), sessions, CSRF, rate limit
  ticket/             # Core ticketing, comments, notes, history, templates, attachments
  chat/               # Direct Messages / Live Chat (conversations, messages)
  db/                 # goose migrations, sqlc queries & generated code, seeders
  i18n/               # Locale resolution middleware & translation helpers
  notify/             # Outbound SMTP dispatcher & inbound IMAP poller
  realtime/           # SSE hub scoped by user & RBAC
  report/             # Dashboard aggregations & maroto v2 PDF export
  backup/             # Admin JSON/CSV export & logical backup archive
  storage/            # Attachment storage adapter (local disk, optional S3)
  taskrunner/         # Overdue ticket checker, session/token cleanup, IMAP trigger
  web/
    assets/           # input.css, compiled app.css, htmx.min.js, alpine.min.js (embed.FS)
    templates/        # Go templ views & HTMX partials
locales/
  en.json             # English MVP translation catalog (embedded via embed.FS)
e2e/                  # Playwright E2E test suite (isolated from Go production binary)
```

---

## 4. Non-Negotiable Architecture & Security Rules

1. **Hard Isolation of Internal Notes:** `ticket_comments` (public) and `ticket_notes` (internal staff only) **must** be separate PostgreSQL tables. Customer-facing queries, HTMX partials, REST APIs, search, SSE events, and SMTP notifications must **never** read or leak `ticket_notes`.
2. **Strict Customer Isolation (RBAC):** Customers can only view, search, reply to, and download attachments from their own tickets.
3. **Immutable Audit History:** Every ticket creation, assignment, status, priority, type, or metadata change must append a row to `ticket_history`. History rows cannot be edited or deleted.
4. **No Hardcoded IdP or Secrets:** All credentials, SMTP settings, and optional OIDC/LDAP configs come from environment variables (`.env.example`) or encrypted/admin-protected `settings`.
5. **Security Baseline:** Hash passwords with `argon2id` (VPS-friendly memory parameters); use `HttpOnly`, `SameSite=Lax`, and `Secure` (prod) session cookies; enforce CSRF protection and rate limiting on login/reset endpoints.
6. **1-Click SaaS Friendly:** Do **not** build a legacy web `/install` wizard. Bootstrap the app cleanly via `.env` + idempotent `migrate up` and `seed`.
7. **Locked Conventions:**
   - **Incremental Migrations:** Keep `[P1-02]` (`#6`) focused on core tables. Add feature-specific tables/columns in separate `goose` migrations within their own issues (`password_reset_tokens` in `#7`, `users.preferred_locale` in `#25`, `conversations`/`conversation_participants`/`messages` in `#26`, `api_tokens` in `#23`).
   - **Ticket Number Format:** Plain numeric sequence from `ticket_uid_seq` without prefix (e.g., `1001` / `[#1001]` in email subjects for IMAP matching).
   - **REST API v1 Pagination:** Simple `page` and `limit` query parameters (e.g., `?page=1&limit=20`).

### Architecture Guardrails (Security, Reliability & Operations)

- **Encrypt DB Secrets:** Credentials stored in PostgreSQL (e.g., SMTP password in `settings`) **must** be encrypted at rest using **AES-256-GCM** with `APP_ENCRYPTION_KEY`.
- **Attachment & XSS Hardening:** Validate uploads via magic bytes (`http.DetectContentType`), store files under random UUID filenames (never raw user filenames), and serve downloads with `Content-Disposition: attachment` and `X-Content-Type-Options: nosniff`. Sanitize inbound email HTML (`#22`) and rich text inputs with a strict HTML sanitizer (e.g., `bluemonday`).
- **Structural `ticket_notes` Isolation:** Separate `sqlc` queries and repository methods explicitly (`Customer*` vs `Staff*`). Maintain a negative test suite verifying `ticket_notes` content never leaks via UI, FTS, SSE, SMTP, or REST API v1.
- **Locked RBAC Rules:**
  - `Support Agent` can view other agents' tickets within the same department (**read-only**).
  - `Customer` can only reopen `Resolved` tickets; **`Closed` is final**.
  - **Live Chat (`#26`)** is **internal staff only** for MVP (`Admin`, `Supervisor`, `Support Agent`).
- **Fail-Fast Admin Bootstrap:** `ADMIN_PASSWORD` **must not** be empty when seeding a fresh database (return a fatal startup error instead of generating a default password).
- **Atomic Audit Transactions:** Every ticket mutation and its corresponding `ticket_history` insert **must** run inside a single `pgx.Tx`.
- **IMAP Deduplication:** Store `email_message_id` (`UNIQUE`, nullable) to prevent duplicate ticket/comment creation across crashes or retries.
- **Bounded Email Worker Pool:** Dispatch outbound SMTP via a bounded worker pool tied to `context.Context` graceful shutdown (no unbounded fire-and-forget goroutines).
- **SSE Server Timeouts & Buffering:** Configure `ReadHeaderTimeout` and `IdleTimeout` on `http.Server` (avoid killing SSE with a global `WriteTimeout`), use `http.ResponseController`, and set `X-Accel-Buffering: no`.
- **HTMX CSRF & Validation Errors:** Accept CSRF tokens from the `X-CSRF-Token` header (`hx-headers`), and return `422 Unprocessable Entity` with HTML error fragments for validation failures (with `htmx:beforeSwap` handling).
- **Version Pinning:** Pin exact versions for `go`, `templ`, `sqlc`, `goose`, and the Tailwind Standalone CLI in `Makefile` / `Dockerfile` for reproducible local and CI builds.

### Security Audit Baseline

- **Session & Reset Tokens (`#7`):** Store password reset tokens as **SHA-256 hashes** (never plaintext); rotate session ID on login and revoke all active sessions for the user on password reset/change. Return generic errors and uniform responses to prevent user enumeration.
- **OIDC & LDAP Hardening (`#9`):** Require `state`, `nonce`, and **PKCE (`S256`)** for OIDC; verify `email_verified == true` before matching email (prefer `sub`). Escape LDAP filters with `ldap.EscapeFilter` and enforce encrypted connections (**LDAPS/StartTLS**).
- **Trusted Proxy Rate Limiting (`#7`, `#23`):** Support `TRUSTED_PROXIES` config; only trust forwarded IP headers (`X-Forwarded-For` / `X-Real-IP`) from explicitly trusted proxies to prevent rate-limit bypass.
- **IMAP Loop Prevention (`#22`):** Ignore emails with `Auto-Submitted` (other than `no`), `Precedence: bulk/junk/list`, or sender matching the configured support address.
- **Safe Backup & CSV Export (`#27`):** Neutralize spreadsheet formulas (prefix `'`) for cells starting with `=`, `+`, `-`, `@`, `\t`, or `\r`; stream CSV/JSON/ZIP responses to avoid memory DoS.
- **Crypto & TLS Hygiene (`#10`, `#22`):** Generate a fresh random 96-bit nonce per AES-256-GCM encryption with a version prefix (`v1:<base64>`); fail-fast at startup if `APP_ENCRYPTION_KEY` is not 32 bytes. Never use `InsecureSkipVerify: true` for SMTP, IMAP, OIDC, or LDAP.
- **Email & Storage Safety (`#15`, `#18`):** Strip `\r`/`\n` from user-controlled email headers (subject, sender name). Wrap uploads with `http.MaxBytesReader`, verify resolved storage paths remain inside `STORAGE_LOCAL_PATH` (reject symlinks/path traversal), and keep uploads outside public static directories.
- **API Tokens (`#23`):** Use a clear prefix (e.g., `td_`), store SHA-256 hashes only, display plaintext once on creation, compare hashes with `crypto/subtle.ConstantTimeCompare`, and apply rate limiting on `/api/v1/`.
- **HTTP Headers, Container & Logs (`#5`, `#21`):** Set `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: strict-origin-when-cross-origin`, `Content-Security-Policy` (`self`, compatible with Alpine.js), and `Strict-Transport-Security` in HTTPS production. Run the Go container as a **non-root user** with pinned base image versions. Never log passwords, session cookies, reset/API tokens, `Authorization` headers, `APP_ENCRYPTION_KEY`, or full database DSNs in `log/slog`.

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
- [ ] No out-of-scope dependencies (Node.js runtime, MongoDB, Elasticsearch, Socket.IO, headless Chrome) were introduced into the Go binary or production Docker image.
- [ ] Unit, integration, and applicable E2E tests pass (especially RBAC, customer isolation, and `ticket_notes` privacy).
- [ ] Changes stay focused on the target issue without refactoring unrelated code.

---

## 7. Testing Strategy (Hybrid Test-First, Integration & Automated E2E)

Because this is an open-source project, manual UAT (`UAT-01` through `UAT-12`) is kept as **traceability IDs** mapped to automated test suites in CI rather than a manual QA sign-off process.

### 7.1 Test Pyramid & Responsibilities

| Layer | Approach | Scope & Tooling |
| :--- | :--- | :--- |
| **Unit Tests** | **Test-First (Mandatory)** | Domain logic, state transitions, validation, `argon2id` hashing, config loading (`testing`, table-driven `t.Run`). |
| **Integration Tests** | **Test-First (Mandatory)** | PostgreSQL 16 (`pgx`/`sqlc`), `goose` `up`/`down`/idempotent seed, RBAC & hard isolation of `ticket_notes`, FTS (`tsvector` + `pg_trgm`), HTTP/REST API v1 contracts (`net/http/httptest`), SSE lifecycle & concurrency (`-race`), task runner shutdown, **Mailpit** for outbound SMTP, unreachable-port failure handling, in-memory stub/mock for inbound IMAP & OIDC (`httptest.Server`). |
| **E2E Browser Tests** | **Test-After (Core Flows)** | **Playwright** in isolated `e2e/` directory (kept out of the Go production image). Use **Page Object Model** and **resilient locators** (`getByRole`, `getByLabel`, `data-testid`) covering key user journeys (`UAT-01`–`UAT-11` happy paths, HTMX swaps, Mailpit verification for password reset & email alerts). |
| **Manual Release Smoke Check** | Minimal (1x per release) | Visual inspection of `maroto` v2 PDF layout (`UAT-09`), fresh `docker compose up -d` quickstart verification against `README.md`, and optional real IdP/SMTP interoperability checks (`UAT-12`). |

### 7.2 Mandatory Agent Rules for Tests

- **Red → Green:** Write failing unit/integration tests derived from the GitHub Issue Acceptance Criteria **before** implementing the feature.
- **No Test Weakening:** Do **not** delete, skip, or weaken existing test assertions just to make `go test` pass.
- **Isolation & Cleanup:** Integration tests requiring PostgreSQL must read `DATABASE_URL` from the environment and clean up their own test data (transaction rollback or isolated test records).
- **Email & Auth Determinism:** Use **Mailpit** (REST API check) for SMTP tests and local mock HTTP servers (`httptest.Server`) for OIDC/SSO tests—never rely on external internet services or third-party mailboxes in CI.
- **Pre-PR Verification:** Always run `go vet ./...` and `go test -race -count=1 ./...` before opening or updating any PR.
- **Production Purity:** Keep Playwright dependencies isolated inside `e2e/` (or a separate CI job) so the root repo and production Docker image remain free of Node.js runtime dependencies.
