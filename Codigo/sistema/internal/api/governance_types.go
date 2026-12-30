package api

import (
	"encoding/json"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/storage"
)

// ProposalDiffRow describes one structured before/after change displayed before AI rationale.
type ProposalDiffRow struct {
	Target    string `json:"target"`
	Parameter string `json:"parameter"`
	Before    string `json:"before"`
	After     string `json:"after"`
}

// AIProposalRecord represents a governed Category 2 proposal awaiting human approval (RF08/RF09).
type AIProposalRecord struct {
	ID                     string             `json:"id"`
	ProjectID              string             `json:"project_id"`
	ActionType             string             `json:"action_type"`
	Category               int                `json:"category"`
	BaseStateVersion       int64              `json:"base_state_version"`
	Summary                string             `json:"summary"`
	Warning                string             `json:"warning,omitempty"`
	EmpiricalEvent         bool               `json:"empirical_event"`
	RequiresDoubleConfirm  bool               `json:"requires_double_confirm"`
	RawRationaleUnverified string             `json:"raw_rationale_unverified"`
	Diff                   []ProposalDiffRow  `json:"diff,omitempty"`
	DeltaMeanF             float64            `json:"delta_mean_f"`
	DeltaP50               float64            `json:"delta_p50"`
	DeltaP85               float64            `json:"delta_p85"`
	DeltaP95               float64            `json:"delta_p95"`
	DeltaCritIndices       map[string]float64 `json:"delta_crit_indices,omitempty"`
	Status                 string             `json:"status"`
	CreatedAt              string             `json:"created_at"`
}

// DraftRiskRecord represents a quarantined AI-suggested risk (status: DRAFT | PROMOTED | EXPIRED | REJECTED).
type DraftRiskRecord struct {
	ID               string  `json:"id"`
	ProjectID        string  `json:"project_id"`
	TaskID           string  `json:"task_id,omitempty"`
	Title            string  `json:"title"`
	Probability      float64 `json:"probability"`
	ImpactDays       float64 `json:"impact_days"`
	BaseStateVersion int64   `json:"base_state_version"`
	Status           string  `json:"status"`
	CreatedAt        string  `json:"created_at"`
	ExpiresAt        string  `json:"expires_at"`
}

type proposalDiffPayload struct {
	storage.ApprovedProposalDiff
	Summary               string             `json:"summary"`
	Warning               string             `json:"warning,omitempty"`
	EmpiricalEvent        bool               `json:"empirical_event,omitempty"`
	RequiresDoubleConfirm bool               `json:"requires_double_confirm,omitempty"`
	Diff                  []ProposalDiffRow  `json:"diff,omitempty"`
	DeltaMeanF            float64            `json:"delta_mean_f,omitempty"`
	DeltaP50              float64            `json:"delta_p50,omitempty"`
	DeltaP85              float64            `json:"delta_p85,omitempty"`
	DeltaP95              float64            `json:"delta_p95,omitempty"`
	DeltaCritIndices      map[string]float64 `json:"delta_crit_indices,omitempty"`
}

type auditEventInput struct {
	projectID        string
	actorID          string
	actionType       string
	payloadCanonical string
}

func mapPGProposalToAPI(rec storage.AIProposalStorageRecord) AIProposalRecord {
	var diff proposalDiffPayload
	_ = json.Unmarshal([]byte(rec.ProposedDiff), &diff)
	return AIProposalRecord{
		ID: rec.ID, ProjectID: rec.ProjectID, ActionType: rec.ActionType, Category: rec.Category,
		BaseStateVersion: rec.BaseStateVersion, Summary: diff.Summary,
		Warning: diff.Warning, EmpiricalEvent: diff.EmpiricalEvent,
		RequiresDoubleConfirm: diff.RequiresDoubleConfirm, Diff: diff.Diff,
		RawRationaleUnverified: rec.RawRationaleUnverified,
		DeltaMeanF: diff.DeltaMeanF, DeltaP50: diff.DeltaP50, DeltaP85: diff.DeltaP85,
		DeltaP95: diff.DeltaP95, DeltaCritIndices: diff.DeltaCritIndices,
		Status: rec.Status, CreatedAt: rec.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func mapPGDraftToAPI(rec storage.DraftRiskStorageRecord) DraftRiskRecord {
	return DraftRiskRecord{
		ID: rec.ID, ProjectID: rec.ProjectID, TaskID: rec.TaskID, Title: rec.DescriptionPlain,
		Probability: rec.ProbP, ImpactDays: rec.ImpactDays, BaseStateVersion: rec.BaseStateVersion,
		Status: rec.Status, CreatedAt: rec.CreatedAt.UTC().Format(time.RFC3339),
		ExpiresAt: rec.CreatedAt.UTC().Add(storage.DraftMaxAge).Format(time.RFC3339),
	}
}

func marshalCanonicalMeta(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}
