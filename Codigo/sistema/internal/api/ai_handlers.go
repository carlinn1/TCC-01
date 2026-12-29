package api

import (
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
)

type aiAnalyzeReq struct {
	Mode     string `json:"mode"` // "summary" | "draft_risk" | "what_if"
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

func (s *Server) handleAIModels(w http.ResponseWriter, r *http.Request) {
	if !s.isProjectMember(r, r.PathValue("projectID")) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	defaultLabel := "IA simulada"
	defaultMode := "stub"
	if _, ok := s.llmClient.(*llm.GeminiClient); ok {
		defaultLabel = "Gemini 2.5 Flash"
		defaultMode = "live"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"default_label": defaultLabel,
		"mode":          defaultMode,
		"providers":     s.llmCatalog.Options(),
	})
}

func (s *Server) handleAIAnalyze(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	var req aiAnalyzeReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid ai analyze payload")
		return
	}
	if req.Mode != "summary" && req.Mode != "draft_risk" && req.Mode != "what_if" {
		writeErr(w, http.StatusBadRequest, "invalid ai analysis mode")
		return
	}
	client := s.llmClient
	if req.Provider != "" || req.Model != "" {
		var err error
		client, err = s.llmCatalog.Client(req.Provider, req.Model)
		if err != nil {
			status := http.StatusBadRequest
			if err == llm.ErrMissingProviderKey || err == llm.ErrUnavailableModel {
				status = http.StatusServiceUnavailable
			}
			writeErr(w, status, err.Error())
			return
		}
	}
	if !s.aiLimiter.Allow(projectID) {
		writeErr(w, http.StatusTooManyRequests, "AI rate limit exceeded (max 6 calls/min per project)")
		return
	}
	if req.Mode == "summary" {
		s.handleAITacticalSummary(w, r, client)
		return
	}
	prompt := s.buildSanitizedAllowlistPrompt(projectID, req.Mode)
	sysPrompt := `Return ONLY a single raw JSON object (no markdown, no code fences, no extra keys) matching: {"action_type":"GENERATE_STATUS_SUMMARY","summary_text":"<concise Portuguese tactical analysis <= 240 chars>"}. Allowed action_type values: GENERATE_STATUS_SUMMARY (for mode=summary), CREATE_DRAFT_RISK (for mode=draft_risk), UPDATE_TASK_ESTIMATES (for mode=what_if).`
	rawResp, err := client.GenerateJSON(r.Context(), sysPrompt, prompt)
	if err != nil {
		writeAIProviderError(w, err)
		return
	}
	decision := governance.ClassifyProposal([]byte(rawResp), governance.EvalContext{})
	var parsed governance.ProposalPayload
	_ = json.Unmarshal([]byte(rawResp), &parsed)
	claims, _ := auth.ClaimsFromContext(r.Context())

	if decision.Status != "REJECTED" {
		nowStr := time.Now().UTC().Format(time.RFC3339)
		if req.Mode == "what_if" {
			prop := AIProposalRecord{
				ID:                     newUUIDv4(),
				ProjectID:              projectID,
				ActionType:             "UPDATE_TASK_ESTIMATES",
				Category:               2,
				BaseStateVersion:       1,
				Summary:                governance.SanitizeSummary(parsed.SummaryText),
				RawRationaleUnverified: parsed.SummaryText,
				Status:                 "PENDING_APPROVAL",
				CreatedAt:              nowStr,
			}
			s.store.mu.Lock()
			s.store.proposals[projectID] = append(s.store.proposals[projectID], prop)
			s.store.mu.Unlock()
			s.appendAuditEvent(projectID, claims.Sub, "AI_PROPOSAL_QUEUED", `{"mode":"what_if","category":2}`)
		} else if req.Mode == "draft_risk" {
			draft := DraftRiskRecord{
				ID:               newUUIDv4(),
				ProjectID:        projectID,
				Title:            governance.SanitizeTitle(parsed.SummaryText),
				Probability:      0.30,
				ImpactDays:       2.5,
				BaseStateVersion: 1,
				Status:           "ACTIVE",
				CreatedAt:        nowStr,
				ExpiresAt:        time.Now().UTC().Add(7 * 24 * time.Hour).Format(time.RFC3339),
			}
			s.store.mu.Lock()
			s.store.draftRisks[projectID] = append(s.store.draftRisks[projectID], draft)
			s.store.mu.Unlock()
			s.appendAuditEvent(projectID, claims.Sub, "AI_DRAFT_RISK_QUEUED", `{"mode":"draft_risk"}`)
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":                    decision.Status,
		"category":                  decision.Category,
		"audit_event":               decision.AuditEvent,
		"mutates_baseline_directly": decision.MutatesBaselineDirectly,
		"numeric_verified":          decision.NumericVerificationPassed,
		"summary_text":              parsed.SummaryText,
		"action_type":               parsed.ActionType,
		"reason":                    decision.Reason,
	})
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

func (s *Server) buildSanitizedAllowlistPrompt(projectID, mode string) string {
	s.store.mu.RLock()
	tasks := append([]domain.Task(nil), s.store.tasks[projectID]...)
	s.store.mu.RUnlock()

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
