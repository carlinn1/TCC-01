package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/governance"
	"github.com/carlinn1/tcc-sistema/internal/llm"
)

type aiAnalyzeReq struct {
	Mode string `json:"mode"` // "summary" | "draft_risk" | "what_if"
}

func (s *Server) handleAIAnalyze(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	if !s.aiLimiter.Allow(projectID) {
		writeErr(w, http.StatusTooManyRequests, "AI rate limit exceeded (max 6 calls/min per project)")
		return
	}
	var req aiAnalyzeReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid ai analyze payload")
		return
	}
	prompt := s.buildSanitizedAllowlistPrompt(projectID, req.Mode)
	rawResp, err := s.llmClient.GenerateJSON(r.Context(), "Return strict JSON matching the static governance catalog.", prompt)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "llm upstream unavailable")
		return
	}
	decision := governance.ClassifyProposal([]byte(rawResp), governance.EvalContext{})
	var parsed governance.ProposalPayload
	_ = json.Unmarshal([]byte(rawResp), &parsed)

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
