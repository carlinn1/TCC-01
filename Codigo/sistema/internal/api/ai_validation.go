package api

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/governance"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

const empiricalWindow = 7 * 24 * time.Hour

func (s *Server) loadGovRisksAndBaseline(ctx context.Context, projectID string, snap *govProjectSnapshot) error {
	gp, ok := s.govStore()
	if !ok {
		return nil
	}
	var err error
	if snap.risks, err = gp.ListActiveRisksByProject(ctx, projectID); err != nil {
		return err
	}
	if snap.allRisks, err = gp.ListAllRisksByProject(ctx, projectID); err != nil {
		return err
	}
	b, err := gp.LatestBaselineScenario(ctx, projectID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	snap.baseline, snap.hasBase = b, true
	return nil
}

func (s *Server) countActiveDrafts(ctx context.Context, projectID string, version int64) int {
	if s.pg != nil {
		return s.countActiveDraftsPG(ctx, projectID, version)
	}
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	count := 0
	for _, d := range s.store.draftRisks[projectID] {
		if d.Status == "DRAFT" && d.BaseStateVersion == version {
			count++
		}
	}
	return count
}

func (s *Server) countActiveDraftsPG(ctx context.Context, projectID string, version int64) int {
	gp, ok := s.govStore()
	if !ok {
		return 0
	}
	n, err := gp.CountActiveDraftRisks(ctx, projectID, version)
	if err != nil {
		return 0
	}
	return n
}

func (s *Server) hasRecentEmpirical(ctx context.Context, projectID, taskID string) bool {
	if s.pg == nil {
		return false
	}
	gp, ok := s.govStore()
	if !ok {
		return false
	}
	okEv, err := gp.HasRecentEmpiricalEvent(ctx, storage.EmpiricalEventQuery{
		ProjectID: projectID, TaskID: taskID, Since: time.Now().UTC().Add(-empiricalWindow),
	})
	return err == nil && okEv
}

var modeActionRules = map[string]map[string]bool{
	"summary":    {"GENERATE_STATUS_SUMMARY": true},
	"draft_risk": {"CREATE_DRAFT_RISK": true},
	"what_if":    {"UPDATE_TASK_ESTIMATES": true, "MODIFY_DEPENDENCY_GRAPH": true, "ACTIVATE_OR_MITIGATE_RISK": true, "UPDATE_PROJECT_BASELINE": true},
}

func validateActionModeAndOwnership(mode string, parsed governance.ProposalPayload, snap govProjectSnapshot) string {
	if msg := validateModeActionMatch(mode, parsed.ActionType); msg != "" {
		return msg
	}
	if parsed.TaskID != "" {
		if _, ok := findTaskByID(snap.tasks, parsed.TaskID); !ok {
			return "task_id does not belong to this project"
		}
	}
	if parsed.ActionType == "MODIFY_DEPENDENCY_GRAPH" {
		return validateProposalDep(snap, parsed.PredID, parsed.SuccID)
	}
	if parsed.RiskID != "" && !riskBelongsToProject(snap.allRisks, parsed.RiskID) {
		return "risk_id does not belong to this project"
	}
	return ""
}

func riskBelongsToProject(risks []domain.Risk, riskID string) bool {
	for _, r := range risks {
		if r.ID == riskID {
			return true
		}
	}
	return false
}

func validateModeActionMatch(mode, action string) string {
	allowed, known := modeActionRules[mode]
	if !known || allowed[action] {
		return ""
	}
	return "action_type incompatible with mode=" + mode
}

func validateProposalDep(snap govProjectSnapshot, predID, succID string) string {
	if _, ok := findTaskByID(snap.tasks, predID); !ok {
		return "pred_id does not belong to this project"
	}
	if _, ok := findTaskByID(snap.tasks, succID); !ok {
		return "succ_id does not belong to this project"
	}
	candidate := append(append([]domain.Dependency(nil), snap.deps...), domain.Dependency{ProjectID: snap.project.ID, PredID: predID, SuccID: succID})
	if err := domain.ValidateDAG(snap.project.ID, snap.tasks, candidate); err != nil {
		return err.Error()
	}
	return ""
}
