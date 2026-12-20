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

## Locator Guidelines

Always prefer resilient Playwright locators:
- `page.getByRole(...)`
- `page.getByLabel(...)`
- `page.getByTestId(...)`

Avoid fragile CSS or XPath selectors.
