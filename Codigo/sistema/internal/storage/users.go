package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
)

// UserRecord represents a persisted user row; PasswordHash is never serialized to JSON (GF-04).
type UserRecord struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Email          string    `json:"email"`
	PasswordHash   string    `json:"-"`
	Role           auth.Role `json:"role"`
	AvatarDataURL  string    `json:"avatar_data_url,omitempty"`
	GitHubUsername string    `json:"github_username,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

// ProjectMember represents a project-scoped RBAC membership (GF-01).
type ProjectMember struct {
	ProjectID      string    `json:"project_id"`
	UserID         string    `json:"user_id"`
	Name           string    `json:"name"`
	Email          string    `json:"email"`
	Role           auth.Role `json:"role"`
	AvatarDataURL  string    `json:"avatar_data_url,omitempty"`
	GitHubUsername string    `json:"github_username,omitempty"`
}

// ProfileUpdate carries fields allowed in PATCH /api/v1/users/me (GF-06).
type ProfileUpdate struct {
	UserID         string
	Name           string
	AvatarDataURL  *string
	GitHubUsername string
}

const (
	sqlInsertUser = `
INSERT INTO users (name, email, password_hash, role)
VALUES ($1, $2, $3, $4)
RETURNING id, name, email, password_hash, role, COALESCE(avatar_data_url, ''), github_username, created_at`

	sqlSelectUserByEmail = `
SELECT id, name, email, password_hash, role, COALESCE(avatar_data_url, ''), github_username, created_at
  FROM users
 WHERE lower(email) = $1`

	sqlSelectUserByID = `
SELECT id, name, email, password_hash, role, COALESCE(avatar_data_url, ''), github_username, created_at
  FROM users
 WHERE id = $1`

	sqlUpdateUserProfile = `
UPDATE users
   SET name = $2,
       avatar_data_url = COALESCE($3, avatar_data_url),
       github_username = $4,
       updated_at = now()
 WHERE id = $1
RETURNING id, name, email, password_hash, role, COALESCE(avatar_data_url, ''), github_username, created_at`

	sqlUpdateUserPassword = `UPDATE users SET password_hash = $2, updated_at = now() WHERE id = $1`

	sqlUpsertProjectMember = `
INSERT INTO project_members (project_id, user_id, role, invited_by)
VALUES ($1, $2, $3, $4)
ON CONFLICT (project_id, user_id) DO UPDATE SET role = EXCLUDED.role`

	sqlSelectMemberRole = `SELECT role FROM project_members WHERE project_id = $1 AND user_id = $2`

	sqlListProjectMembers = `
SELECT pm.project_id, u.id, u.name, u.email, pm.role, COALESCE(u.avatar_data_url, ''), u.github_username
  FROM project_members pm
  JOIN users u ON u.id = pm.user_id
 WHERE pm.project_id = $1
 ORDER BY pm.created_at ASC`
)

func scanUser(row RowScanner) (UserRecord, error) {
	var u UserRecord
	var roleStr string
	err := row.Scan(&u.ID, &u.Name, &u.Email, &u.PasswordHash, &roleStr, &u.AvatarDataURL, &u.GitHubUsername, &u.CreatedAt)
	u.Role = auth.Role(roleStr)
	return u, err
}

// CreateUser inserts a new user with normalized lowercase email (GF-03).
func (r *PostgresRepository) CreateUser(ctx context.Context, u UserRecord) (UserRecord, error) {
	return scanUser(r.db.QueryRowContext(ctx, sqlInsertUser, u.Name, u.Email, u.PasswordHash, string(u.Role)))
}

// GetUserByEmail looks up a user by normalized lowercase email.
func (r *PostgresRepository) GetUserByEmail(ctx context.Context, email string) (UserRecord, error) {
	return scanUser(r.db.QueryRowContext(ctx, sqlSelectUserByEmail, email))
}

// GetUserByID looks up a user by UUID.
func (r *PostgresRepository) GetUserByID(ctx context.Context, userID string) (UserRecord, error) {
	return scanUser(r.db.QueryRowContext(ctx, sqlSelectUserByID, userID))
}

// UpdateUserProfile updates name, optional avatar_data_url, and github_username.
func (r *PostgresRepository) UpdateUserProfile(ctx context.Context, up ProfileUpdate) (UserRecord, error) {
	return scanUser(r.db.QueryRowContext(ctx, sqlUpdateUserProfile, up.UserID, up.Name, up.AvatarDataURL, up.GitHubUsername))
}

// UpdateUserPassword persists a new bcrypt password hash.
func (r *PostgresRepository) UpdateUserPassword(ctx context.Context, userID, newHash string) error {
	_, err := r.db.ExecContext(ctx, sqlUpdateUserPassword, userID, newHash)
	return err
}

// UpsertProjectMember grants or updates a project-scoped role (GF-01).
func (r *PostgresRepository) UpsertProjectMember(ctx context.Context, m ProjectMember, invitedBy string) error {
	var inviter any = invitedBy
	if invitedBy == "" {
		inviter = nil
	}
	_, err := r.db.ExecContext(ctx, sqlUpsertProjectMember, m.ProjectID, m.UserID, string(m.Role), inviter)
	return err
}

// GetMemberRole returns the user's role within a specific project, or sql.ErrNoRows if not a member.
func (r *PostgresRepository) GetMemberRole(ctx context.Context, projectID, userID string) (auth.Role, error) {
	var roleStr string
	err := r.db.QueryRowContext(ctx, sqlSelectMemberRole, projectID, userID).Scan(&roleStr)
	if err != nil {
		return "", err
	}
	return auth.Role(roleStr), nil
}

// ListProjectMembers returns all members of a project (GF-01).
func (r *PostgresRepository) ListProjectMembers(ctx context.Context, projectID string) ([]ProjectMember, error) {
	rows, err := r.db.QueryContext(ctx, sqlListProjectMembers, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ProjectMember, 0)
	for rows.Next() {
		var m ProjectMember
		var roleStr string
		if err := rows.Scan(&m.ProjectID, &m.UserID, &m.Name, &m.Email, &roleStr, &m.AvatarDataURL, &m.GitHubUsername); err != nil {
			return nil, err
		}
		m.Role = auth.Role(roleStr)
		out = append(out, m)
	}
	if err := rows.Err(); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	return out, nil
}
