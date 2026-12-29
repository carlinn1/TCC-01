package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

// GitHubPRRecord mirrors github_pull_requests (007_github_entities.sql).
type GitHubPRRecord struct {
	ID                string
	ProjectID         string
	Number            int
	Title             string
	State             string
	AuthorLogin       string
	Reviewers         []string
	MergedByLogin     string
	LinkedIssueNumber *int
	TaskID            string
	HTMLURL           string
	CreatedAt         time.Time
	UpdatedAt         time.Time
	MergedAt          *time.Time
}

// GitHubCommitRecord mirrors github_commits (007_github_entities.sql).
type GitHubCommitRecord struct {
	ProjectID        string
	SHA              string
	AuthorLogin      string
	MessageSanitized string
	Branch           string
	PRNumber         *int
	TaskID           string
	CommittedAt      time.Time
	HTMLURL          string
}

// CIRunStorageRecord mirrors ci_runs (007_github_entities.sql).
type CIRunStorageRecord struct {
	ID           string
	ProjectID    string
	RunID        int64
	PRNumber     *int
	WorkflowName string
	Conclusion   string
	Attempt      int
	HTMLURL      string
	StartedAt    *time.Time
	CompletedAt  *time.Time
}

const (
	sqlUpsertGitHubPR = `
INSERT INTO github_pull_requests (
  id, project_id, number, title, state, author_login, reviewers, merged_by_login,
  linked_issue_number, task_id, html_url, created_at, updated_at, merged_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
ON CONFLICT (project_id, number) DO UPDATE SET
  title = EXCLUDED.title,
  state = EXCLUDED.state,
  author_login = EXCLUDED.author_login,
  reviewers = EXCLUDED.reviewers,
  merged_by_login = EXCLUDED.merged_by_login,
  linked_issue_number = EXCLUDED.linked_issue_number,
  task_id = COALESCE(EXCLUDED.task_id, github_pull_requests.task_id),
  html_url = EXCLUDED.html_url,
  updated_at = EXCLUDED.updated_at,
  merged_at = EXCLUDED.merged_at`

	sqlListGitHubPRs = `
SELECT id, project_id, number, title, state, author_login, reviewers, merged_by_login,
       linked_issue_number, task_id, html_url, created_at, updated_at, merged_at
  FROM github_pull_requests
 WHERE project_id = $1
 ORDER BY updated_at DESC`

	sqlUpsertGitHubCommit = `
INSERT INTO github_commits (
  project_id, sha, author_login, message_sanitized, branch, pr_number, task_id, committed_at, html_url
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
ON CONFLICT (project_id, sha) DO UPDATE SET
  author_login = EXCLUDED.author_login,
  message_sanitized = EXCLUDED.message_sanitized,
  branch = EXCLUDED.branch,
  pr_number = COALESCE(EXCLUDED.pr_number, github_commits.pr_number),
  task_id = COALESCE(EXCLUDED.task_id, github_commits.task_id),
  html_url = EXCLUDED.html_url`

	sqlListGitHubCommits = `
SELECT project_id, sha, author_login, message_sanitized, branch, pr_number, task_id, committed_at, html_url
  FROM github_commits
 WHERE project_id = $1
 ORDER BY committed_at DESC`

	sqlUpsertCIRun = `
INSERT INTO ci_runs (
  id, project_id, run_id, pr_number, workflow_name, conclusion, attempt, html_url, started_at, completed_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
ON CONFLICT (project_id, run_id, attempt) DO UPDATE SET
  pr_number = COALESCE(EXCLUDED.pr_number, ci_runs.pr_number),
  workflow_name = EXCLUDED.workflow_name,
  conclusion = EXCLUDED.conclusion,
  html_url = EXCLUDED.html_url,
  started_at = EXCLUDED.started_at,
  completed_at = EXCLUDED.completed_at`

	sqlListCIRuns = `
SELECT id, project_id, run_id, pr_number, workflow_name, conclusion, attempt, html_url, started_at, completed_at
  FROM ci_runs
 WHERE project_id = $1
 ORDER BY COALESCE(started_at, completed_at, NOW()) DESC`
)

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (r *PostgresRepository) UpsertGitHubPullRequest(ctx context.Context, pr GitHubPRRecord) error {
	revBytes, _ := json.Marshal(pr.Reviewers)
	if len(revBytes) == 0 || string(revBytes) == "null" {
		revBytes = []byte("[]")
	}
	_, err := r.db.ExecContext(ctx, sqlUpsertGitHubPR,
		pr.ID, pr.ProjectID, pr.Number, pr.Title, pr.State, pr.AuthorLogin,
		revBytes, pr.MergedByLogin, pr.LinkedIssueNumber, nullIfEmpty(pr.TaskID),
		pr.HTMLURL, pr.CreatedAt, pr.UpdatedAt, pr.MergedAt,
	)
	return err
}

func (r *PostgresRepository) ListGitHubPullRequests(ctx context.Context, projectID string) ([]GitHubPRRecord, error) {
	rows, err := r.db.QueryContext(ctx, sqlListGitHubPRs, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]GitHubPRRecord, 0)
	for rows.Next() {
		var rec GitHubPRRecord
		var revRaw []byte
		var linkedNum sql.NullInt64
		var taskID sql.NullString
		var mergedAt sql.NullTime
		if err := rows.Scan(
			&rec.ID, &rec.ProjectID, &rec.Number, &rec.Title, &rec.State,
			&rec.AuthorLogin, &revRaw, &rec.MergedByLogin, &linkedNum, &taskID,
			&rec.HTMLURL, &rec.CreatedAt, &rec.UpdatedAt, &mergedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(revRaw, &rec.Reviewers)
		if linkedNum.Valid {
			v := int(linkedNum.Int64)
			rec.LinkedIssueNumber = &v
		}
		if taskID.Valid {
			rec.TaskID = taskID.String
		}
		if mergedAt.Valid {
			t := mergedAt.Time
			rec.MergedAt = &t
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (r *PostgresRepository) UpsertGitHubCommit(ctx context.Context, cm GitHubCommitRecord) error {
	_, err := r.db.ExecContext(ctx, sqlUpsertGitHubCommit,
		cm.ProjectID, cm.SHA, cm.AuthorLogin, cm.MessageSanitized, cm.Branch,
		cm.PRNumber, nullIfEmpty(cm.TaskID), cm.CommittedAt, cm.HTMLURL,
	)
	return err
}

func (r *PostgresRepository) ListGitHubCommits(ctx context.Context, projectID string) ([]GitHubCommitRecord, error) {
	rows, err := r.db.QueryContext(ctx, sqlListGitHubCommits, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]GitHubCommitRecord, 0)
	for rows.Next() {
		var rec GitHubCommitRecord
		var prNum sql.NullInt64
		var taskID sql.NullString
		if err := rows.Scan(
			&rec.ProjectID, &rec.SHA, &rec.AuthorLogin, &rec.MessageSanitized,
			&rec.Branch, &prNum, &taskID, &rec.CommittedAt, &rec.HTMLURL,
		); err != nil {
			return nil, err
		}
		if prNum.Valid {
			v := int(prNum.Int64)
			rec.PRNumber = &v
		}
		if taskID.Valid {
			rec.TaskID = taskID.String
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (r *PostgresRepository) UpsertCIRun(ctx context.Context, run CIRunStorageRecord) error {
	_, err := r.db.ExecContext(ctx, sqlUpsertCIRun,
		run.ID, run.ProjectID, run.RunID, run.PRNumber, run.WorkflowName,
		run.Conclusion, run.Attempt, run.HTMLURL, run.StartedAt, run.CompletedAt,
	)
	return err
}

// LinkPRToTask updates task_id on a persisted GitHub pull request within the same project (anti-IDOR).
func (r *PostgresRepository) LinkPRToTask(ctx context.Context, projectID string, prNumber int, taskID string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE github_pull_requests SET task_id = $3 WHERE project_id = $1 AND number = $2 AND ($3::uuid IS NULL OR EXISTS (SELECT 1 FROM tasks t WHERE t.id = $3 AND t.project_id = $1))`, projectID, prNumber, nullIfEmpty(taskID))
	if err != nil {
		return err
	}
	if n, rErr := res.RowsAffected(); rErr == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// LinkCommitToTask updates task_id on a persisted GitHub commit within the same project (anti-IDOR).
func (r *PostgresRepository) LinkCommitToTask(ctx context.Context, projectID, sha, taskID string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE github_commits SET task_id = $3 WHERE project_id = $1 AND sha = $2 AND ($3::uuid IS NULL OR EXISTS (SELECT 1 FROM tasks t WHERE t.id = $3 AND t.project_id = $1))`, projectID, sha, nullIfEmpty(taskID))
	if err != nil {
		return err
	}
	if n, rErr := res.RowsAffected(); rErr == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (r *PostgresRepository) ListCIRuns(ctx context.Context, projectID string) ([]CIRunStorageRecord, error) {
	rows, err := r.db.QueryContext(ctx, sqlListCIRuns, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]CIRunStorageRecord, 0)
	for rows.Next() {
		var rec CIRunStorageRecord
		var prNum sql.NullInt64
		var startedAt, completedAt sql.NullTime
		if err := rows.Scan(
			&rec.ID, &rec.ProjectID, &rec.RunID, &prNum, &rec.WorkflowName,
			&rec.Conclusion, &rec.Attempt, &rec.HTMLURL, &startedAt, &completedAt,
		); err != nil {
			return nil, err
		}
		if prNum.Valid {
			v := int(prNum.Int64)
			rec.PRNumber = &v
		}
		if startedAt.Valid {
			t := startedAt.Time
			rec.StartedAt = &t
		}
		if completedAt.Valid {
			t := completedAt.Time
			rec.CompletedAt = &t
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}
