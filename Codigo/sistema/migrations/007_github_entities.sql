-- 007_github_entities.sql
-- Onda P1: Rich GitHub ingestion (issues, PRs, commits, CI runs, sync cursors)
-- with strict PII/authorship isolation, needs_estimate backfill, partial simulations,
-- and partial unique index preventing duplicate active repository imports.

-- 1. Additional GitHub metadata and explicit estimation state on tasks
ALTER TABLE tasks
  ADD COLUMN IF NOT EXISTS labels JSONB NOT NULL DEFAULT '[]'::jsonb,
  ADD COLUMN IF NOT EXISTS milestone TEXT NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS opened_by_login TEXT NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS closed_by_login TEXT NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS assignees JSONB NOT NULL DEFAULT '[]'::jsonb,
  ADD COLUMN IF NOT EXISTS github_url TEXT NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS opened_at TIMESTAMPTZ,
  ADD COLUMN IF NOT EXISTS closed_at TIMESTAMPTZ,
  ADD COLUMN IF NOT EXISTS needs_estimate BOOLEAN NOT NULL DEFAULT FALSE;

-- Mark previously imported GitHub tasks (#N) that have never been manually edited in audit_logs
-- as needs_estimate = TRUE (never relying on magic values 1/2/4 alone).
UPDATE tasks t
SET needs_estimate = TRUE
WHERE t.external_key LIKE '#%'
  AND NOT EXISTS (
    SELECT 1
    FROM audit_logs al
    WHERE al.project_id = t.project_id
      AND al.action IN ('TASK_UPDATED', 'UPDATE_TASK', 'TASK_ESTIMATED')
      AND al.payload_summary LIKE '%' || t.id || '%'
  );

-- 2. Partial flag on simulation_scenarios (keep previews out of Previsto x Real)
ALTER TABLE simulation_scenarios
  ADD COLUMN IF NOT EXISTS is_partial BOOLEAN NOT NULL DEFAULT FALSE;

-- 3. Prevent duplicate active import of the same (repo_owner, repo_name)
CREATE UNIQUE INDEX IF NOT EXISTS idx_project_github_unique_repo_ci
  ON project_github_integrations (LOWER(repo_owner), LOWER(repo_name));

-- 4. Pull Requests (authorship isolated to project members only; never sent to AI)
CREATE TABLE IF NOT EXISTS github_pull_requests (
  id                  UUID PRIMARY KEY,
  project_id          UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  number              INT NOT NULL,
  title               TEXT NOT NULL,
  state               TEXT NOT NULL CHECK (state IN ('DRAFT', 'OPEN_REVIEW', 'MERGED', 'CLOSED')),
  author_login        TEXT NOT NULL DEFAULT '',
  reviewers           JSONB NOT NULL DEFAULT '[]'::jsonb,
  merged_by_login     TEXT NOT NULL DEFAULT '',
  linked_issue_number INT,
  task_id             UUID REFERENCES tasks(id) ON DELETE SET NULL,
  html_url            TEXT NOT NULL DEFAULT '',
  created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  merged_at           TIMESTAMPTZ,
  UNIQUE (project_id, number)
);

CREATE INDEX IF NOT EXISTS idx_github_prs_project_state
  ON github_pull_requests (project_id, state, updated_at DESC);

CREATE INDEX IF NOT EXISTS idx_github_prs_project_task
  ON github_pull_requests (project_id, task_id);

-- 5. Commits (sanitized message free of Co-authored-by / Signed-off-by / emails)
CREATE TABLE IF NOT EXISTS github_commits (
  project_id        UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  sha               TEXT NOT NULL,
  author_login      TEXT NOT NULL DEFAULT '',
  message_sanitized TEXT NOT NULL,
  branch            TEXT NOT NULL DEFAULT '',
  pr_number         INT,
  task_id           UUID REFERENCES tasks(id) ON DELETE SET NULL,
  committed_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  html_url          TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (project_id, sha)
);

CREATE INDEX IF NOT EXISTS idx_github_commits_project_time
  ON github_commits (project_id, committed_at DESC);

CREATE INDEX IF NOT EXISTS idx_github_commits_project_task
  ON github_commits (project_id, task_id);

-- 6. GitHub Actions / CI Runs (explicit run_id column matching UNIQUE constraint)
CREATE TABLE IF NOT EXISTS ci_runs (
  id            UUID PRIMARY KEY,
  project_id    UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  run_id        BIGINT NOT NULL,
  pr_number     INT,
  workflow_name TEXT NOT NULL DEFAULT '',
  conclusion    TEXT NOT NULL DEFAULT '',
  attempt       INT NOT NULL DEFAULT 1,
  html_url      TEXT NOT NULL DEFAULT '',
  started_at    TIMESTAMPTZ,
  completed_at  TIMESTAMPTZ,
  UNIQUE (project_id, run_id, attempt)
);

CREATE INDEX IF NOT EXISTS idx_ci_runs_project_pr
  ON ci_runs (project_id, pr_number, started_at DESC);

-- 7. Sync Cursors (stable ascending backfill + incremental since updates + rate limit state)
CREATE TABLE IF NOT EXISTS github_sync_cursors (
  project_id            UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  resource              TEXT NOT NULL CHECK (resource IN ('issues', 'pulls', 'commits', 'actions')),
  branch                TEXT NOT NULL DEFAULT '',
  initial_backfill_done BOOLEAN NOT NULL DEFAULT FALSE,
  next_page             INT NOT NULL DEFAULT 1,
  since_at              TIMESTAMPTZ,
  rate_limit_remaining  INT,
  rate_limit_reset_at   TIMESTAMPTZ,
  PRIMARY KEY (project_id, resource, branch)
);
