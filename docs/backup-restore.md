# Backup & Restore Guide

## In-App Exports (`/admin/backups`)

All endpoints under `/admin/backups` are restricted strictly to the **Admin** role (`403 Forbidden` for all other roles) and log audit entries via `slog`:

- `GET /admin/backups/tickets.json` — Export tickets as JSON.
- `GET /admin/backups/tickets.csv` — Export tickets as CSV (with spreadsheet formula neutralization).
- `GET /admin/backups/archive.zip` — Download a logical backup archive containing JSON snapshots for core entities (`tickets`, `ticket_comments`, `ticket_notes`, `users`, `groups`, `teams`, `departments`, `tags`, `ticket_attachments`, `settings`) and `manifest.json`. Sensitive fields (`users.password_hash` and `settings.smtp.password`) are excluded.

## PostgreSQL `pg_dump` / `pg_restore`

For full binary backups including sequences, indexes, and credentials:

```bash
# Backup
pg_dump "$DATABASE_URL" --format=custom --file="trudesk-$(date +%Y%m%d).dump"

# Restore into an empty database
pg_restore --clean --if-exists --dbname="$DATABASE_URL" "trudesk-YYYYMMDD.dump"
```
