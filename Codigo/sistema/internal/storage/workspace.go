package storage

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/carlinn1/tcc-sistema/internal/domain"
)

// GitHubIntegrationRecord represents a persisted encrypted GitHub repo link.
type GitHubIntegrationRecord struct {
	ProjectID        string
	RepoOwner        string
	RepoName         string
	AccessTokenEnc   string
	WebhookSecretEnc string
	SyncStatus       string
}

const (
	sqlUpsertProject = `
INSERT INTO projects (id, name, target_days, state_version, baseline_version, c_rev, lambda)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name, target_days = EXCLUDED.target_days, state_version = EXCLUDED.state_version`

	sqlGetProjectByID = `
SELECT id, name, target_days, state_version, baseline_version, c_rev, lambda, COALESCE(icon_data_url, '')
  FROM projects
 WHERE id = $1
   AND archived_at IS NULL`

	sqlUpsertTask = `
INSERT INTO tasks (
    id, project_id, external_key, title_sanitized, t_o, t_m, t_p, progress_c, status, needs_estimate,
    labels, milestone, opened_by_login, closed_by_login, assignees, github_url, opened_at, closed_at, updated_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb, $12, $13, $14, $15::jsonb, $16, $17, $18, now())
ON CONFLICT (id) DO UPDATE SET
  title_sanitized = EXCLUDED.title_sanitized,
  t_o = EXCLUDED.t_o,
  t_m = EXCLUDED.t_m,
  t_p = EXCLUDED.t_p,
  progress_c = EXCLUDED.progress_c,
  status = EXCLUDED.status,
  needs_estimate = EXCLUDED.needs_estimate,
  labels = EXCLUDED.labels,
  milestone = EXCLUDED.milestone,
  opened_by_login = EXCLUDED.opened_by_login,
  closed_by_login = EXCLUDED.closed_by_login,
  assignees = EXCLUDED.assignees,
  github_url = EXCLUDED.github_url,
  opened_at = EXCLUDED.opened_at,
  closed_at = EXCLUDED.closed_at,
  updated_at = now()`

	sqlListTasksByProject = `
SELECT id, project_id, external_key, title_sanitized, t_o, t_m, t_p, progress_c, status, COALESCE(needs_estimate, FALSE),
       labels, milestone, opened_by_login, closed_by_login, assignees, github_url, opened_at, closed_at
  FROM tasks
 WHERE project_id = $1
 ORDER BY external_key ASC`

	sqlGetTaskByID = `
SELECT id, project_id, external_key, title_sanitized, t_o, t_m, t_p, progress_c, status, COALESCE(needs_estimate, FALSE),
       labels, milestone, opened_by_login, closed_by_login, assignees, github_url, opened_at, closed_at
  FROM tasks
 WHERE project_id = $1
   AND id = $2`

	sqlInsertDependency = `
INSERT INTO dependencies (project_id, pred_id, succ_id)
VALUES ($1, $2, $3)
ON CONFLICT (pred_id, succ_id) DO NOTHING`

	sqlUpsertGitHubIntegration = `
INSERT INTO project_github_integrations (project_id, repo_owner, repo_name, access_token_enc, webhook_secret_enc, sync_status, last_sync_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, CASE WHEN $6 = 'SYNCED' THEN now() ELSE NULL END, now())
ON CONFLICT (project_id) DO UPDATE SET
  repo_owner = EXCLUDED.repo_owner,
  repo_name = EXCLUDED.repo_name,
  access_token_enc = EXCLUDED.access_token_enc,
  webhook_secret_enc = EXCLUDED.webhook_secret_enc,
  sync_status = EXCLUDED.sync_status,
  last_sync_at = CASE WHEN EXCLUDED.sync_status = 'SYNCED' THEN now() ELSE project_github_integrations.last_sync_at END,
  updated_at = now()`

	sqlSelectActiveProjectByRepo = `
SELECT p.id, p.name, p.target_days, p.state_version, p.baseline_version, p.c_rev, p.lambda
  FROM projects p
  JOIN project_github_integrations gi ON gi.project_id = p.id
 WHERE lower(gi.repo_owner) = lower($1)
   AND lower(gi.repo_name) = lower($2)
   AND p.archived_at IS NULL
 LIMIT 1`

	sqlSelectGitHubIntegration = `
SELECT project_id, repo_owner, repo_name, access_token_enc, webhook_secret_enc, sync_status
  FROM project_github_integrations
 WHERE project_id = $1`

	sqlListProjectsByUser = `
SELECT p.id, p.name, p.target_days, p.state_version, p.baseline_version, p.c_rev, p.lambda, COALESCE(p.icon_data_url, '')
  FROM projects p
  JOIN project_members pm ON pm.project_id = p.id
 WHERE pm.user_id = $1
   AND p.archived_at IS NULL
 ORDER BY p.created_at DESC`

	sqlArchiveProject = `
UPDATE projects
   SET archived_at = now()
 WHERE id = $1
   AND archived_at IS NULL`

	sqlListDependencies = `
SELECT project_id, pred_id, succ_id
  FROM dependencies
 WHERE project_id = $1`
)

func marshalStringSliceJSON(in []string) string {
	if len(in) == 0 {
		return "[]"
	}
	b, err := json.Marshal(in)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func scanTaskRow(row RowScanner) (domain.Task, error) {
	var t domain.Task
	var statusStr string
	var labelsRaw, assigneesRaw []byte
	var openedAt, closedAt sql.NullTime
	err := row.Scan(
		&t.ID, &t.ProjectID, &t.ExternalKey, &t.TitleSanitized,
		&t.TO, &t.TM, &t.TP, &t.ProgressC, &statusStr, &t.NeedsEstimate,
		&labelsRaw, &t.Milestone, &t.OpenedByLogin, &t.ClosedByLogin,
		&assigneesRaw, &t.GitHubURL, &openedAt, &closedAt,
	)
	if err != nil {
		return domain.Task{}, err
	}
	t.Status = domain.TaskStatus(statusStr)
	if len(labelsRaw) > 0 {
		_ = json.Unmarshal(labelsRaw, &t.Labels)
	}
	if len(assigneesRaw) > 0 {
		_ = json.Unmarshal(assigneesRaw, &t.Assignees)
	}
	if openedAt.Valid {
		ts := openedAt.Time
		t.OpenedAt = &ts
	}
	if closedAt.Valid {
		ts := closedAt.Time
		t.ClosedAt = &ts
	}
	return t, nil
}

// GetProject returns a single active (non-archived) project by ID.
func (r *PostgresRepository) GetProject(ctx context.Context, projectID string) (domain.Project, error) {
	var p domain.Project
	err := r.db.QueryRowContext(ctx, sqlGetProjectByID, projectID).Scan(
		&p.ID, &p.Name, &p.TargetDays, &p.StateVersion, &p.BaselineVersion, &p.CRev, &p.Lambda, &p.IconDataURL,
	)
	return p, err
}

// ListProjectsByUser returns only projects where userID is a member (anti-IDOR).
func (r *PostgresRepository) ListProjectsByUser(ctx context.Context, userID string) ([]domain.Project, error) {
	rows, err := r.db.QueryContext(ctx, sqlListProjectsByUser, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.Project, 0)
	for rows.Next() {
		var p domain.Project
		if err := rows.Scan(&p.ID, &p.Name, &p.TargetDays, &p.StateVersion, &p.BaselineVersion, &p.CRev, &p.Lambda, &p.IconDataURL); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, ignoreNoRows(rows.Err())
}

// ArchiveProject soft-deletes a project so immutable audit_logs (ON DELETE RESTRICT) remain intact.
func (r *PostgresRepository) ArchiveProject(ctx context.Context, projectID string) error {
	_, err := r.db.ExecContext(ctx, sqlArchiveProject, projectID)
	return err
}

// UpdateProjectIcon updates only icon_data_url without overwriting other project fields (GF-08).
func (r *PostgresRepository) UpdateProjectIcon(ctx context.Context, projectID, iconDataURL string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE projects SET icon_data_url = $2 WHERE id = $1`, projectID, iconDataURL)
	return err
}

// ListDependencies returns all FS edges for a single project.
func (r *PostgresRepository) ListDependencies(ctx context.Context, projectID string) ([]domain.Dependency, error) {
	rows, err := r.db.QueryContext(ctx, sqlListDependencies, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.Dependency, 0)
	for rows.Next() {
		var d domain.Dependency
		if err := rows.Scan(&d.ProjectID, &d.PredID, &d.SuccID); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, ignoreNoRows(rows.Err())
}

// InsertProject inserts a new project row without overwriting existing IDs (prevents project takeover).
func (r *PostgresRepository) InsertProject(ctx context.Context, p domain.Project) error {
	_, err := r.db.ExecContext(ctx, sqlInsertProject, p.ID, p.Name, p.TargetDays, p.StateVersion, p.BaselineVersion, p.CRev, p.Lambda)
	return err
}

// UpsertProject persists a project row in PostgreSQL 16.
func (r *PostgresRepository) UpsertProject(ctx context.Context, p domain.Project) error {
	_, err := r.db.ExecContext(ctx, sqlUpsertProject, p.ID, p.Name, p.TargetDays, p.StateVersion, p.BaselineVersion, p.CRev, p.Lambda)
	return err
}

// UpsertTask persists a task row including all 8 GitHub metadata columns from 007_github_entities.sql.
func (r *PostgresRepository) UpsertTask(ctx context.Context, t domain.Task) error {
	_, err := r.db.ExecContext(
		ctx, sqlUpsertTask,
		t.ID, t.ProjectID, t.ExternalKey, t.TitleSanitized, t.TO, t.TM, t.TP, t.ProgressC, string(t.Status), t.NeedsEstimate,
		marshalStringSliceJSON(t.Labels), t.Milestone, t.OpenedByLogin, t.ClosedByLogin,
		marshalStringSliceJSON(t.Assignees), t.GitHubURL, t.OpenedAt, t.ClosedAt,
	)
	return err
}

// GetTaskByID loads a single task scoped to projectID (anti-IDOR) including 007 metadata.
func (r *PostgresRepository) GetTaskByID(ctx context.Context, projectID, taskID string) (domain.Task, error) {
	return scanTaskRow(r.db.QueryRowContext(ctx, sqlGetTaskByID, projectID, taskID))
}

// ListTasks returns all tasks for a project from PostgreSQL 16 including 007 metadata.
func (r *PostgresRepository) ListTasks(ctx context.Context, projectID string) ([]domain.Task, error) {
	rows, err := r.db.QueryContext(ctx, sqlListTasksByProject, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.Task, 0)
	for rows.Next() {
		t, err := scanTaskRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, ignoreNoRows(rows.Err())
}

// AddDependency persists an FS dependency edge in PostgreSQL 16.
func (r *PostgresRepository) AddDependency(ctx context.Context, d domain.Dependency) error {
	_, err := r.db.ExecContext(ctx, sqlInsertDependency, d.ProjectID, d.PredID, d.SuccID)
	return err
}

// UpsertGitHubIntegration persists an encrypted GitHub repository link honoring rec.SyncStatus.
func (r *PostgresRepository) UpsertGitHubIntegration(ctx context.Context, rec GitHubIntegrationRecord) error {
	status := rec.SyncStatus
	if status == "" {
		status = "PENDING"
	}
	_, err := r.db.ExecContext(ctx, sqlUpsertGitHubIntegration, rec.ProjectID, rec.RepoOwner, rec.RepoName, rec.AccessTokenEnc, rec.WebhookSecretEnc, status)
	return err
}

// FindActiveProjectByRepo finds any active (non-archived) project linked to owner/repo across all users.
func (r *PostgresRepository) FindActiveProjectByRepo(ctx context.Context, owner, name string) (domain.Project, error) {
	var p domain.Project
	err := r.db.QueryRowContext(ctx, sqlSelectActiveProjectByRepo, owner, name).Scan(
		&p.ID, &p.Name, &p.TargetDays, &p.StateVersion, &p.BaselineVersion, &p.CRev, &p.Lambda,
	)
	return p, err
}

// GetGitHubIntegration loads the encrypted GitHub repository link for a project.
func (r *PostgresRepository) GetGitHubIntegration(ctx context.Context, projectID string) (GitHubIntegrationRecord, error) {
	var rec GitHubIntegrationRecord
	err := r.db.QueryRowContext(ctx, sqlSelectGitHubIntegration, projectID).Scan(
		&rec.ProjectID, &rec.RepoOwner, &rec.RepoName, &rec.AccessTokenEnc, &rec.WebhookSecretEnc, &rec.SyncStatus,
	)
	return rec, err
}
