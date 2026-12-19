-- name: GetRoleByNormalized :one
SELECT id, name, normalized, description, is_admin, is_agent, created_at, updated_at
FROM roles
WHERE normalized = $1
LIMIT 1;

-- name: ListRoles :many
SELECT id, name, normalized, description, is_admin, is_agent, created_at, updated_at
FROM roles
ORDER BY name ASC;

-- name: GetUserByEmail :one
SELECT id, email, username, full_name, password_hash, role_id, is_active, created_at, updated_at
FROM users
WHERE email = $1
LIMIT 1;

-- name: ListTicketStatuses :many
SELECT id, name, html_color, sort_order, is_closed, is_default, created_at
FROM ticket_statuses
ORDER BY sort_order ASC, name ASC;

-- name: ListTicketPriorities :many
SELECT id, name, html_color, overdue_in_minutes, sort_order, is_default, created_at
FROM ticket_priorities
ORDER BY sort_order ASC, name ASC;

-- name: ListTicketTypes :many
SELECT id, name, is_default, created_at
FROM ticket_types
ORDER BY name ASC;

-- name: CustomerListTickets :many
SELECT t.id, t.uid, t.subject, t.issue, t.owner_id, t.assignee_id,
       t.status_id, t.priority_id, t.type_id, t.due_date, t.closed_at,
       t.created_at, t.updated_at
FROM tickets t
WHERE t.owner_id = $1
ORDER BY t.created_at DESC
LIMIT $2 OFFSET $3;

-- name: StaffListTickets :many
SELECT t.id, t.uid, t.subject, t.issue, t.owner_id, t.assignee_id,
       t.department_id, t.group_id, t.status_id, t.priority_id, t.type_id,
       t.due_date, t.closed_at, t.created_at, t.updated_at
FROM tickets t
ORDER BY t.created_at DESC
LIMIT $1 OFFSET $2;

-- name: GetSetting :one
SELECT key, value, updated_at
FROM settings
WHERE key = $1
LIMIT 1;
