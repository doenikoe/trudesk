# User Manual Quickstart

## Roles

- **Admin:** Full access to master data (`/admin/settings`), notices (`/admin/notices`), backups (`/admin/backups`), users, organization structure, tickets, and reports.
- **Supervisor:** Access to all ticket queues, assignments, templates, dashboard summary, and PDF report exports.
- **Support Agent:** Access to assigned tickets, tickets owned by them, and tickets in their department teams, plus private **Internal Notes** (`ticket_notes`).
- **Customer:** Access strictly to their own tickets and **Public Replies** (`ticket_comments`). Customers can close their own tickets but cannot view internal notes or other customers' tickets.

## Common Workflows

### 1. Creating & Tracking Tickets

1. Submit a ticket with a clear subject and description (optional attachments: PNG, JPEG, GIF, WebP, PDF, plain text/logs, CSV, JSON).
2. Each ticket receives a plain numeric identifier (`#1001`) used in both the UI and email subject lines (`[#1001]`).
3. Use the search bar to search by keyword (full-text across subject & description), `#1001`, or combine filters for status, priority, type, assignee, department, tag, and date range.

### 2. Public Replies vs. Internal Notes

- Use **Public Reply** (`ticket_comments`) for responses visible to the customer (triggers email and SSE notifications).
- Use **Internal Note** (`ticket_notes`) for staff-only collaboration. Internal notes are isolated in a separate table and never appear in customer views, search results, history descriptions, SSE events, or customer emails.

### 3. Ticket Lifecycle

Tickets move through `Open` -> `Pending` -> `Resolved` -> `Closed`. Every status change and assignment change is recorded in the immutable audit timeline (`ticket_history`).

### 4. Reports & Notices

- Supervisors and Admins can view live counts on the summary dashboard and download a lightweight PDF report (`GET /export.pdf`).
- Admins can create, schedule (`starts_at` / `ends_at`), activate, and deactivate system-wide notices immediately without restarting the server.

### 5. Personal API Tokens

Generate a personal token under `/api/v1/tokens` (plaintext is shown once) and pass it via `Authorization: Bearer <token>` or `accesstoken: <token>`. See [REST API v1](api-v1.md) for endpoints and pagination.
