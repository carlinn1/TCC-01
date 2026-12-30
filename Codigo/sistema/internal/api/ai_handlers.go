package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/governance"
	"github.com/carlinn1/tcc-sistema/internal/llm"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

type aiAnalyzeReq struct {
	Mode     string `json:"mode"` // "summary" | "draft_risk" | "what_if"
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

type aiPersistInput struct {
	projectID string
	actorID   string
	mode      string
	parsed    governance.ProposalPayload
	decision  governance.Decision
	tasks     []domain.Task
}

func (s *Server) handleAIModels(w http.ResponseWriter, r *http.Request) {
	if !s.isProjectMember(r, r.PathValue("projectID")) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	defaultLabel, defaultMode := "IA simulada", "stub"
	if _, ok := s.llmClient.(*llm.GeminiClient); ok {
		defaultLabel, defaultMode = "Gemini 2.5 Flash", "live"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"default_label": defaultLabel,
		"mode":          defaultMode,
		"providers":     s.llmCatalog.Options(),
	})
}

func (s *Server) resolveAIRequestClient(req aiAnalyzeReq) (llm.Client, int, string) {
	if req.Provider == "" && req.Model == "" {
		return s.llmClient, 0, ""
	}
	client, err := s.llmCatalog.Client(req.Provider, req.Model)
	if err == nil {
		return client, 0, ""
	}
	status := http.StatusBadRequest
	if err == llm.ErrMissingProviderKey || err == llm.ErrUnavailableModel {
		status = http.StatusServiceUnavailable
	}
	return nil, status, err.Error()
}

func (s *Server) parseAIAnalyzeRequest(w http.ResponseWriter, r *http.Request) (aiAnalyzeReq, llm.Client, bool) {
	var req aiAnalyzeReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid ai analyze payload")
		return req, nil, false
	}
	if req.Mode != "summary" && req.Mode != "draft_risk" && req.Mode != "what_if" {
		writeErr(w, http.StatusBadRequest, "invalid ai analysis mode")
		return req, nil, false
	}
	client, status, msg := s.resolveAIRequestClient(req)
	if status != 0 {
		writeErr(w, status, msg)
		return req, nil, false
	}
	return req, client, true
}

type governedAIRunInput struct {
	req    aiAnalyzeReq
	client llm.Client
}

func (s *Server) handleAIAnalyze(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	req, client, ok := s.parseAIAnalyzeRequest(w, r)
	if !ok {
		return
	}
	if !s.aiLimiter.Allow(projectID) {
		writeErr(w, http.StatusTooManyRequests, "AI rate limit exceeded (max 6 calls/min per project)")
		return
	}
	if req.Mode == "summary" {
		s.handleAITacticalSummary(w, r, client)
		return
	}
	s.runGovernedAIAnalysis(w, r, governedAIRunInput{req: req, client: client})
}

func (s *Server) runGovernedAIAnalysis(w http.ResponseWriter, r *http.Request, run governedAIRunInput) {
	projectID := r.PathValue("projectID")
	tasks, err := s.summaryTasks(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load project tasks")
		return
	}
	sysPrompt := `Return ONLY a single raw JSON object (no markdown, no code fences, no extra keys) matching: {"action_type":"GENERATE_STATUS_SUMMARY","summary_text":"<concise Portuguese tactical analysis <= 240 chars>"}. Allowed action_type values: GENERATE_STATUS_SUMMARY (for mode=summary), CREATE_DRAFT_RISK (for mode=draft_risk), UPDATE_TASK_ESTIMATES (for mode=what_if).`
	rawResp, err := run.client.GenerateJSON(r.Context(), sysPrompt, formatAllowlistPrompt(run.req.Mode, tasks))
	if err != nil {
		writeAIProviderError(w, err)
		return
	}
	decision := governance.ClassifyProposal([]byte(rawResp), governance.EvalContext{})
	var parsed governance.ProposalPayload
	_ = json.Unmarshal([]byte(rawResp), &parsed)
	claims, _ := auth.ClaimsFromContext(r.Context())
	if decision.Status != "REJECTED" {
		in := aiPersistInput{projectID: projectID, actorID: claims.Sub, mode: run.req.Mode, parsed: parsed, decision: decision, tasks: tasks}
		if code, msg := s.persistAIAnalysisOutput(r.Context(), in); code != 0 {
			writeErr(w, code, msg)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": decision.Status, "category": decision.Category, "audit_event": decision.AuditEvent,
		"mutates_baseline_directly": decision.MutatesBaselineDirectly, "numeric_verified": decision.NumericVerificationPassed,
		"summary_text": parsed.SummaryText, "action_type": parsed.ActionType, "reason": decision.Reason,
	})
}

func (s *Server) currentProjectStateVersion(ctx context.Context, projectID string) (int64, error) {
	if s.pg != nil {
		pg, ok := s.pg.(projectByIDPersister)
		if !ok {
			return 0, errors.New("project lookup persistence unavailable")
		}
		p, err := pg.GetProject(ctx, projectID)
		if err != nil {
			return 0, err
		}
		return max(p.StateVersion, 1), nil
	}
	s.store.mu.RLock()
	p, ok := s.store.projects[projectID]
	s.store.mu.RUnlock()
	if ok && p.StateVersion >= 1 {
		return p.StateVersion, nil
	}
	return 1, nil
}

func (s *Server) persistAIAnalysisOutput(ctx context.Context, in aiPersistInput) (int, string) {
	stateVersion, err := s.currentProjectStateVersion(ctx, in.projectID)
	if err != nil {
		return http.StatusInternalServerError, "failed to load project state version"
	}
	if in.mode == "what_if" {
		return s.persistWhatIfProposal(ctx, in, stateVersion)
	}
	if in.mode == "draft_risk" {
		return s.persistAIDraftRisk(ctx, in, stateVersion)
	}
	return 0, ""
}

type aiPGInsertInput struct {
	base         aiPersistInput
	stateVersion int64
	text         string
}

func (s *Server) persistWhatIfProposal(ctx context.Context, in aiPersistInput, stateVersion int64) (int, string) {
	summary := governance.SanitizeSummary(in.parsed.SummaryText)
	if s.pg != nil {
		if code, msg := s.insertWhatIfProposalPG(ctx, aiPGInsertInput{base: in, stateVersion: stateVersion, text: summary}); code != 0 {
			return code, msg
		}
	} else {
		prop := AIProposalRecord{
			ID: newUUIDv4(), ProjectID: in.projectID, ActionType: "UPDATE_TASK_ESTIMATES",
			Category: 2, BaseStateVersion: stateVersion, Summary: summary,
			RawRationaleUnverified: in.parsed.SummaryText, Status: "PENDING_APPROVAL",
			CreatedAt: time.Now().UTC().Format(time.RFC3339),
		}
		s.store.mu.Lock()
		s.store.proposals[in.projectID] = append(s.store.proposals[in.projectID], prop)
		s.store.mu.Unlock()
	}
	if _, err := s.appendAuditEvent(ctx, auditEventInput{projectID: in.projectID, actorID: in.actorID, actionType: "AI_PROPOSAL_QUEUED", payloadCanonical: `{"mode":"what_if","category":2}`}); err != nil {
		return http.StatusInternalServerError, "failed to append audit log"
	}
	return 0, ""
}

func (s *Server) insertWhatIfProposalPG(ctx context.Context, in aiPGInsertInput) (int, string) {
	gp, ok := s.pg.(governancePersister)
	if !ok {
		return http.StatusInternalServerError, "governance persistence unavailable"
	}
	scenarioID, err := gp.LatestBaselineScenarioID(ctx, in.base.projectID)
	if errors.Is(err, sql.ErrNoRows) {
		return http.StatusUnprocessableEntity, "Execute uma simulação baseline antes de gerar propostas what-if."
	}
	if err != nil {
		return http.StatusInternalServerError, "failed to resolve baseline scenario"
	}
	rec := storage.AIProposalStorageRecord{
		ID: newUUIDv4(), ProjectID: in.base.projectID, ScenarioID: scenarioID,
		ActionType: "UPDATE_TASK_ESTIMATES", Category: 2, BaseStateVersion: in.stateVersion,
		ProposedDiff: marshalCanonicalMeta(proposalDiffPayload{Summary: in.text}),
		RawRationaleUnverified: in.base.parsed.SummaryText, VerifierPassed: in.base.decision.NumericVerificationPassed, Status: "PENDING_APPROVAL",
	}
	if _, err := gp.InsertAIProposal(ctx, rec); err != nil {
		return http.StatusInternalServerError, "failed to persist AI proposal"
	}
	return 0, ""
}

func (s *Server) persistAIDraftRisk(ctx context.Context, in aiPersistInput, stateVersion int64) (int, string) {
	desc := domain.TruncateCodepoints(governance.SanitizeSummary(in.parsed.SummaryText), 280)
	if s.pg != nil {
		if code, msg := s.insertDraftRiskPG(ctx, aiPGInsertInput{base: in, stateVersion: stateVersion, text: desc}); code != 0 {
			return code, msg
		}
	} else {
		now := time.Now().UTC()
		draft := DraftRiskRecord{
			ID: newUUIDv4(), ProjectID: in.projectID, Title: governance.SanitizeTitle(in.parsed.SummaryText),
			Probability: 0.30, ImpactDays: 2.5, BaseStateVersion: stateVersion,
			Status: "DRAFT", CreatedAt: now.Format(time.RFC3339), ExpiresAt: now.Add(7 * 24 * time.Hour).Format(time.RFC3339),
		}
		s.store.mu.Lock()
		s.store.draftRisks[in.projectID] = append(s.store.draftRisks[in.projectID], draft)
		s.store.mu.Unlock()
	}
	if _, err := s.appendAuditEvent(ctx, auditEventInput{projectID: in.projectID, actorID: in.actorID, actionType: "AI_DRAFT_RISK_QUEUED", payloadCanonical: `{"mode":"draft_risk"}`}); err != nil {
		return http.StatusInternalServerError, "failed to append audit log"
	}
	return 0, ""
}

func (s *Server) insertDraftRiskPG(ctx context.Context, in aiPGInsertInput) (int, string) {
	gp, ok := s.pg.(governancePersister)
	if !ok {
		return http.StatusInternalServerError, "governance persistence unavailable"
	}
	if len(in.base.tasks) == 0 {
		return http.StatusUnprocessableEntity, "Cadastre ou sincronize ao menos uma tarefa antes de criar rascunhos de risco."
	}
	_, err := gp.InsertDraftRisk(ctx, storage.DraftRiskStorageRecord{
		ID: newUUIDv4(), ProjectID: in.base.projectID, TaskID: in.base.tasks[0].ID,
		BaseStateVersion: in.stateVersion, DescriptionPlain: in.text, ProbP: 0.30, ImpactDays: 2.5, Status: "DRAFT",
	})
	if err != nil {
		return http.StatusInternalServerError, "failed to persist draft risk"
	}
	return 0, ""
}

func writeAIProviderError(w http.ResponseWriter, err error) {
	status := http.StatusBadGateway
	message := "O provedor devolveu uma resposta incompleta ou inválida."
	var upstream *llm.UpstreamError
	var networkError net.Error
	switch {
	case errors.As(err, &upstream):
		status, message = aiUpstreamFailure(upstream.Status)
	case errors.As(err, &networkError) && networkError.Timeout():
		status = http.StatusGatewayTimeout
		message = "O modelo excedeu o tempo de resposta. Tente novamente ou selecione um modelo mais rápido."
	}
	writeErr(w, status, message)
}

func aiUpstreamFailure(status int) (int, string) {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return http.StatusBadGateway, "O provedor recusou a credencial ou o acesso a esse modelo."
	case http.StatusPaymentRequired:
		return http.StatusBadGateway, "O provedor informou saldo insuficiente ou limite de crédito atingido."
	case http.StatusNotFound:
		return http.StatusServiceUnavailable, "O provedor não encontrou um endpoint disponível para este modelo e esta conta."
	case http.StatusTooManyRequests:
		return http.StatusTooManyRequests, "O provedor atingiu o limite de uso deste modelo. Aguarde ou selecione outro modelo."
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return http.StatusGatewayTimeout, "O modelo excedeu o tempo de resposta no provedor."
	case http.StatusServiceUnavailable:
		return http.StatusServiceUnavailable, "O modelo está temporariamente indisponível no provedor."
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return http.StatusBadGateway, "O provedor recusou o formato ou os parâmetros desta requisição."
	default:
		return http.StatusBadGateway, "O provedor não conseguiu concluir a geração."
	}
}

func formatAllowlistPrompt(mode string, tasks []domain.Task) string {
	var b strings.Builder
	b.WriteString("mode=" + mode + "\n")
	for _, t := range tasks {
		b.WriteString(t.ExternalKey + ": " + governance.SanitizeTitle(t.TitleSanitized) + "\n")
	}
	return b.String()
}

func defaultStubLLM() llm.Client {
	return llm.StubClient{
		Response: `{"action_type":"GENERATE_STATUS_SUMMARY","summary_text":"Cronograma monitorado sob governança fail-closed. Nenhuma mutação direta aplicada."}`,
	}
}
