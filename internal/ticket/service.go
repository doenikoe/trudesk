package ticket

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/auth"
)

var (
	// ErrNotFound is returned when a ticket does not exist.
	ErrNotFound = errors.New("ticket not found")

	// ErrForbidden is returned when the actor is not allowed to access or modify the ticket.
	ErrForbidden = errors.New("forbidden")

	// ErrInvalidInput is returned when required ticket fields are missing or invalid.
	ErrInvalidInput = errors.New("invalid ticket input")
)

// Ticket represents a core helpdesk ticket with metadata and attached tag IDs.
type Ticket struct {
	ID           string     `json:"id"`
	UID          int64      `json:"uid"`
	Subject      string     `json:"subject"`
	Issue        string     `json:"issue"`
	OwnerID      string     `json:"owner_id"`
	AssigneeID   string     `json:"assignee_id,omitempty"`
	GroupID      string     `json:"group_id,omitempty"`
	DepartmentID string     `json:"department_id,omitempty"`
	StatusID     string     `json:"status_id"`
	PriorityID   string     `json:"priority_id"`
	TypeID       string     `json:"type_id"`
	DueDate      *time.Time `json:"due_date,omitempty"`
	ClosedAt     *time.Time `json:"closed_at,omitempty"`
	TagIDs       []string   `json:"tag_ids"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// CreateInput holds parameters for creating a new ticket.
type CreateInput struct {
	Subject      string     `json:"subject"`
	Issue        string     `json:"issue"`
	GroupID      string     `json:"group_id,omitempty"`
	DepartmentID string     `json:"department_id,omitempty"`
	StatusID     string     `json:"status_id,omitempty"`
	PriorityID   string     `json:"priority_id,omitempty"`
	TypeID       string     `json:"type_id,omitempty"`
	DueDate      *time.Time `json:"due_date,omitempty"`
	TagIDs       []string   `json:"tag_ids,omitempty"`
}

// UpdateInput holds editable metadata fields for an existing ticket.
type UpdateInput struct {
	Subject      *string    `json:"subject,omitempty"`
	Issue        *string    `json:"issue,omitempty"`
	GroupID      *string    `json:"group_id,omitempty"`
	DepartmentID *string    `json:"department_id,omitempty"`
	StatusID     *string    `json:"status_id,omitempty"`
	PriorityID   *string    `json:"priority_id,omitempty"`
	TypeID       *string    `json:"type_id,omitempty"`
	DueDate      *time.Time `json:"due_date,omitempty"`
	TagIDs       []string   `json:"tag_ids,omitempty"`
	ReplaceTags  bool       `json:"replace_tags,omitempty"`
}

// ListFilter filters ticket queries with pagination.
type ListFilter struct {
	StatusID     string
	PriorityID   string
	TypeID       string
	DepartmentID string
	Limit        int
	Offset       int
}

// FormatTicketNumber returns the plain numeric ticket number (no prefix, e.g., "1001").
func FormatTicketNumber(uid int64) string {
	return strconv.FormatInt(uid, 10)
}

// FormatSubjectTag returns the email/UI bracketed ticket tag (e.g., "[#1001]").
func FormatSubjectTag(uid int64) string {
	return "[#" + strconv.FormatInt(uid, 10) + "]"
}

// Service manages ticket CRUD and metadata persistence in PostgreSQL.
type Service struct {
	pool *pgxpool.Pool
}

// NewService creates a ticket Service backed by pool.
func NewService(pool *pgxpool.Pool) *Service {
	return &Service{pool: pool}
}

func nullableUUID(v string) any {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" {
		return nil
	}
	return trimmed
}

func (s *Service) isUserInDepartmentTeam(ctx context.Context, userID, departmentID string) (bool, error) {
	if strings.TrimSpace(departmentID) == "" {
		return false, nil
	}
	var exists bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM department_teams dt
			JOIN team_members tm ON tm.team_id = dt.team_id
			WHERE dt.department_id = $1 AND tm.user_id = $2
		)
	`, departmentID, userID).Scan(&exists)
	return exists, err
}

func (s *Service) loadTagIDs(ctx context.Context, ticketID string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT tag_id::text FROM ticket_tags WHERE ticket_id = $1 ORDER BY tag_id ASC
	`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	tags := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		tags = append(tags, id)
	}
	return tags, rows.Err()
}

// Create validates required fields, assigns default status/priority/type if omitted,
// generates a sequential plain numeric uid via ticket_uid_seq, and stores optional tags.
func (s *Service) Create(ctx context.Context, actor auth.AuthenticatedUser, in CreateInput) (Ticket, error) {
	subject := strings.TrimSpace(in.Subject)
	issue := strings.TrimSpace(in.Issue)
	if subject == "" {
		return Ticket{}, fmt.Errorf("%w: subject is required", ErrInvalidInput)
	}
	if issue == "" {
		return Ticket{}, fmt.Errorf("%w: description is required", ErrInvalidInput)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Ticket{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	statusID := strings.TrimSpace(in.StatusID)
	if statusID == "" {
		if err := tx.QueryRow(ctx, `SELECT id::text FROM ticket_statuses WHERE is_default = TRUE ORDER BY sort_order ASC LIMIT 1`).Scan(&statusID); err != nil {
			return Ticket{}, fmt.Errorf("resolve default status: %w", err)
		}
	}
	priorityID := strings.TrimSpace(in.PriorityID)
	if priorityID == "" {
		if err := tx.QueryRow(ctx, `SELECT id::text FROM ticket_priorities WHERE is_default = TRUE ORDER BY sort_order ASC LIMIT 1`).Scan(&priorityID); err != nil {
			return Ticket{}, fmt.Errorf("resolve default priority: %w", err)
		}
	}
	typeID := strings.TrimSpace(in.TypeID)
	if typeID == "" {
		if err := tx.QueryRow(ctx, `SELECT id::text FROM ticket_types WHERE is_default = TRUE ORDER BY name ASC LIMIT 1`).Scan(&typeID); err != nil {
			return Ticket{}, fmt.Errorf("resolve default type: %w", err)
		}
	}

	var t Ticket
	var assigneeID, groupID, deptID *string
	err = tx.QueryRow(ctx, `
		INSERT INTO tickets (subject, issue, owner_id, group_id, department_id, status_id, priority_id, type_id, due_date)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING id::text, uid, subject, issue, owner_id::text, assignee_id::text,
		          group_id::text, department_id::text, status_id::text, priority_id::text,
		          type_id::text, due_date, closed_at, created_at, updated_at
	`, subject, issue, actor.ID, nullableUUID(in.GroupID), nullableUUID(in.DepartmentID),
		statusID, priorityID, typeID, in.DueDate,
	).Scan(
		&t.ID, &t.UID, &t.Subject, &t.Issue, &t.OwnerID, &assigneeID,
		&groupID, &deptID, &t.StatusID, &t.PriorityID,
		&t.TypeID, &t.DueDate, &t.ClosedAt, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return Ticket{}, err
	}
	if assigneeID != nil {
		t.AssigneeID = *assigneeID
	}
	if groupID != nil {
		t.GroupID = *groupID
	}
	if deptID != nil {
		t.DepartmentID = *deptID
	}

	t.TagIDs = make([]string, 0, len(in.TagIDs))
	for _, tagID := range in.TagIDs {
		tid := strings.TrimSpace(tagID)
		if tid == "" {
			continue
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO ticket_tags (ticket_id, tag_id) VALUES ($1, $2) ON CONFLICT DO NOTHING
		`, t.ID, tid); err != nil {
			return Ticket{}, err
		}
		t.TagIDs = append(t.TagIDs, tid)
	}

	if err := tx.Commit(ctx); err != nil {
		return Ticket{}, err
	}
	return t, nil
}

// GetByID fetches a ticket by UUID and enforces RBAC / strict Customer Isolation (UAT-04).
func (s *Service) GetByID(ctx context.Context, actor auth.AuthenticatedUser, ticketID string) (Ticket, error) {
	var t Ticket
	var assigneeID, groupID, deptID *string
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, uid, subject, issue, owner_id::text, assignee_id::text,
		       group_id::text, department_id::text, status_id::text, priority_id::text,
		       type_id::text, due_date, closed_at, created_at, updated_at
		FROM tickets
		WHERE id = $1
	`, ticketID).Scan(
		&t.ID, &t.UID, &t.Subject, &t.Issue, &t.OwnerID, &assigneeID,
		&groupID, &deptID, &t.StatusID, &t.PriorityID,
		&t.TypeID, &t.DueDate, &t.ClosedAt, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Ticket{}, ErrNotFound
		}
		return Ticket{}, err
	}
	if assigneeID != nil {
		t.AssigneeID = *assigneeID
	}
	if groupID != nil {
		t.GroupID = *groupID
	}
	if deptID != nil {
		t.DepartmentID = *deptID
	}

	inDeptTeam := false
	if actor.IsAgent && !actor.IsAdmin && !strings.EqualFold(actor.RoleNormalized, "supervisor") {
		inDeptTeam, err = s.isUserInDepartmentTeam(ctx, actor.ID, t.DepartmentID)
		if err != nil {
			return Ticket{}, err
		}
	}
	if !auth.CanAccessTicket(actor, t.OwnerID, t.AssigneeID, inDeptTeam) {
		return Ticket{}, ErrForbidden
	}

	tags, err := s.loadTagIDs(ctx, t.ID)
	if err != nil {
		return Ticket{}, err
	}
	t.TagIDs = tags
	return t, nil
}

// List returns tickets visible to actor matching filter.
// Customers strictly see only their own tickets (UAT-04).
func (s *Service) List(ctx context.Context, actor auth.AuthenticatedUser, filter ListFilter) ([]Ticket, error) {
	limit := filter.Limit
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	clauses := make([]string, 0, 5)
	args := make([]any, 0, 7)
	addArg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}

	switch {
	case actor.IsAdmin || strings.EqualFold(actor.RoleNormalized, "supervisor"):
		// Full queue visibility
	case actor.IsAgent:
		pUser := addArg(actor.ID)
		clauses = append(clauses, fmt.Sprintf(`(
			t.owner_id = %s OR t.assignee_id = %s OR EXISTS (
				SELECT 1 FROM department_teams dt
				JOIN team_members tm ON tm.team_id = dt.team_id
				WHERE dt.department_id = t.department_id AND tm.user_id = %s
			)
		)`, pUser, pUser, pUser))
	default:
		// Customer role: strict isolation
		clauses = append(clauses, fmt.Sprintf("t.owner_id = %s", addArg(actor.ID)))
	}

	if v := strings.TrimSpace(filter.StatusID); v != "" {
		clauses = append(clauses, fmt.Sprintf("t.status_id = %s", addArg(v)))
	}
	if v := strings.TrimSpace(filter.PriorityID); v != "" {
		clauses = append(clauses, fmt.Sprintf("t.priority_id = %s", addArg(v)))
	}
	if v := strings.TrimSpace(filter.TypeID); v != "" {
		clauses = append(clauses, fmt.Sprintf("t.type_id = %s", addArg(v)))
	}
	if v := strings.TrimSpace(filter.DepartmentID); v != "" {
		clauses = append(clauses, fmt.Sprintf("t.department_id = %s", addArg(v)))
	}

	where := ""
	if len(clauses) > 0 {
		where = "WHERE " + strings.Join(clauses, " AND ")
	}
	pLimit := addArg(limit)
	pOffset := addArg(offset)

	query := fmt.Sprintf(`
		SELECT t.id::text, t.uid, t.subject, t.issue, t.owner_id::text, t.assignee_id::text,
		       t.group_id::text, t.department_id::text, t.status_id::text, t.priority_id::text,
		       t.type_id::text, t.due_date, t.closed_at, t.created_at, t.updated_at
		FROM tickets t
		%s
		ORDER BY t.created_at DESC, t.uid DESC
		LIMIT %s OFFSET %s
	`, where, pLimit, pOffset)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]Ticket, 0)
	for rows.Next() {
		var t Ticket
		var assigneeID, groupID, deptID *string
		if err := rows.Scan(
			&t.ID, &t.UID, &t.Subject, &t.Issue, &t.OwnerID, &assigneeID,
			&groupID, &deptID, &t.StatusID, &t.PriorityID,
			&t.TypeID, &t.DueDate, &t.ClosedAt, &t.CreatedAt, &t.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if assigneeID != nil {
			t.AssigneeID = *assigneeID
		}
		if groupID != nil {
			t.GroupID = *groupID
		}
		if deptID != nil {
			t.DepartmentID = *deptID
		}
		t.TagIDs = make([]string, 0)
		items = append(items, t)
	}
	return items, rows.Err()
}

// Update modifies an existing ticket's metadata and tags after verifying authorization.
func (s *Service) Update(ctx context.Context, actor auth.AuthenticatedUser, ticketID string, in UpdateInput) (Ticket, error) {
	current, err := s.GetByID(ctx, actor, ticketID)
	if err != nil {
		return Ticket{}, err
	}

	if in.Subject != nil {
		val := strings.TrimSpace(*in.Subject)
		if val == "" {
			return Ticket{}, fmt.Errorf("%w: subject cannot be empty", ErrInvalidInput)
		}
		current.Subject = val
	}
	if in.Issue != nil {
		val := strings.TrimSpace(*in.Issue)
		if val == "" {
			return Ticket{}, fmt.Errorf("%w: description cannot be empty", ErrInvalidInput)
		}
		current.Issue = val
	}
	if in.GroupID != nil {
		current.GroupID = strings.TrimSpace(*in.GroupID)
	}
	if in.DepartmentID != nil {
		current.DepartmentID = strings.TrimSpace(*in.DepartmentID)
	}
	if in.StatusID != nil && strings.TrimSpace(*in.StatusID) != "" {
		current.StatusID = strings.TrimSpace(*in.StatusID)
	}
	if in.PriorityID != nil && strings.TrimSpace(*in.PriorityID) != "" {
		current.PriorityID = strings.TrimSpace(*in.PriorityID)
	}
	if in.TypeID != nil && strings.TrimSpace(*in.TypeID) != "" {
		current.TypeID = strings.TrimSpace(*in.TypeID)
	}
	if in.DueDate != nil {
		current.DueDate = in.DueDate
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Ticket{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		UPDATE tickets
		SET subject = $2, issue = $3, group_id = $4, department_id = $5,
		    status_id = $6, priority_id = $7, type_id = $8, due_date = $9,
		    updated_at = NOW()
		WHERE id = $1
	`, current.ID, current.Subject, current.Issue, nullableUUID(current.GroupID),
		nullableUUID(current.DepartmentID), current.StatusID, current.PriorityID,
		current.TypeID, current.DueDate,
	); err != nil {
		return Ticket{}, err
	}

	if in.ReplaceTags {
		if _, err := tx.Exec(ctx, `DELETE FROM ticket_tags WHERE ticket_id = $1`, current.ID); err != nil {
			return Ticket{}, err
		}
		current.TagIDs = make([]string, 0, len(in.TagIDs))
		for _, tagID := range in.TagIDs {
			tid := strings.TrimSpace(tagID)
			if tid == "" {
				continue
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO ticket_tags (ticket_id, tag_id) VALUES ($1, $2) ON CONFLICT DO NOTHING
			`, current.ID, tid); err != nil {
				return Ticket{}, err
			}
			current.TagIDs = append(current.TagIDs, tid)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return Ticket{}, err
	}
	return current, nil
}
