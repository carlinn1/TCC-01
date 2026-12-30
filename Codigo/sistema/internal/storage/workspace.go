package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/audit"
	"github.com/carlinn1/tcc-sistema/internal/domain"
)

// AnchorRecord represents a persisted Ed25519 external anchor row.
type AnchorRecord struct {
	AnchorID    string    `json:"anchor_id"`
	ProjectID   string    `json:"project_id"`
	Seq         int64     `json:"seq"`
	HeadHash    string    `json:"head_hash"`
	AnchoredAt  time.Time `json:"anchored_at"`
	AuthScheme  string    `json:"auth_scheme"`
	Signature   string    `json:"signature"`
	ExternalURI string    `json:"external_uri"`
}

// ProjectEventRecord represents a sanitized GitHub/CI event in project_events.
type ProjectEventRecord struct {
	ID          string    `json:"id"`
	ProjectID   string    `json:"project_id"`
	DeliveryID  string    `json:"delivery_id"`
	EventType   string    `json:"event_type"`
	PayloadMeta string    `json:"payload_meta"`
	ObservedAt  time.Time `json:"observed_at"`
}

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

	sqlUpsertTask = `
INSERT INTO tasks (id, project_id, external_key, title_sanitized, t_o, t_m, t_p, progress_c, status, needs_estimate)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (id) DO UPDATE SET
  title_sanitized = EXCLUDED.title_sanitized,
  t_o = EXCLUDED.t_o,
  t_m = EXCLUDED.t_m,
  t_p = EXCLUDED.t_p,
  progress_c = EXCLUDED.progress_c,
  status = EXCLUDED.status,
  needs_estimate = EXCLUDED.needs_estimate`

	sqlListTasksByProject = `
SELECT id, project_id, external_key, title_sanitized, t_o, t_m, t_p, progress_c, status, COALESCE(needs_estimate, FALSE)
  FROM tasks
 WHERE project_id = $1
 ORDER BY external_key ASC`

	sqlInsertDependency = `
INSERT INTO dependencies (project_id, pred_id, succ_id)
VALUES ($1, $2, $3)
ON CONFLICT (pred_id, succ_id) DO NOTHING`

	sqlUpsertGitHubIntegration = `
INSERT INTO project_github_integrations (project_id, repo_owner, repo_name, access_token_enc, webhook_secret_enc, sync_status, last_sync_at)
VALUES ($1, $2, $3, $4, $5, 'SYNCED', now())
ON CONFLICT (project_id) DO UPDATE SET repo_owner = EXCLUDED.repo_owner, repo_name = EXCLUDED.repo_name, access_token_enc = EXCLUDED.access_token_enc, webhook_secret_enc = EXCLUDED.webhook_secret_enc, sync_status = 'SYNCED', last_sync_at = now()`

	sqlInsertWorkspaceAuditLog = `
INSERT INTO audit_logs (project_id, actor_id, action_type, payload_canonical)
VALUES ($1, $2, $3, $4)`

	sqlInsertProjectEvent = `
INSERT INTO project_events (id, project_id, delivery_id, event_type, payload_meta, observed_at)
VALUES ($1, $2, $3, $4, $5::jsonb, $6)
ON CONFLICT (delivery_id) DO NOTHING`

	sqlListProjectEvents = `
SELECT id, project_id, delivery_id, event_type, payload_meta::text, observed_at
  FROM project_events
 WHERE project_id = $1
 ORDER BY observed_at DESC
 LIMIT 50`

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

	sqlListAuditLogs = `
SELECT project_id, seq, created_at, actor_id, action_type, payload_canonical, prev_hash, hash
  FROM audit_logs
 WHERE project_id = $1
 ORDER BY seq DESC
 LIMIT $2 OFFSET $3`

	sqlListAuditAnchors = `
SELECT anchor_id, project_id, seq, head_hash, anchored_at, auth_scheme, signature, external_uri
  FROM audit_anchors
 WHERE project_id = $1
 ORDER BY seq DESC
 LIMIT 20`
)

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

// ListAuditLogs returns paginated immutable SHA-256 audit records for a project.
func (r *PostgresRepository) ListAuditLogs(ctx context.Context, projectID string, limit, offset int) ([]audit.LogEntry, error) {
	rows, err := r.db.QueryContext(ctx, sqlListAuditLogs, projectID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]audit.LogEntry, 0)
	for rows.Next() {
		var e audit.LogEntry
		if err := rows.Scan(&e.ProjectID, &e.Seq, &e.Timestamp, &e.ActorID, &e.ActionType, &e.PayloadCanonical, &e.PrevHash, &e.Hash); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, ignoreNoRows(rows.Err())
}

// ListAuditAnchors returns recent Ed25519 external anchors for a project.
func (r *PostgresRepository) ListAuditAnchors(ctx context.Context, projectID string) ([]AnchorRecord, error) {
	rows, err := r.db.QueryContext(ctx, sqlListAuditAnchors, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AnchorRecord, 0)
	for rows.Next() {
		var a AnchorRecord
		if err := rows.Scan(&a.AnchorID, &a.ProjectID, &a.Seq, &a.HeadHash, &a.AnchoredAt, &a.AuthScheme, &a.Signature, &a.ExternalURI); err != nil {
			return nil, err
		}
		out = append(out, a)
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

// UpsertTask persists a task row in PostgreSQL 16.
func (r *PostgresRepository) UpsertTask(ctx context.Context, t domain.Task) error {
	_, err := r.db.ExecContext(ctx, sqlUpsertTask, t.ID, t.ProjectID, t.ExternalKey, t.TitleSanitized, t.TO, t.TM, t.TP, t.ProgressC, string(t.Status), t.NeedsEstimate)
	return err
}

// ListTasks returns all tasks for a project from PostgreSQL 16.
func (r *PostgresRepository) ListTasks(ctx context.Context, projectID string) ([]domain.Task, error) {
	rows, err := r.db.QueryContext(ctx, sqlListTasksByProject, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.Task, 0)
	for rows.Next() {
		var t domain.Task
		var statusStr string
		if err := rows.Scan(&t.ID, &t.ProjectID, &t.ExternalKey, &t.TitleSanitized, &t.TO, &t.TM, &t.TP, &t.ProgressC, &statusStr, &t.NeedsEstimate); err != nil {
			return nil, err
		}
		t.Status = domain.TaskStatus(statusStr)
		out = append(out, t)
	}
	return out, ignoreNoRows(rows.Err())
}

// AddDependency persists an FS dependency edge in PostgreSQL 16.
func (r *PostgresRepository) AddDependency(ctx context.Context, d domain.Dependency) error {
	_, err := r.db.ExecContext(ctx, sqlInsertDependency, d.ProjectID, d.PredID, d.SuccID)
	return err
}

// UpsertGitHubIntegration persists an encrypted GitHub repository link in PostgreSQL 16.
func (r *PostgresRepository) UpsertGitHubIntegration(ctx context.Context, rec GitHubIntegrationRecord) error {
	_, err := r.db.ExecContext(ctx, sqlUpsertGitHubIntegration, rec.ProjectID, rec.RepoOwner, rec.RepoName, rec.AccessTokenEnc, rec.WebhookSecretEnc)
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

// InsertAuditLog inserts an immutable audit row; PostgreSQL 16 BEFORE INSERT trigger chains prev_hash and SHA-256 hash.
func (r *PostgresRepository) InsertAuditLog(ctx context.Context, projectID, actorID, actionType, payloadCanonical string) error {
	_, err := r.db.ExecContext(ctx, sqlInsertWorkspaceAuditLog, projectID, actorID, actionType, payloadCanonical)
	return err
}

// InsertProjectEvent persists a sanitized idempotent event in project_events.
func (r *PostgresRepository) InsertProjectEvent(ctx context.Context, ev ProjectEventRecord) error {
	_, err := r.db.ExecContext(ctx, sqlInsertProjectEvent, ev.ID, ev.ProjectID, ev.DeliveryID, ev.EventType, ev.PayloadMeta, ev.ObservedAt)
	return err
}

// ListProjectEvents returns recent sanitized GitHub/CI events for a project.
func (r *PostgresRepository) ListProjectEvents(ctx context.Context, projectID string) ([]ProjectEventRecord, error) {
	rows, err := r.db.QueryContext(ctx, sqlListProjectEvents, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ProjectEventRecord, 0)
	for rows.Next() {
		var ev ProjectEventRecord
		if err := rows.Scan(&ev.ID, &ev.ProjectID, &ev.DeliveryID, &ev.EventType, &ev.PayloadMeta, &ev.ObservedAt); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, ignoreNoRows(rows.Err())
}

func ignoreNoRows(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}
