package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/governance"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

const governedSystemPrompt = `Return ONLY a single raw JSON object (no markdown, no code fences, no extra keys).
Allowed action_type values:
- mode=summary: GENERATE_STATUS_SUMMARY
- mode=draft_risk: CREATE_DRAFT_RISK (optional task_id, risk_prob in [0,1], risk_impact >= 0)
- mode=what_if: UPDATE_TASK_ESTIMATES (task_id, new_t_o, new_t_m, new_t_p), MODIFY_DEPENDENCY_GRAPH (pred_id, succ_id), ACTIVATE_OR_MITIGATE_RISK (task_id, optional risk_id, risk_prob, risk_impact, is_active), UPDATE_PROJECT_BASELINE
Include summary_text (<= 240 chars, Portuguese) and optional raw_rationale_unverified.`

type aiAnalyzeReq struct {
	Mode     string `json:"mode"` // "summary" | "draft_risk" | "what_if"
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

type aiPersistInput struct {
	snap     govProjectSnapshot
	actorID  string
	mode     string
	parsed   governance.ProposalPayload
	decision governance.Decision
	evalCtx  governance.EvalContext
}

type aiEvalReq struct {
	req     aiAnalyzeReq
	snap    govProjectSnapshot
	actorID string
	rawResp string
}

type govAuditBlock struct {
	projectID string
	actorID   string
	mode      string
	dec       governance.Decision
}

type draftRiskInsertSpec struct {
	in     aiPersistInput
	taskID string
	desc   string
	prob   float64
	impact float64
}

func (s *Server) handleAIModels(w http.ResponseWriter, r *http.Request) {
	if !s.isProjectMember(r, r.PathValue("projectID")) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	catalog, err := s.aiClient.ListModels(r.Context())
	if err != nil {
		writeAIAgentError(w, err)
		return
	}
	if catalog.Providers == nil {
		catalog.Providers = []aiProviderOption{}
	}
	writeJSON(w, http.StatusOK, catalog)
}

func (s *Server) parseAIAnalyzeRequest(w http.ResponseWriter, r *http.Request) (aiAnalyzeReq, bool) {
	var req aiAnalyzeReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid ai analyze payload")
		return req, false
	}
	if req.Mode != "summary" && req.Mode != "draft_risk" && req.Mode != "what_if" {
		writeErr(w, http.StatusBadRequest, "invalid ai analysis mode")
		return req, false
	}
	return req, true
}

func (s *Server) handleAIAnalyze(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	req, ok := s.parseAIAnalyzeRequest(w, r)
	if !ok {
		return
	}
	if !s.aiLimiter.Allow(projectID) {
		writeErr(w, http.StatusTooManyRequests, "AI rate limit exceeded (max 6 calls/min per project)")
		return
	}
	if req.Mode == "summary" {
		s.handleAITacticalSummary(w, r, req)
		return
	}
	s.runGovernedAIAnalysis(w, r, req)
}

func (s *Server) runGovernedAIAnalysis(w http.ResponseWriter, r *http.Request, req aiAnalyzeReq) {
	projectID := r.PathValue("projectID")
	snap, err := s.loadGovSnapshot(r.Context(), projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load project governance context")
		return
	}
	rawResp, err := s.aiClient.Propose(r.Context(), aiProposeReq{
		ProjectID: projectID, Provider: req.Provider, Model: req.Model,
		SystemPrompt: governedSystemPrompt, UserPrompt: formatAllowlistPrompt(req.Mode, snap.tasks),
	})
	if err != nil {
		writeAIAgentError(w, err)
		return
	}
	claims, _ := auth.ClaimsFromContext(r.Context())
	s.evaluateAndRespondProposal(w, r.Context(), aiEvalReq{req: req, snap: snap, actorID: claims.Sub, rawResp: rawResp})
}

func (s *Server) evaluateAndRespondProposal(w http.ResponseWriter, ctx context.Context, ev aiEvalReq) {
	parsed, parseErr := governance.ParseStrictProposal([]byte(ev.rawResp))
	evalCtx := s.buildGovernanceEvalContext(ctx, ev.snap, parsed)
	decision := governance.ClassifyProposal([]byte(ev.rawResp), evalCtx)
	if parseErr == nil && decision.Status != governance.DecisionRejected && decision.Status != governance.DecisionQuotaExceeded {
		if msg := validateActionModeAndOwnership(ev.req.Mode, parsed, ev.snap); msg != "" {
			decision = governance.Decision{Status: governance.DecisionRejected, Category: 0, AuditEvent: "SECURITY_POLICY_VIOLATION", Reason: msg}
		}
	}
	if decision.Status == governance.DecisionRejected || decision.Status == governance.DecisionQuotaExceeded {
		s.auditGovernanceBlock(ctx, govAuditBlock{projectID: ev.snap.project.ID, actorID: ev.actorID, mode: ev.req.Mode, dec: decision})
		writeGovernanceDecision(w, decision, parsed)
		return
	}
	in := aiPersistInput{snap: ev.snap, actorID: ev.actorID, mode: ev.req.Mode, parsed: parsed, decision: decision, evalCtx: evalCtx}
	if code, msg := s.persistAIAnalysisOutput(ctx, in); code != 0 {
		writeErr(w, code, msg)
		return
	}
	writeGovernanceDecision(w, decision, parsed)
}

func (s *Server) auditGovernanceBlock(ctx context.Context, blk govAuditBlock) {
	_, _ = s.appendAuditEvent(ctx, auditEventInput{
		projectID: blk.projectID, actorID: blk.actorID, actionType: blk.dec.AuditEvent,
		payloadCanonical: marshalCanonicalMeta(map[string]string{"mode": blk.mode, "status": string(blk.dec.Status), "reason": blk.dec.Reason}),
	})
}

func writeGovernanceDecision(w http.ResponseWriter, dec governance.Decision, parsed governance.ProposalPayload) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status": dec.Status, "category": dec.Category, "audit_event": dec.AuditEvent,
		"mutates_baseline_directly": dec.MutatesBaselineDirectly, "numeric_verified": dec.NumericVerificationPassed,
		"unverified_shift_warning": dec.UnverifiedShiftWarning, "requires_double_confirm": dec.RequiresDoubleConfirm,
		"summary_text": parsed.SummaryText, "action_type": parsed.ActionType, "reason": dec.Reason,
	})
}

func (s *Server) persistAIAnalysisOutput(ctx context.Context, in aiPersistInput) (int, string) {
	if in.mode == "what_if" {
		return s.persistWhatIfProposal(ctx, in)
	}
	if in.mode == "draft_risk" {
		return s.persistAIDraftRisk(ctx, in)
	}
	return 0, ""
}

func (s *Server) buildWhatIfDiffPayload(in aiPersistInput) (proposalDiffPayload, int, string) {
	return buildWhatIfDiffPayloadPure(in)
}

func (s *Server) persistWhatIfProposal(ctx context.Context, in aiPersistInput) (int, string) {
	if s.pg != nil && !in.snap.hasBase {
		return http.StatusUnprocessableEntity, "Execute uma simulação baseline antes de gerar propostas what-if."
	}
	diff, code, msg := s.buildWhatIfDiffPayload(in)
	if code != 0 {
		return code, msg
	}
	if s.pg != nil {
		if code, msg := s.insertWhatIfProposalPG(ctx, in, diff); code != 0 {
			return code, msg
		}
	} else {
		s.storeMemoryProposal(in, diff)
	}
	if _, err := s.appendAuditEvent(ctx, auditEventInput{projectID: in.snap.project.ID, actorID: in.actorID, actionType: "AI_PROPOSAL_QUEUED", payloadCanonical: marshalCanonicalMeta(map[string]any{"action_type": in.parsed.ActionType, "category": 2})}); err != nil {
		return http.StatusInternalServerError, "failed to append audit log"
	}
	return 0, ""
}

func (s *Server) storeMemoryProposal(in aiPersistInput, diff proposalDiffPayload) {
	prop := AIProposalRecord{
		ID: newUUIDv4(), ProjectID: in.snap.project.ID, ActionType: in.parsed.ActionType,
		Category: 2, BaseStateVersion: in.snap.project.StateVersion, Summary: diff.Summary,
		Warning: diff.Warning, EmpiricalEvent: diff.EmpiricalEvent,
		RequiresDoubleConfirm: diff.RequiresDoubleConfirm, Diff: diff.Diff,
		DeltaMeanF: diff.DeltaMeanF, DeltaP50: diff.DeltaP50, DeltaP85: diff.DeltaP85,
		DeltaP95: diff.DeltaP95, DeltaCritIndices: diff.DeltaCritIndices,
		RawRationaleUnverified: in.parsed.RationaleText, Status: "PENDING_APPROVAL",
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	s.store.mu.Lock()
	s.store.proposals[in.snap.project.ID] = append(s.store.proposals[in.snap.project.ID], prop)
	s.store.mu.Unlock()
}

func (s *Server) insertWhatIfProposalPG(ctx context.Context, in aiPersistInput, diff proposalDiffPayload) (int, string) {
	gp, ok := s.govStore()
	if !ok {
		return http.StatusInternalServerError, "governance persistence unavailable"
	}
	rec := storage.AIProposalStorageRecord{
		ID: newUUIDv4(), ProjectID: in.snap.project.ID, ScenarioID: in.snap.baseline.ID,
		ActionType: in.parsed.ActionType, Category: 2, BaseStateVersion: in.snap.project.StateVersion,
		ProposedDiff: marshalCanonicalMeta(diff), RawRationaleUnverified: in.parsed.RationaleText,
		VerifierPassed: true, Status: "PENDING_APPROVAL",
	}
	if _, err := gp.InsertAIProposal(ctx, rec); err != nil {
		return http.StatusInternalServerError, "failed to persist AI proposal"
	}
	return 0, ""
}

func (s *Server) persistAIDraftRisk(ctx context.Context, in aiPersistInput) (int, string) {
	if len(in.snap.tasks) == 0 {
		return http.StatusUnprocessableEntity, "Cadastre ou sincronize ao menos uma tarefa antes de criar rascunhos de risco."
	}
	taskID := in.parsed.TaskID
	if taskID == "" {
		taskID = in.snap.tasks[0].ID
	}
	prob, impact := 0.30, 2.5
	if in.parsed.RiskProb != nil {
		prob = *in.parsed.RiskProb
	}
	if in.parsed.RiskImpact != nil {
		impact = *in.parsed.RiskImpact
	}
	spec := draftRiskInsertSpec{in: in, taskID: taskID, desc: domain.TruncateCodepoints(governance.SanitizeSummary(in.parsed.SummaryText), 280), prob: prob, impact: impact}
	if s.pg != nil {
		return s.insertDraftRiskPG(ctx, spec)
	}
	return s.insertDraftRiskMemory(ctx, spec)
}

func (s *Server) insertDraftRiskPG(ctx context.Context, sp draftRiskInsertSpec) (int, string) {
	gp, ok := s.govStore()
	if !ok {
		return http.StatusInternalServerError, "governance persistence unavailable"
	}
	_, err := gp.InsertDraftRiskWithQuota(ctx, storage.DraftRiskStorageRecord{
		ID: newUUIDv4(), ProjectID: sp.in.snap.project.ID, TaskID: sp.taskID,
		BaseStateVersion: sp.in.snap.project.StateVersion, DescriptionPlain: sp.desc,
		ProbP: sp.prob, ImpactDays: sp.impact, Status: "DRAFT",
	}, governance.MaxDraftRisksPerVersion)
	if errors.Is(err, storage.ErrDraftQuotaExceeded) {
		s.auditGovernanceBlock(ctx, govAuditBlock{projectID: sp.in.snap.project.ID, actorID: sp.in.actorID, mode: sp.in.mode, dec: governance.Decision{Status: governance.DecisionQuotaExceeded, AuditEvent: "QUOTA_EXCEEDED", Reason: err.Error()}})
		return http.StatusTooManyRequests, "Cota de 3 rascunhos de risco ativos por versão atingida."
	}
	if err != nil {
		return http.StatusInternalServerError, "failed to persist draft risk"
	}
	if _, err := s.appendAuditEvent(ctx, auditEventInput{projectID: sp.in.snap.project.ID, actorID: sp.in.actorID, actionType: "AI_DRAFT_RISK_QUEUED", payloadCanonical: `{"mode":"draft_risk"}`}); err != nil {
		return http.StatusInternalServerError, "failed to append audit log"
	}
	return 0, ""
}

func (s *Server) insertDraftRiskMemory(ctx context.Context, sp draftRiskInsertSpec) (int, string) {
	now := time.Now().UTC()
	draft := DraftRiskRecord{
		ID: newUUIDv4(), ProjectID: sp.in.snap.project.ID, TaskID: sp.taskID, Title: sp.desc,
		Probability: sp.prob, ImpactDays: sp.impact, BaseStateVersion: sp.in.snap.project.StateVersion,
		Status: "DRAFT", CreatedAt: now.Format(time.RFC3339), ExpiresAt: now.Add(storage.DraftMaxAge).Format(time.RFC3339),
	}
	s.store.mu.Lock()
	active := 0
	for _, d := range s.store.draftRisks[sp.in.snap.project.ID] {
		if d.Status == "DRAFT" && d.BaseStateVersion == draft.BaseStateVersion {
			active++
		}
	}
	if active >= governance.MaxDraftRisksPerVersion {
		s.store.mu.Unlock()
		s.auditGovernanceBlock(ctx, govAuditBlock{projectID: sp.in.snap.project.ID, actorID: sp.in.actorID, mode: sp.in.mode, dec: governance.Decision{Status: governance.DecisionQuotaExceeded, AuditEvent: "QUOTA_EXCEEDED", Reason: storage.ErrDraftQuotaExceeded.Error()}})
		return http.StatusTooManyRequests, "Cota de 3 rascunhos de risco ativos por versão atingida."
	}
	s.store.draftRisks[sp.in.snap.project.ID] = append(s.store.draftRisks[sp.in.snap.project.ID], draft)
	s.store.mu.Unlock()
	if _, err := s.appendAuditEvent(ctx, auditEventInput{projectID: sp.in.snap.project.ID, actorID: sp.in.actorID, actionType: "AI_DRAFT_RISK_QUEUED", payloadCanonical: `{"mode":"draft_risk"}`}); err != nil {
		return http.StatusInternalServerError, "failed to append audit log"
	}
	return 0, ""
}

func formatAllowlistPrompt(mode string, tasks []domain.Task) string {
	var b strings.Builder
	b.WriteString("mode=" + mode + "\n")
	for _, t := range tasks {
		b.WriteString(t.ID + " " + t.ExternalKey + ": " + governance.SanitizeTitle(t.TitleSanitized) + "\n")
	}
	return b.String()
}
