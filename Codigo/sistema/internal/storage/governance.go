package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// AIProposalStorageRecord mirrors ai_proposals joined with simulation_scenarios for project scoping (GF-05).
type AIProposalStorageRecord struct {
	ID                     string
	ProjectID              string
	ScenarioID             string
	ActionType             string
	Category               int
	BaseStateVersion       int64
	ProposedDiff           string
	RawRationaleUnverified string
	VerifierPassed         bool
	Status                 string
	CreatedAt              time.Time
	DecidedAt              *time.Time
}

// DraftRiskStorageRecord mirrors draft_risks in 001_initial_schema.sql (status: DRAFT|PROMOTED|EXPIRED|REJECTED).
type DraftRiskStorageRecord struct {
	ID               string
	ProjectID        string
	TaskID           string
	BaseStateVersion int64
	DescriptionPlain string
	ProbP            float64
	ImpactDays       float64
	Status           string
	CreatedAt        time.Time
}

const (
	sqlInsertAIProposal = `
INSERT INTO ai_proposals
    (id, scenario_id, action_type, category, base_state_version, proposed_diff, raw_rationale_unverified, verifier_passed, status)
VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7, $8, $9)
RETURNING created_at`

	sqlListAIProposalsByProject = `
SELECT ap.id, ss.project_id, ap.scenario_id, ap.action_type, ap.category, ap.base_state_version,
       ap.proposed_diff::text, ap.raw_rationale_unverified, ap.verifier_passed, ap.status, ap.created_at, ap.decided_at
  FROM ai_proposals ap
  JOIN simulation_scenarios ss ON ss.id = ap.scenario_id
 WHERE ss.project_id = $1
 ORDER BY ap.created_at DESC
 LIMIT 100`

	sqlDecideAIProposal = `
UPDATE ai_proposals ap
   SET status = $3,
       decided_at = now()
  FROM simulation_scenarios ss
 WHERE ap.id = $2
   AND ap.scenario_id = ss.id
   AND ss.project_id = $1
   AND ap.status = 'PENDING_APPROVAL'
RETURNING ap.id, ss.project_id, ap.scenario_id, ap.action_type, ap.category, ap.base_state_version,
          ap.proposed_diff::text, ap.raw_rationale_unverified, ap.verifier_passed, ap.status, ap.created_at, ap.decided_at`

	sqlInsertDraftRisk = `
INSERT INTO draft_risks (id, project_id, task_id, base_state_version, description_plain, prob_p, impact_days, status)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
RETURNING created_at`

	sqlListDraftRisksByProject = `
SELECT id, project_id, task_id, base_state_version, description_plain, prob_p, impact_days, status, created_at
  FROM draft_risks
 WHERE project_id = $1
 ORDER BY created_at DESC
 LIMIT 100`

	sqlDecideDraftRisk = `
UPDATE draft_risks
   SET status = $3
 WHERE project_id = $1
   AND id = $2
   AND status = 'DRAFT'
RETURNING id, project_id, task_id, base_state_version, description_plain, prob_p, impact_days, status, created_at`

	sqlInsertRisk = `
INSERT INTO risks (id, task_id, prob_p, impact_days, is_active)
VALUES ($1, $2, $3, $4, $5)`
)

// InsertAIProposal inserts a governed Category 2 proposal row linked to scenario_id.
func (r *PostgresRepository) InsertAIProposal(ctx context.Context, p AIProposalStorageRecord) (AIProposalStorageRecord, error) {
	diff := p.ProposedDiff
	if diff == "" {
		diff = "{}"
	}
	err := r.db.QueryRowContext(ctx, sqlInsertAIProposal,
		p.ID, p.ScenarioID, p.ActionType, p.Category, p.BaseStateVersion,
		diff, p.RawRationaleUnverified, p.VerifierPassed, p.Status,
	).Scan(&p.CreatedAt)
	return p, err
}

// ListAIProposals lists proposals scoped strictly to projectID via JOIN simulation_scenarios (GF-05 anti-IDOR).
func (r *PostgresRepository) ListAIProposals(ctx context.Context, projectID string) ([]AIProposalStorageRecord, error) {
	rows, err := r.db.QueryContext(ctx, sqlListAIProposalsByProject, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AIProposalStorageRecord, 0)
	for rows.Next() {
		rec, err := scanAIProposal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, ignoreNoRows(rows.Err())
}

// ProposalDecisionInput groups fields for DecideAIProposal (R15).
type ProposalDecisionInput struct {
	ProjectID  string
	ProposalID string
	Decision   string
}

// DraftDecisionInput groups fields for DecideDraftRisk (R15).
type DraftDecisionInput struct {
	ProjectID string
	DraftID   string
	Decision  string
	NewRiskID string
}

// DecideAIProposal atomically transitions a PENDING_APPROVAL proposal scoped to ProjectID.
func (r *PostgresRepository) DecideAIProposal(ctx context.Context, in ProposalDecisionInput) (AIProposalStorageRecord, error) {
	return scanAIProposal(r.db.QueryRowContext(ctx, sqlDecideAIProposal, in.ProjectID, in.ProposalID, in.Decision))
}

func scanAIProposal(row RowScanner) (AIProposalStorageRecord, error) {
	var rec AIProposalStorageRecord
	var decidedAt sql.NullTime
	if err := row.Scan(
		&rec.ID, &rec.ProjectID, &rec.ScenarioID, &rec.ActionType, &rec.Category,
		&rec.BaseStateVersion, &rec.ProposedDiff, &rec.RawRationaleUnverified,
		&rec.VerifierPassed, &rec.Status, &rec.CreatedAt, &decidedAt,
	); err != nil {
		return AIProposalStorageRecord{}, err
	}
	if decidedAt.Valid {
		t := decidedAt.Time
		rec.DecidedAt = &t
	}
	return rec, nil
}

// InsertDraftRisk inserts a quarantined draft risk with canonical status DRAFT (GF-05).
func (r *PostgresRepository) InsertDraftRisk(ctx context.Context, d DraftRiskStorageRecord) (DraftRiskStorageRecord, error) {
	if d.Status == "" {
		d.Status = "DRAFT"
	}
	err := r.db.QueryRowContext(ctx, sqlInsertDraftRisk,
		d.ID, d.ProjectID, d.TaskID, d.BaseStateVersion, d.DescriptionPlain, d.ProbP, d.ImpactDays, d.Status,
	).Scan(&d.CreatedAt)
	return d, err
}

// ListDraftRisks lists draft_risks for a project.
func (r *PostgresRepository) ListDraftRisks(ctx context.Context, projectID string) ([]DraftRiskStorageRecord, error) {
	rows, err := r.db.QueryContext(ctx, sqlListDraftRisksByProject, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]DraftRiskStorageRecord, 0)
	for rows.Next() {
		rec, err := scanDraftRisk(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, ignoreNoRows(rows.Err())
}

// DecideDraftRisk transitions a DRAFT risk to PROMOTED or REJECTED; when PROMOTED, inserts into risks in the same transaction (GF-05/GF-06).
func (r *PostgresRepository) DecideDraftRisk(ctx context.Context, in DraftDecisionInput) (DraftRiskStorageRecord, error) {
	if in.Decision != "PROMOTED" && in.Decision != "REJECTED" {
		return DraftRiskStorageRecord{}, errors.New("invalid draft decision")
	}
	var updated DraftRiskStorageRecord
	err := r.WithTx(ctx, func(tx *PostgresRepository) error {
		var txErr error
		updated, txErr = scanDraftRisk(tx.db.QueryRowContext(ctx, sqlDecideDraftRisk, in.ProjectID, in.DraftID, in.Decision))
		if txErr != nil {
			return txErr
		}
		if in.Decision == "PROMOTED" && in.NewRiskID != "" {
			if _, err := tx.db.ExecContext(ctx, sqlInsertRisk, in.NewRiskID, updated.TaskID, updated.ProbP, updated.ImpactDays, true); err != nil {
				return fmt.Errorf("promote draft risk: %w", err)
			}
		}
		return nil
	})
	return updated, err
}

func scanDraftRisk(row RowScanner) (DraftRiskStorageRecord, error) {
	var rec DraftRiskStorageRecord
	err := row.Scan(
		&rec.ID, &rec.ProjectID, &rec.TaskID, &rec.BaseStateVersion,
		&rec.DescriptionPlain, &rec.ProbP, &rec.ImpactDays, &rec.Status, &rec.CreatedAt,
	)
	return rec, err
}
