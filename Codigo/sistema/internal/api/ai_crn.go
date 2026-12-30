package api

import (
	"context"
	"fmt"
	"net/http"

	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/governance"
	"github.com/carlinn1/tcc-sistema/internal/simulation"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

type govProjectSnapshot struct {
	project  domain.Project
	tasks    []domain.Task
	deps     []domain.Dependency
	risks    []domain.Risk
	allRisks []domain.Risk
	baseline storage.BaselineScenarioRecord
	hasBase  bool
}

func (s *Server) loadGovSnapshot(ctx context.Context, projectID string) (govProjectSnapshot, error) {
	snap := govProjectSnapshot{project: domain.Project{ID: projectID, StateVersion: 1, BaselineVersion: 1, Lambda: domain.DefaultLambda}}
	if s.pg == nil {
		return s.loadGovSnapshotMemory(projectID), nil
	}
	if pPers, ok := s.pg.(projectByIDPersister); ok {
		p, err := pPers.GetProject(ctx, projectID)
		if err != nil {
			return snap, err
		}
		snap.project = p
	}
	var err error
	if snap.tasks, err = s.pg.ListTasks(ctx, projectID); err != nil {
		return snap, err
	}
	if snap.deps, err = s.pg.ListDependencies(ctx, projectID); err != nil {
		return snap, err
	}
	if err := s.loadGovRisksAndBaseline(ctx, projectID, &snap); err != nil {
		return snap, err
	}
	return snap, nil
}

func buildMemoryBaselineRecord(projectID string, pStateVer int64, last SimulationHistoryEntry) storage.BaselineScenarioRecord {
	seed := last.Seed
	if seed <= 0 {
		seed = int64(simulation.DefaultSeed)
	}
	iters := last.Iterations
	if iters <= 0 {
		iters = simulation.DefaultIterations
	}
	baseVer := last.BaseStateVersion
	if baseVer <= 0 {
		baseVer = pStateVer
	}
	return storage.BaselineScenarioRecord{
		SimulationHistoryRow: storage.SimulationHistoryRow{
			ID: "mem-base", ProjectID: projectID, TargetDays: last.TargetDays,
			BaseStateVersion: baseVer, ScenarioMetrics: last.ScenarioMetrics,
		},
		Seed: seed, Iterations: iters, BaseStateVersion: baseVer,
		CorrelationRho: last.CorrelationRho, ProbTarget: last.ProbTarget, MeanF: last.MeanF,
	}
}

func (s *Server) loadGovSnapshotMemory(projectID string) govProjectSnapshot {
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	p, ok := s.store.projects[projectID]
	if !ok {
		p = domain.Project{ID: projectID, StateVersion: 1, BaselineVersion: 1, Lambda: domain.DefaultLambda}
	}
	snap := govProjectSnapshot{
		project:  p,
		tasks:    append([]domain.Task(nil), s.store.tasks[projectID]...),
		deps:     append([]domain.Dependency(nil), s.store.deps[projectID]...),
		risks:    filterActiveRisks(s.store.risks[projectID]),
		allRisks: append([]domain.Risk(nil), s.store.risks[projectID]...),
	}
	if hist := s.store.simHistory[projectID]; len(hist) > 0 {
		snap.hasBase = true
		snap.baseline = buildMemoryBaselineRecord(projectID, p.StateVersion, hist[len(hist)-1])
	}
	return snap
}

func (s *Server) buildGovernanceEvalContext(ctx context.Context, snap govProjectSnapshot, parsed governance.ProposalPayload) governance.EvalContext {
	ev := governance.EvalContext{
		ActiveDraftRisks: s.countActiveDrafts(ctx, snap.project.ID, snap.project.StateVersion),
		ReferenceMetrics: buildReferenceMetrics(snap),
	}
	if snap.hasBase {
		ev.CurrentP85 = snap.baseline.P85
	}
	if parsed.TaskID != "" {
		if t, ok := findTaskByID(snap.tasks, parsed.TaskID); ok {
			ev.CurrentTO, ev.CurrentTM, ev.CurrentTP = t.TO, t.TM, t.TP
		}
		ev.HasEmpiricalEvent = s.hasRecentEmpirical(ctx, snap.project.ID, parsed.TaskID)
	}
	return ev
}

func buildReferenceMetrics(snap govProjectSnapshot) map[string]float64 {
	refs := make(map[string]float64)
	if !snap.hasBase {
		return refs
	}
	refs["t_cpm"] = snap.baseline.TCPM
	refs["mean_f"] = snap.baseline.MeanF
	refs["p50"] = snap.baseline.P50
	refs["p85"] = snap.baseline.P85
	refs["p95"] = snap.baseline.P95
	refs["target_days"] = snap.baseline.TargetDays
	for id, ci := range snap.baseline.CritIndices {
		refs["ic_"+id] = ci
	}
	return refs
}

func findTaskByID(tasks []domain.Task, id string) (domain.Task, bool) {
	for _, t := range tasks {
		if t.ID == id {
			return t, true
		}
	}
	return domain.Task{}, false
}

func baseSimConfig(snap govProjectSnapshot) simulation.Config {
	seed, iters, rho := simulation.DefaultSeed, simulation.DefaultIterations, 0.0
	if snap.hasBase {
		if snap.baseline.Seed > 0 {
			seed = uint64(snap.baseline.Seed)
		}
		if snap.baseline.Iterations > 0 {
			iters = snap.baseline.Iterations
		}
		rho = snap.baseline.CorrelationRho
	}
	return simulation.Config{
		ProjectID: snap.project.ID, Tasks: snap.tasks, Deps: snap.deps, Risks: snap.risks,
		Lambda: snap.project.Lambda, TargetDays: snap.project.TargetDays,
		CorrelationRho: rho, Seed: seed, Iterations: iters, Workers: 4,
	}
}

func applyProposalToAltConfig(base simulation.Config, allRisks []domain.Risk, p governance.ProposalPayload) (simulation.Config, []ProposalDiffRow, error) {
	alt := base
	alt.Tasks = append([]domain.Task(nil), base.Tasks...)
	alt.Deps = append([]domain.Dependency(nil), base.Deps...)
	alt.Risks = append([]domain.Risk(nil), base.Risks...)
	switch p.ActionType {
	case "UPDATE_TASK_ESTIMATES":
		return applyEstimateAlt(alt, p)
	case "MODIFY_DEPENDENCY_GRAPH":
		alt.Deps = append(alt.Deps, domain.Dependency{ProjectID: alt.ProjectID, PredID: p.PredID, SuccID: p.SuccID})
		return alt, []ProposalDiffRow{{Target: p.PredID + " → " + p.SuccID, Parameter: "Dependência FS", Before: "Ausente", After: "Adicionada"}}, nil
	case "ACTIVATE_OR_MITIGATE_RISK":
		return applyRiskAlt(alt, allRisks, p)
	default:
		return alt, []ProposalDiffRow{{Target: "Baseline", Parameter: "Versão", Before: "Atual", After: "Nova baseline"}}, nil
	}
}

func applyEstimateAlt(alt simulation.Config, p governance.ProposalPayload) (simulation.Config, []ProposalDiffRow, error) {
	for i, t := range alt.Tasks {
		if t.ID != p.TaskID {
			continue
		}
		rows := []ProposalDiffRow{
			{Target: t.ExternalKey, Parameter: "t_o / t_m / t_p", Before: fmt.Sprintf("%.2f / %.2f / %.2f", t.TO, t.TM, t.TP), After: fmt.Sprintf("%.2f / %.2f / %.2f", *p.NewTO, *p.NewTM, *p.NewTP)},
		}
		alt.Tasks[i].TO, alt.Tasks[i].TM, alt.Tasks[i].TP = *p.NewTO, *p.NewTM, *p.NewTP
		alt.Tasks[i].NeedsEstimate = false
		return alt, rows, nil
	}
	return alt, nil, fmt.Errorf("task %s not found", p.TaskID)
}

func riskStateLabel(active bool) string {
	if active {
		return "ACTIVE"
	}
	return "MITIGATED"
}

func toggleExistingRiskAlt(alt simulation.Config, riskID string, active bool) ([]ProposalDiffRow, bool) {
	for i, r := range alt.Risks {
		if r.ID == riskID {
			before := riskStateLabel(r.IsActive)
			alt.Risks[i].IsActive = active
			return []ProposalDiffRow{{Target: r.ID, Parameter: "Estado do risco", Before: before, After: riskStateLabel(active)}}, true
		}
	}
	return nil, false
}

func applyRiskAlt(alt simulation.Config, allRisks []domain.Risk, p governance.ProposalPayload) (simulation.Config, []ProposalDiffRow, error) {
	active := p.IsActive == nil || *p.IsActive
	if p.RiskID != "" {
		if rows, ok := toggleExistingRiskAlt(alt, p.RiskID, active); ok {
			return alt, rows, nil
		}
		if rows, ok := reactivateMitigatedRiskAlt(riskReactivationInput{alt: &alt, allRisks: allRisks, riskID: p.RiskID, active: active}); ok {
			return alt, rows, nil
		}
	}
	prob, impact := 0.30, 2.0
	if p.RiskProb != nil {
		prob = *p.RiskProb
	}
	if p.RiskImpact != nil {
		impact = *p.RiskImpact
	}
	alt.Risks = append(alt.Risks, domain.Risk{ID: "candidate-risk", ProjectID: alt.ProjectID, TaskID: p.TaskID, ProbP: prob, ImpactDays: impact, IsActive: active})
	return alt, []ProposalDiffRow{{Target: p.TaskID, Parameter: "Novo risco", Before: "0,00 / 0,00 d.u.", After: fmt.Sprintf("%.2f / %.2f d.u.", prob, impact)}}, nil
}

type riskReactivationInput struct {
	alt      *simulation.Config
	allRisks []domain.Risk
	riskID   string
	active   bool
}

func reactivateMitigatedRiskAlt(in riskReactivationInput) ([]ProposalDiffRow, bool) {
	for _, r := range in.allRisks {
		if r.ID == in.riskID {
			before := riskStateLabel(r.IsActive)
			r.IsActive = in.active
			in.alt.Risks = append(in.alt.Risks, r)
			return []ProposalDiffRow{{Target: r.ID, Parameter: "Estado do risco", Before: before, After: riskStateLabel(in.active)}}, true
		}
	}
	return nil, false
}

func computeDraftPromotionCRN(snap govProjectSnapshot, dr storage.DraftRiskStorageRecord) (simulation.CRNDiff, []ProposalDiffRow, error) {
	baseCfg := baseSimConfig(snap)
	altCfg := baseCfg
	altCfg.Risks = append(append([]domain.Risk(nil), baseCfg.Risks...), domain.Risk{
		ID: "draft:" + dr.ID, ProjectID: snap.project.ID, TaskID: dr.TaskID,
		ProbP: dr.ProbP, ImpactDays: dr.ImpactDays, IsActive: true,
	})
	diff, err := simulation.CompareCRN(baseCfg, altCfg)
	rows := []ProposalDiffRow{
		{Target: dr.TaskID, Parameter: "Probabilidade", Before: "0,00", After: fmt.Sprintf("%.2f", dr.ProbP)},
		{Target: dr.TaskID, Parameter: "Impacto (d.u.)", Before: "0,00", After: fmt.Sprintf("%.2f", dr.ImpactDays)},
	}
	return diff, rows, err
}

func buildWhatIfDiffPayloadPure(in aiPersistInput) (proposalDiffPayload, int, string) {
	baseCfg := baseSimConfig(in.snap)
	altCfg, rows, err := applyProposalToAltConfig(baseCfg, in.snap.allRisks, in.parsed)
	if err != nil {
		return proposalDiffPayload{}, http.StatusUnprocessableEntity, err.Error()
	}
	crn, err := simulation.CompareCRN(baseCfg, altCfg)
	if err != nil {
		return proposalDiffPayload{}, http.StatusBadRequest, err.Error()
	}
	warning := ""
	if in.decision.UnverifiedShiftWarning {
		warning = "UNVERIFIED_ESTIMATE_SHIFT_WARNING"
	}
	return proposalDiffPayload{
		ApprovedProposalDiff: storage.ApprovedProposalDiff{
			TaskID: in.parsed.TaskID, NewTO: in.parsed.NewTO, NewTM: in.parsed.NewTM, NewTP: in.parsed.NewTP,
			PredID: in.parsed.PredID, SuccID: in.parsed.SuccID, RiskID: in.parsed.RiskID,
			ProbP: in.parsed.RiskProb, ImpactDays: in.parsed.RiskImpact, IsActive: in.parsed.IsActive,
		},
		Summary: governance.SanitizeSummary(in.parsed.SummaryText), Warning: warning,
		EmpiricalEvent:        in.evalCtx.HasEmpiricalEvent,
		RequiresDoubleConfirm: in.decision.RequiresDoubleConfirm || governance.CheckCumulativeDrift(crn.DeltaP85, in.evalCtx.CurrentP85),
		Diff: rows, DeltaMeanF: crn.DeltaMeanF, DeltaP50: crn.DeltaP50, DeltaP85: crn.DeltaP85, DeltaP95: crn.DeltaP95,
		DeltaCritIndices: crn.DeltaCritIndices,
	}, 0, ""
}
