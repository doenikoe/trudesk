# Trudesk Go — Playwright E2E Suite

This directory is completely isolated from the root Go module and production `Dockerfile`.

## Prerequisites

- Node.js 20+
- Running PostgreSQL 16, Mailpit (`1025` SMTP / `8025` HTTP API), and the Trudesk Go server (`8080`).

## Local Quickstart

```bash
# 1. Start test dependencies (PostgreSQL 16 + Mailpit)
docker compose -f ../docker-compose.test.yml up -d

# 2. Install Playwright dependencies and Chromium
npm install
npx playwright install chromium

# 3. Run the E2E suite
npm test
```

## Optional OIDC / LDAP Verification (`UAT-12`)

The `tests/sso-optional.spec.ts` spec runs safely in non-SSO environments (asserting that only local login is shown when `AUTH_OIDC_ENABLED=false` and `AUTH_LDAP_ENABLED=false`).

To verify against a real external Identity Provider such as **Casdoor** or **Keycloak**:

```bash
AUTH_OIDC_ENABLED=true \
OIDC_PROVIDER_NAME="Casdoor" \
OIDC_ISSUER_URL="https://sso.example.com" \
OIDC_CLIENT_ID="<client-id>" \
OIDC_CLIENT_SECRET="<client-secret>" \
OIDC_REDIRECT_URL="http://127.0.0.1:8080/auth/oidc/callback" \
npx playwright test tests/sso-optional.spec.ts
```

Note: RBAC roles and `is_active` enforcement remain strictly managed in PostgreSQL. A deactivated local user (`is_active = false`) is rejected even after valid OIDC authentication.

## Locator Guidelines

Always prefer resilient Playwright locators:
- `page.getByRole(...)`
- `page.getByLabel(...)`
- `page.getByTestId(...)`

Avoid fragile CSS or XPath selectors.
