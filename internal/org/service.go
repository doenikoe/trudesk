package org

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/db"
)

// ErrNotFound is returned when an organization entity does not exist.
var ErrNotFound = errors.New("not found")

// Entity represents a simple named organizational entity (Group, Team).
type Entity struct {
	ID          string
	Name        string
	Description string
}

// Department represents a support department linked to teams and groups.
type Department struct {
	ID           string
	Name         string
	Description  string
	AllGroups    bool
	PublicGroups bool
}

// UserRecord represents a user record managed by Admin.
type UserRecord struct {
	ID             string
	Email          string
	Username       string
	FullName       string
	RoleID         string
	RoleNormalized string
	IsActive       bool
}

// CreateUserInput holds parameters for creating a user.
type CreateUserInput struct {
	Email          string
	Username       string
	FullName       string
	Password       string
	RoleNormalized string
}

// Service manages RBAC entities: Users, Roles, Groups, Teams, and Departments.
type Service struct {
	pool *pgxpool.Pool
}

// NewService creates an organization management Service backed by pool.
func NewService(pool *pgxpool.Pool) *Service {
	return &Service{pool: pool}
}

// --- Users ---

// CreateUser creates a new user with an argon2id hashed password assigned to the given normalized role.
func (s *Service) CreateUser(ctx context.Context, in CreateUserInput) (UserRecord, error) {
	email := strings.ToLower(strings.TrimSpace(in.Email))
	username := strings.TrimSpace(in.Username)
	roleNorm := strings.ToLower(strings.TrimSpace(in.RoleNormalized))
	if email == "" || username == "" || len(in.Password) < 8 || roleNorm == "" {
		return UserRecord{}, errors.New("email, username, role, and password (>=8 chars) are required")
	}

	pwHash, err := db.HashPassword(in.Password)
	if err != nil {
		return UserRecord{}, err
	}

	var u UserRecord
	err = s.pool.QueryRow(ctx, `
		INSERT INTO users (email, username, full_name, password_hash, role_id, is_active)
		SELECT $1, $2, $3, $4, r.id, TRUE
		FROM roles r
		WHERE r.normalized = $5
		RETURNING id, email, username, full_name, role_id, is_active
	`, email, username, strings.TrimSpace(in.FullName), pwHash, roleNorm).Scan(
		&u.ID, &u.Email, &u.Username, &u.FullName, &u.RoleID, &u.IsActive,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return UserRecord{}, fmt.Errorf("role %q: %w", roleNorm, ErrNotFound)
		}
		return UserRecord{}, err
	}
	u.RoleNormalized = roleNorm
	return u, nil
}

// UpdateUserRole updates a user's assigned role.
func (s *Service) UpdateUserRole(ctx context.Context, userID, roleNormalized string) error {
	ct, err := s.pool.Exec(ctx, `
		UPDATE users u
		SET role_id = r.id, updated_at = NOW()
		FROM roles r
		WHERE u.id = $1 AND r.normalized = $2
	`, userID, strings.ToLower(strings.TrimSpace(roleNormalized)))
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeactivateUser marks a user inactive and immediately revokes all active sessions in PostgreSQL.
func (s *Service) DeactivateUser(ctx context.Context, userID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	ct, err := tx.Exec(ctx, `UPDATE users SET is_active = FALSE, updated_at = NOW() WHERE id = $1`, userID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// --- Groups ---

// CreateGroup creates a customer/organization group.
func (s *Service) CreateGroup(ctx context.Context, name, description string) (Entity, error) {
	var e Entity
	err := s.pool.QueryRow(ctx, `
		INSERT INTO groups (name, description) VALUES ($1, $2)
		RETURNING id, name, description
	`, strings.TrimSpace(name), strings.TrimSpace(description)).Scan(&e.ID, &e.Name, &e.Description)
	return e, err
}

// UpdateGroup updates a group's name and description.
func (s *Service) UpdateGroup(ctx context.Context, id, name, description string) error {
	ct, err := s.pool.Exec(ctx, `
		UPDATE groups SET name = $2, description = $3, updated_at = NOW() WHERE id = $1
	`, id, strings.TrimSpace(name), strings.TrimSpace(description))
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteGroup removes a group by ID.
func (s *Service) DeleteGroup(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `DELETE FROM groups WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// AddGroupMember assigns a user to a group (idempotent).
func (s *Service) AddGroupMember(ctx context.Context, groupID, userID string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO group_members (group_id, user_id) VALUES ($1, $2)
		ON CONFLICT DO NOTHING
	`, groupID, userID)
	return err
}

// --- Teams ---

// CreateTeam creates a staff team.
func (s *Service) CreateTeam(ctx context.Context, name, description string) (Entity, error) {
	var e Entity
	err := s.pool.QueryRow(ctx, `
		INSERT INTO teams (name, description) VALUES ($1, $2)
		RETURNING id, name, description
	`, strings.TrimSpace(name), strings.TrimSpace(description)).Scan(&e.ID, &e.Name, &e.Description)
	return e, err
}

// DeleteTeam removes a team by ID.
func (s *Service) DeleteTeam(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `DELETE FROM teams WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// AddTeamMember assigns a user to a team (idempotent).
func (s *Service) AddTeamMember(ctx context.Context, teamID, userID string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO team_members (team_id, user_id) VALUES ($1, $2)
		ON CONFLICT DO NOTHING
	`, teamID, userID)
	return err
}

// --- Departments ---

// CreateDepartment creates a department.
func (s *Service) CreateDepartment(ctx context.Context, name, description string, allGroups, publicGroups bool) (Department, error) {
	var d Department
	err := s.pool.QueryRow(ctx, `
		INSERT INTO departments (name, description, all_groups, public_groups)
		VALUES ($1, $2, $3, $4)
		RETURNING id, name, description, all_groups, public_groups
	`, strings.TrimSpace(name), strings.TrimSpace(description), allGroups, publicGroups).Scan(
		&d.ID, &d.Name, &d.Description, &d.AllGroups, &d.PublicGroups,
	)
	return d, err
}

// DeleteDepartment removes a department by ID.
func (s *Service) DeleteDepartment(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `DELETE FROM departments WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// AssignTeamToDepartment links a team to a department (idempotent).
func (s *Service) AssignTeamToDepartment(ctx context.Context, departmentID, teamID string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO department_teams (department_id, team_id) VALUES ($1, $2)
		ON CONFLICT DO NOTHING
	`, departmentID, teamID)
	return err
}
