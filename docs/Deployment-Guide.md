# Deployment Guide

## Prerequisites

- Docker & Docker Compose (recommended for production/quickstart), or:
- Go 1.23+ and PostgreSQL 16+ (with `pgcrypto` and `pg_trgm` extensions available).

## Environment Variables

Configure runtime settings via `.env` (never commit real secrets):

| Variable | Description | Default |
| --- | --- | --- |
| `APP_ENV` | `development`, `test`, or `production` (enables HSTS & `Secure` cookies) | `development` |
| `PORT` | HTTP listen port | `8080` |
| `DATABASE_URL` | PostgreSQL connection string | *(required)* |
| `ADMIN_EMAIL` | Initial bootstrap Admin email for `seed` | `admin@example.com` |
| `ADMIN_PASSWORD` | Initial bootstrap Admin password (must be non-empty when seeding) | *(required for seed)* |
| `STORAGE_LOCAL_PATH` | Directory for ticket attachments | `./data/uploads` |
| `MAX_UPLOAD_MB` | Maximum attachment upload size in MB | `10` |
| `TRUSTED_PROXIES` | Comma-separated IPs/CIDRs trusted for `X-Forwarded-For` / `X-Real-IP` | *(empty)* |
| `AUTH_LOCAL_ENABLED` | Enable email/password local login | `true` |
| `AUTH_OIDC_ENABLED` | Enable generic OIDC/SSO login | `false` |
| `OIDC_PROVIDER_NAME` | Button label shown on login page | `SSO` |
| `OIDC_ISSUER_URL` | OIDC discovery issuer URL | *(empty)* |
| `OIDC_CLIENT_ID` | OIDC client ID | *(empty)* |
| `OIDC_CLIENT_SECRET` | OIDC client secret | *(empty)* |
| `OIDC_REDIRECT_URL` | OIDC callback URL | *(empty)* |
| `AUTH_LDAP_ENABLED` | Enable optional LDAP/AD bind authentication | `false` |
| `LDAP_URL` | LDAP server URL (e.g. `ldaps://ldap.example.com:636`) | *(empty)* |
| `LDAP_BASE_DN` | Base DN for user searches | *(empty)* |
| `IMAP_ENABLED` | Enable inbound email-to-ticket polling | `false` |
| `IMAP_HOST` / `IMAP_PORT` | IMAP server host and port | *(empty)* |
| `IMAP_USER` / `IMAP_PASSWORD` | IMAP credentials | *(empty)* |
| `IMAP_MAILBOX` | Mailbox folder to poll | `INBOX` |
| `IMAP_POLL_INTERVAL` | Polling interval (e.g. `1m`) | `1m` |

## Database Migration & Seeding

Migrations are embedded in the binary via `goose` and guarded by a PostgreSQL advisory lock so concurrent replicas do not collide:

```bash
./trudesk migrate status
./trudesk migrate up
./trudesk seed
```

To roll back the most recent migration:

```bash
./trudesk migrate down
```

## Reverse Proxy Notes

- Forward SSE routes (`/stream`) with proxy buffering disabled (`proxy_buffering off;` on Nginx).
- Add your reverse proxy IP/CIDR to `TRUSTED_PROXIES` so per-IP rate limiting uses the real client address.
- Never expose `STORAGE_LOCAL_PATH` directly as a static directory; all downloads must go through the authenticated `/tickets/{id}/attachments/{attachmentID}/download` route.

## Health Check

- `GET /healthz` returns HTTP `200` when the server and PostgreSQL pool are healthy, or `503` if PostgreSQL is unreachable.
