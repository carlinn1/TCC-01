package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/domain"
)

const (
	DraftMaxAge          = 7 * 24 * time.Hour
	DraftMaxVersionDelta = 5
	ProposalMaxAge       = 7 * 24 * time.Hour
)

var (
	ErrProposalStale      = errors.New("proposal is stale")
	ErrProposalExpired    = errors.New("proposal has expired")
	ErrDraftExpired       = errors.New("draft risk has expired")
	ErrDraftQuotaExceeded = errors.New("draft risk quota exceeded")
	ErrVersionConflict    = errors.New("project state version changed during operation")
	ErrDAGCycle           = errors.New("dependency change introduces a cycle")
)

// ApprovedProposalDiff carries structured mutation parameters stored in ai_proposals.proposed_diff.
type ApprovedProposalDiff struct {
	TaskID      string   `json:"task_id,omitempty"`
	NewTO       *float64 `json:"new_t_o,omitempty"`
	NewTM       *float64 `json:"new_t_m,omitempty"`
	NewTP       *float64 `json:"new_t_p,omitempty"`
	PredID      string   `json:"pred_id,omitempty"`
	SuccID      string   `json:"succ_id,omitempty"`
	RiskID      string   `json:"risk_id,omitempty"`
	DraftRiskID string   `json:"draft_risk_id,omitempty"`
	ProbP       *float64 `json:"prob_p,omitempty"`
	ImpactDays  *float64 `json:"impact_days,omitempty"`
	IsActive    *bool    `json:"is_active,omitempty"`
}

// ApplyProposalInput holds fields for atomic Cat. 2 approval.
type ApplyProposalInput struct {
	ProjectID        string
	ProposalID       string
	ActorID          string
	NewRiskID        string
	PayloadCanonical string
}

// PromoteDraftInput holds fields for promoting a DRAFT risk into a queued Cat. 2 proposal (Option A).
type PromoteDraftInput struct {
	ProjectID        string
	DraftID          string
	ActorID          string
	Proposal         AIProposalStorageRecord
	PayloadCanonical string
}

const (
	sqlLockProjectVersion = `SELECT state_version, baseline_version FROM projects WHERE id = $1 FOR UPDATE`
	sqlBumpProjectVersion = `UPDATE projects SET state_version = state_version + 1, updated_at = now() WHERE id = $1`
	sqlMarkScenariosStale = `UPDATE simulation_scenarios SET is_stale = TRUE WHERE project_id = $1`
	sqlMarkSiblingsStale  = `UPDATE ai_proposals ap SET status = 'STALE' FROM simulation_scenarios ss WHERE ap.scenario_id = ss.id AND ss.project_id = $1 AND ap.id <> $2 AND ap.status = 'PENDING_APPROVAL'`
	sqlExpireProposals    = `UPDATE ai_proposals ap SET status = 'EXPIRED' FROM simulation_scenarios ss WHERE ap.scenario_id = ss.id AND ss.project_id = $1 AND ap.status = 'PENDING_APPROVAL' AND ap.created_at < $2`
	sqlStaleProposals     = `UPDATE ai_proposals ap SET status = 'STALE' FROM simulation_scenarios ss WHERE ap.scenario_id = ss.id AND ss.project_id = $1 AND ap.status = 'PENDING_APPROVAL' AND ap.base_state_version < $2`
	sqlExpireDrafts       = `UPDATE draft_risks SET status = 'EXPIRED' WHERE project_id = $1 AND status = 'DRAFT' AND (created_at < $2 OR ($3 - base_state_version) > $4)`
	sqlUpdateProposalStat = `UPDATE ai_proposals SET status = $2, decided_at = now() WHERE id = $1`
	sqlUpdateDraftStat    = `UPDATE draft_risks SET status = $2 WHERE project_id = $1 AND id = $3 AND status = 'DRAFT'`
	sqlGetProposalLocked  = `
SELECT ap.id, ss.project_id, ap.scenario_id, ap.action_type, ap.category, ap.base_state_version,
       ap.proposed_diff::text, ap.raw_rationale_unverified, ap.verifier_passed, ap.status, ap.created_at, ap.decided_at
  FROM ai_proposals ap
  JOIN simulation_scenarios ss ON ss.id = ap.scenario_id
 WHERE ss.project_id = $1 AND ap.id = $2
   AND ap.status = 'PENDING_APPROVAL'
 FOR UPDATE OF ap`
	sqlUpdateTaskEstimateFromGov = `
UPDATE tasks
   SET t_o = $3, t_m = $4, t_p = $5, needs_estimate = FALSE, updated_at = now()
 WHERE project_id = $1 AND id = $2`
	sqlToggleRiskActive = `
UPDATE risks r
   SET is_active = $3
  FROM tasks t
 WHERE r.id = $2 AND r.task_id = t.id AND t.project_id = $1`
	sqlBumpBaselineVersion = `UPDATE projects SET baseline_version = baseline_version + 1, state_version = state_version + 1, updated_at = now() WHERE id = $1`
)

// BumpProjectStateVersion advances projects.state_version and marks scenarios stale (GF-03).
func (r *PostgresRepository) BumpProjectStateVersion(ctx context.Context, projectID string) error {
	return r.WithTx(ctx, func(tx *PostgresRepository) error {
		if _, err := tx.db.ExecContext(ctx, sqlBumpProjectVersion, projectID); err != nil {
			return err
		}
		_, err := tx.db.ExecContext(ctx, sqlMarkScenariosStale, projectID)
		return err
	})
}

// ExpireStaleGovernance marks outdated pending proposals and drafts as EXPIRED or STALE (BDD-03/05).
func (r *PostgresRepository) ExpireStaleGovernance(ctx context.Context, projectID string, currentVersion int64) error {
	cutoff := time.Now().UTC().Add(-DraftMaxAge)
	return r.WithTx(ctx, func(tx *PostgresRepository) error {
		if _, err := tx.db.ExecContext(ctx, sqlExpireProposals, projectID, cutoff); err != nil {
			return err
		}
		if _, err := tx.db.ExecContext(ctx, sqlStaleProposals, projectID, currentVersion); err != nil {
			return err
		}
		_, err := tx.db.ExecContext(ctx, sqlExpireDrafts, projectID, cutoff, currentVersion, DraftMaxVersionDelta)
		return err
	})
}

// InsertDraftRiskWithQuota prevents TOCTOU > maxQuota using SELECT ... FOR UPDATE on projects (GF-04, CWE-362).
func (r *PostgresRepository) InsertDraftRiskWithQuota(ctx context.Context, d DraftRiskStorageRecord, maxQuota int) (DraftRiskStorageRecord, error) {
	if d.Status == "" {
		d.Status = "DRAFT"
	}
	var out DraftRiskStorageRecord
	err := r.WithTx(ctx, func(tx *PostgresRepository) error {
		var sv, bv int64
		if err := tx.db.QueryRowContext(ctx, sqlLockProjectVersion, d.ProjectID).Scan(&sv, &bv); err != nil {
			return err
		}
		var count int
		if err := tx.db.QueryRowContext(ctx, sqlCountActiveDraftRisks, d.ProjectID, sv).Scan(&count); err != nil {
			return err
		}
		if count >= maxQuota {
			return ErrDraftQuotaExceeded
		}
		d.BaseStateVersion = sv
		out = d
		return tx.db.QueryRowContext(ctx, sqlInsertDraftRisk,
			d.ID, d.ProjectID, d.TaskID, d.BaseStateVersion, d.DescriptionPlain, d.ProbP, d.ImpactDays, d.Status,
		).Scan(&out.CreatedAt)
	})
	return out, err
}

type promoteTxState struct {
	proposalOut AIProposalStorageRecord
	draftOut    DraftRiskStorageRecord
	outcomeErr  error
}

type applyTxState struct {
	updated    AIProposalStorageRecord
	outcomeErr error
}

// PromoteDraftRiskToProposalTx marks DRAFT as PROMOTED and queues a Cat. 2 proposal without touching risks (GF-01 Option A).
func (r *PostgresRepository) PromoteDraftRiskToProposalTx(ctx context.Context, in PromoteDraftInput) (AIProposalStorageRecord, DraftRiskStorageRecord, error) {
	var st promoteTxState
	if err := r.WithTx(ctx, func(tx *PostgresRepository) error { return tx.promoteDraftTxBody(ctx, in, &st) }); err != nil {
		return AIProposalStorageRecord{}, DraftRiskStorageRecord{}, err
	}
	return st.proposalOut, st.draftOut, st.outcomeErr
}

func (r *PostgresRepository) promoteDraftTxBody(ctx context.Context, in PromoteDraftInput, st *promoteTxState) error {
	var sv, bv int64
	if err := r.db.QueryRowContext(ctx, sqlLockProjectVersion, in.ProjectID).Scan(&sv, &bv); err != nil {
		return err
	}
	if sv != in.Proposal.BaseStateVersion {
		return ErrVersionConflict
	}
	dr, err := scanDraftRisk(r.db.QueryRowContext(ctx,
		`SELECT id, project_id, task_id, base_state_version, description_plain, prob_p, impact_days, status, created_at FROM draft_risks WHERE project_id = $1 AND id = $2 AND status = 'DRAFT' FOR UPDATE`,
		in.ProjectID, in.DraftID))
	if err != nil {
		return err
	}
	if sv-dr.BaseStateVersion > DraftMaxVersionDelta || time.Since(dr.CreatedAt) > DraftMaxAge {
		_, _ = r.db.ExecContext(ctx, sqlUpdateDraftStat, in.ProjectID, "EXPIRED", in.DraftID)
		st.outcomeErr = ErrDraftExpired
		return nil // commit EXPIRED transition
	}
	if _, err := r.db.ExecContext(ctx, sqlUpdateDraftStat, in.ProjectID, "PROMOTED", in.DraftID); err != nil {
		return err
	}
	dr.Status = "PROMOTED"
	st.draftOut = dr
	p := in.Proposal
	p.BaseStateVersion = sv
	if err := r.db.QueryRowContext(ctx, sqlInsertAIProposal, p.ID, p.ScenarioID, p.ActionType, p.Category, p.BaseStateVersion, p.ProposedDiff, p.RawRationaleUnverified, p.VerifierPassed, p.Status).Scan(&p.CreatedAt); err != nil {
		return err
	}
	st.proposalOut = p
	return r.InsertAuditLog(ctx, AuditLogInput{ProjectID: in.ProjectID, ActorID: in.ActorID, ActionType: "DRAFT_RISK_PROMOTED", PayloadCanonical: in.PayloadCanonical})
}

// ApplyApprovedProposalTx commits STALE/EXPIRED outside rollback, or atomically applies Cat. 2 mutation + state_version + audit_logs.
func (r *PostgresRepository) ApplyApprovedProposalTx(ctx context.Context, in ApplyProposalInput) (AIProposalStorageRecord, error) {
	var st applyTxState
	if err := r.WithTx(ctx, func(tx *PostgresRepository) error { return tx.applyProposalTxBody(ctx, in, &st) }); err != nil {
		return AIProposalStorageRecord{}, err
	}
	return st.updated, st.outcomeErr
}

func (r *PostgresRepository) applyProposalTxBody(ctx context.Context, in ApplyProposalInput, st *applyTxState) error {
	var sv, bv int64
	if err := r.db.QueryRowContext(ctx, sqlLockProjectVersion, in.ProjectID).Scan(&sv, &bv); err != nil {
		return err
	}
	rec, err := scanAIProposal(r.db.QueryRowContext(ctx, sqlGetProposalLocked, in.ProjectID, in.ProposalID))
	if err != nil {
		return err
	}
	if time.Since(rec.CreatedAt) > ProposalMaxAge {
		_, _ = r.db.ExecContext(ctx, sqlUpdateProposalStat, rec.ID, "EXPIRED")
		st.outcomeErr = ErrProposalExpired
		return nil // commit EXPIRED transition
	}
	if rec.BaseStateVersion != sv {
		_, _ = r.db.ExecContext(ctx, sqlUpdateProposalStat, rec.ID, "STALE")
		st.outcomeErr = ErrProposalStale
		return nil // commit STALE transition
	}
	if err := r.applyCat2Mutation(ctx, rec, in.NewRiskID); err != nil {
		return err
	}
	if err := r.finalizeApprovedProposal(ctx, in, rec.ActionType); err != nil {
		return err
	}
	rec.Status = "APPROVED"
	st.updated = rec
	return nil
}

func (r *PostgresRepository) applyCat2Mutation(ctx context.Context, rec AIProposalStorageRecord, newRiskID string) error {
	var diff ApprovedProposalDiff
	_ = json.Unmarshal([]byte(rec.ProposedDiff), &diff)
	switch rec.ActionType {
	case "UPDATE_TASK_ESTIMATES":
		if diff.TaskID == "" || diff.NewTO == nil || diff.NewTM == nil || diff.NewTP == nil {
			return errors.New("incomplete task estimate diff")
		}
		_, err := r.db.ExecContext(ctx, sqlUpdateTaskEstimateFromGov, rec.ProjectID, diff.TaskID, *diff.NewTO, *diff.NewTM, *diff.NewTP)
		return err
	case "MODIFY_DEPENDENCY_GRAPH":
		return r.applyDependencyMutation(ctx, rec.ProjectID, diff)
	case "ACTIVATE_OR_MITIGATE_RISK":
		return r.applyRiskMutation(ctx, riskMutationInput{projectID: rec.ProjectID, diff: diff, newRiskID: newRiskID})
	case "UPDATE_PROJECT_BASELINE":
		return nil // baseline_version incremented in finalizeApprovedProposal
	default:
		return fmt.Errorf("unsupported Cat. 2 action_type: %s", rec.ActionType)
	}
}

func (r *PostgresRepository) applyDependencyMutation(ctx context.Context, projectID string, diff ApprovedProposalDiff) error {
	tasks, err := r.ListTasks(ctx, projectID)
	if err != nil {
		return err
	}
	deps, err := r.ListDependencies(ctx, projectID)
	if err != nil {
		return err
	}
	newDep := domain.Dependency{ProjectID: projectID, PredID: diff.PredID, SuccID: diff.SuccID}
	if err := domain.ValidateDAG(projectID, tasks, append(deps, newDep)); err != nil {
		return fmt.Errorf("%w: %v", ErrDAGCycle, err)
	}
	return r.AddDependency(ctx, newDep)
}

type riskMutationInput struct {
	projectID string
	diff      ApprovedProposalDiff
	newRiskID string
}

func (r *PostgresRepository) applyRiskMutation(ctx context.Context, in riskMutationInput) error {
	active := in.diff.IsActive == nil || *in.diff.IsActive
	if in.diff.RiskID != "" {
		res, err := r.db.ExecContext(ctx, sqlToggleRiskActive, in.projectID, in.diff.RiskID, active)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errors.New("target risk not found in project")
		}
		return nil
	}
	if in.diff.TaskID == "" || in.diff.ProbP == nil || in.diff.ImpactDays == nil || in.newRiskID == "" {
		return errors.New("incomplete risk creation diff")
	}
	_, err := r.db.ExecContext(ctx, sqlInsertRisk, in.newRiskID, in.diff.TaskID, *in.diff.ProbP, *in.diff.ImpactDays, active)
	return err
}

func (r *PostgresRepository) finalizeApprovedProposal(ctx context.Context, in ApplyProposalInput, actionType string) error {
	if _, err := r.db.ExecContext(ctx, sqlUpdateProposalStat, in.ProposalID, "APPROVED"); err != nil {
		return err
	}
	versionSQL := sqlBumpProjectVersion
	if actionType == "UPDATE_PROJECT_BASELINE" {
		versionSQL = sqlBumpBaselineVersion
	}
	if _, err := r.db.ExecContext(ctx, versionSQL, in.ProjectID); err != nil {
		return err
	}
	if _, err := r.db.ExecContext(ctx, sqlMarkScenariosStale, in.ProjectID); err != nil {
		return err
	}
	if _, err := r.db.ExecContext(ctx, sqlMarkSiblingsStale, in.ProjectID, in.ProposalID); err != nil {
		return err
	}
	return r.InsertAuditLog(ctx, AuditLogInput{
		ProjectID: in.ProjectID, ActorID: in.ActorID, ActionType: "PROPOSAL_APPROVED", PayloadCanonical: in.PayloadCanonical,
	})
}
