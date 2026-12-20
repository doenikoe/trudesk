# Release Gate Checklist (`v1`)

## Automated CI Checks

- [ ] `go vet ./...` passes cleanly on `development`.
- [ ] `go test -p 1 -v -race -count=1 ./...` passes cleanly against PostgreSQL 16 (unit + integration tests across `auth`, `org`, `settings`, `i18n`, `ticket`, `storage`, `chat`, `realtime`, `notify`, `inbound`, `api`, `taskrunner`, `report`, `notice`, `backup`).
- [ ] `go build ./cmd/server` succeeds.
- [ ] Playwright + Mailpit E2E release gate (`Epic #28`: issues `#29`–`#36`) passes in CI for `UAT-01` through `UAT-08`.

## Manual Smoke Check (1x per release)

- [ ] Fresh `docker compose up -d` starts PostgreSQL and Trudesk Go following `README.md`.
- [ ] `migrate up` and `seed` initialize a blank database idempotently.
- [ ] Downloaded PDF report (`UAT-09`) renders cleanly without clipping.
- [ ] External OIDC/LDAP and production SMTP notes reviewed (`UAT-12`).
- [ ] Confirm zero secrets or internal-only references exist in committed docs or `.env.example`.
