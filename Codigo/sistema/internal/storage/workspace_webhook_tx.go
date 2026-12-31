package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/carlinn1/tcc-sistema/internal/domain"
)

// WebhookTaskPatch carries only the existing columns mutated by domain.ApplyGitEvent (GF-17).
type WebhookTaskPatch struct {
	ProjectID string
	TaskID    string
	Status    domain.TaskStatus
	ProgressC float64
}

// WebhookTxInput describes a single atomic GitHub webhook transaction under gdg_app_login.
type WebhookTxInput struct {
	Event              ProjectEventRecord
	TaskPatch          *WebhookTaskPatch
	BumpVersion        bool
	AuditActorID       string
	AuditActionType    string
	AuditPayload       string
	MemberRemoveUserID string
	MemberRemoveMeta   string
}

// WebhookTxResult summarizes what ApplyWebhookEventTx committed.
type WebhookTxResult struct {
	Inserted      bool
	MemberRemoved bool
}

const (
	sqlLookupPRTask = `
SELECT COALESCE(
         pr.task_id::text,
         (SELECT t.id::text
            FROM tasks t
           WHERE t.project_id = pr.project_id
             AND pr.linked_issue_number IS NOT NULL
             AND t.external_key = '#' || pr.linked_issue_number::text
           LIMIT 1),
         ''
       )
  FROM github_pull_requests pr
 WHERE pr.project_id = $1
   AND pr.number = $2
 LIMIT 1`

	sqlLockWebhookProject = `SELECT id FROM projects WHERE id = $1 FOR UPDATE`

	sqlApplyWebhookTaskPatch = `
UPDATE tasks
   SET status = $3,
       progress_c = $4,
       updated_at = now()
 WHERE project_id = $1
   AND id = $2`

	sqlWebhookMemberInfo = `
SELECT pm.role,
       COALESCE(LOWER(NULLIF(BTRIM(u.github_username), '')) = LOWER(NULLIF(BTRIM(gi.repo_owner), '')), FALSE)
  FROM project_members pm
  JOIN users u ON u.id = pm.user_id
  LEFT JOIN project_github_integrations gi ON gi.project_id = pm.project_id
 WHERE pm.project_id = $1
   AND pm.user_id = $2`

	sqlWebhookCountManagers = `SELECT COUNT(*) FROM project_members WHERE project_id = $1 AND role = 'MANAGER'`
	sqlWebhookDeleteMember  = `DELETE FROM project_members WHERE project_id = $1 AND user_id = $2`
)

// LookupPRTaskID resolves task_id via github_pull_requests (project_id, number) with linked_issue_number fallback (GF-03).
func (r *PostgresRepository) LookupPRTaskID(ctx context.Context, projectID string, prNumber int) (string, error) {
	if prNumber <= 0 {
		return "", nil
	}
	var taskID string
	err := r.db.QueryRowContext(ctx, sqlLookupPRTask, projectID, prNumber).Scan(&taskID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return taskID, err
}

func (r *PostgresRepository) removeMemberTx(ctx context.Context, projectID, userID string) (bool, error) {
	var role string
	var isOwner bool
	if err := r.db.QueryRowContext(ctx, sqlWebhookMemberInfo, projectID, userID).Scan(&role, &isOwner); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if isOwner {
		return false, nil // GF-05: preserve repository owner until explicit transfer in GitHub
	}
	if role == "MANAGER" {
		var mgrs int
		if err := r.db.QueryRowContext(ctx, sqlWebhookCountManagers, projectID).Scan(&mgrs); err != nil {
			return false, err
		}
		if mgrs <= 1 {
			return false, nil // Last-Manager invariant under projects FOR UPDATE lock
		}
	}
	if _, err := r.db.ExecContext(ctx, sqlWebhookDeleteMember, projectID, userID); err != nil {
		return false, err
	}
	return true, nil
}

func (r *PostgresRepository) handleMemberRemovalTx(ctx context.Context, in WebhookTxInput, out *WebhookTxResult) error {
	if in.MemberRemoveUserID == "" {
		return nil
	}
	removed, err := r.removeMemberTx(ctx, in.Event.ProjectID, in.MemberRemoveUserID)
	if err != nil || !removed {
		return err
	}
	out.MemberRemoved = true
	return r.InsertAuditLog(ctx, AuditLogInput{ProjectID: in.Event.ProjectID, ActorID: in.AuditActorID, ActionType: "MEMBER_REMOVED_FROM_GITHUB", PayloadCanonical: in.MemberRemoveMeta})
}

func (r *PostgresRepository) applyWebhookEffectsTx(ctx context.Context, in WebhookTxInput, out *WebhookTxResult) error {
	if in.TaskPatch != nil {
		if _, err := r.db.ExecContext(ctx, sqlApplyWebhookTaskPatch, in.TaskPatch.ProjectID, in.TaskPatch.TaskID, string(in.TaskPatch.Status), in.TaskPatch.ProgressC); err != nil {
			return fmt.Errorf("apply webhook task patch: %w", err)
		}
	}
	if in.BumpVersion {
		if err := r.BumpProjectStateVersion(ctx, in.Event.ProjectID); err != nil {
			return fmt.Errorf("bump state_version: %w", err)
		}
	}
	if err := r.handleMemberRemovalTx(ctx, in, out); err != nil {
		return err
	}
	return r.InsertAuditLog(ctx, AuditLogInput{ProjectID: in.Event.ProjectID, ActorID: in.AuditActorID, ActionType: in.AuditActionType, PayloadCanonical: in.AuditPayload})
}

// ApplyWebhookEventTx atomically persists dedup event, task transition, state_version bump, member removal, and audit log.
func (r *PostgresRepository) ApplyWebhookEventTx(ctx context.Context, in WebhookTxInput) (WebhookTxResult, error) {
	var out WebhookTxResult
	err := r.WithTx(ctx, func(tx *PostgresRepository) error {
		if in.BumpVersion || in.MemberRemoveUserID != "" {
			var locked string
			if err := tx.db.QueryRowContext(ctx, sqlLockWebhookProject, in.Event.ProjectID).Scan(&locked); err != nil {
				return fmt.Errorf("lock project: %w", err)
			}
		}
		inserted, err := tx.InsertProjectEventIfNew(ctx, in.Event)
		if err != nil || !inserted {
			return err
		}
		out.Inserted = true
		return tx.applyWebhookEffectsTx(ctx, in, &out)
	})
	return out, err
}
