# REST API v1

All endpoints under `/api/v1` require a personal API access token passed via either:

- `Authorization: Bearer <token>`
- `accesstoken: <token>`

Tokens are stored strictly as SHA-256 hashes in PostgreSQL (`api_tokens`). Revoked, expired, or deactivated-user tokens return `401 Unauthorized`.

## Pagination
List endpoints accept simple query parameters:

- `page` (default `1`)
- `limit` (default `20`, max `100`)

## Endpoints

| Method | Path | Access | Description |
| --- | --- | --- | --- |
| `GET` | `/api/v1/tokens` | Authenticated | List personal API token metadata |
| `POST` | `/api/v1/tokens` | Authenticated | Create a new API token (plaintext shown once) |
| `DELETE` | `/api/v1/tokens/{id}` | Authenticated | Revoke a personal API token |
| `GET` | `/api/v1/tickets` | RBAC-scoped | List/filter tickets (`q`, `status_id`, `priority_id`, `type_id`, `assignee_id`, `department_id`, `tag_id`) |
| `POST` | `/api/v1/tickets` | Authenticated | Create a ticket |
| `GET` | `/api/v1/tickets/{id}` | RBAC-scoped | Get ticket detail |
| `PATCH`/`PUT` | `/api/v1/tickets/{id}` | RBAC-scoped | Update ticket metadata/tags |
| `GET`/`POST` | `/api/v1/tickets/messages/{id}/comments` | RBAC-scoped | List/post public replies (`ticket_comments`) |
| `GET`/`POST` | `/api/v1/tickets/messages/{id}/notes` | Staff only (`403` for Customer) | List/post internal notes (`ticket_notes`) |
| `GET` | `/api/v1/users` | Staff only (`403` for Customer) | List users |
| `GET` | `/api/v1/groups` | Authenticated | List groups |
| `GET` | `/api/v1/teams` | Authenticated | List teams |
| `GET` | `/api/v1/departments` | Authenticated | List departments |
| `GET` | `/api/v1/tags` | Authenticated | List tags |
| `GET` | `/api/v1/priorities` | Authenticated | List ticket priorities |
| `GET` | `/api/v1/statuses` | Authenticated | List ticket statuses |
| `GET` | `/api/v1/types` | Authenticated | List ticket types |
