package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/governance"
)

const summaryAction = "GENERATE_STATUS_SUMMARY"

const summarySelectionPrompt = `Você está priorizando fatos sobre o andamento de um projeto de software.
Escolha de 1 a 3 IDs distintos dos fatos fornecidos para o gestor ler primeiro.
Responda exclusivamente com um objeto JSON como {"fact_ids":["concluidas","em_andamento"]} usando os IDs disponíveis. Não escreva interpretações nem texto livre.`

type summaryFact struct {
	ID   string `json:"id"`
	Text string `json:"fato"`
}

type summaryRespInput struct {
	selected []string
	total    int
	notice   string
}

func writeSummaryResponse(w http.ResponseWriter, in summaryRespInput) {
	w.Header().Set("Content-Type", "application/json")
	writeJSON(w, http.StatusOK, map[string]any{
		"status":                    governance.DecisionAllowed,
		"category":                  1,
		"audit_event":               summaryAction,
		"action_type":               summaryAction,
		"mutates_baseline_directly": false,
		"numeric_verified":          true,
		"summary_text":              fmt.Sprintf("Tarefas registradas: %d. %s", in.total, strings.Join(in.selected, " ")),
		"notice":                    in.notice,
	})
}

func resolveSummarySelection(raw string, facts []summaryFact) ([]string, string) {
	selected, valid := selectSummaryFacts(raw, facts)
	if valid {
		return selected, ""
	}
	return []string{facts[0].Text, facts[1].Text}, "O modelo devolveu uma seleção inválida. O servidor usou os fatos padrão do projeto."
}

func (s *Server) handleAITacticalSummary(w http.ResponseWriter, r *http.Request, req aiAnalyzeReq) {
	projectID := r.PathValue("projectID")
	tasks, err := s.summaryTasks(r)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "Não foi possível consultar as tarefas do projeto.")
		return
	}
	if len(tasks) == 0 {
		writeErr(w, http.StatusUnprocessableEntity, "O projeto ainda não tem tarefas registradas para gerar um resumo verificado.")
		return
	}
	facts := taskSummaryFacts(tasks)
	input, _ := json.Marshal(facts)
	raw, err := s.aiClient.Propose(r.Context(), aiProposeReq{
		ProjectID: projectID, Provider: req.Provider, Model: req.Model,
		SystemPrompt: summarySelectionPrompt, UserPrompt: string(input),
	})
	if err != nil {
		writeAIAgentError(w, err)
		return
	}
	if rejected := s.rejectInvalidSummaryAction(w, r, raw); rejected {
		return
	}
	selected, notice := resolveSummarySelection(raw, facts)
	claims, _ := auth.ClaimsFromContext(r.Context())
	if _, err := s.appendAuditEvent(r.Context(), auditEventInput{projectID: projectID, actorID: claims.Sub, actionType: "AI_SUMMARY_GENERATED", payloadCanonical: `{"mode":"summary","category":1}`}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
	writeSummaryResponse(w, summaryRespInput{selected: selected, total: len(tasks), notice: notice})
}

func (s *Server) rejectInvalidSummaryAction(w http.ResponseWriter, r *http.Request, raw string) bool {
	projectID := r.PathValue("projectID")
	var probe struct {
		ActionType string `json:"action_type"`
	}
	if err := json.Unmarshal([]byte(raw), &probe); err != nil || probe.ActionType == "" {
		return false
	}
	snap, err := s.loadGovSnapshot(r.Context(), projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load project governance context")
		return true
	}
	evalCtx := s.buildGovernanceEvalContext(r.Context(), snap, governance.ProposalPayload{})
	dec := governance.ClassifyProposal([]byte(raw), evalCtx)
	if reason := validateModeActionMatch("summary", probe.ActionType); reason != "" {
		dec = governance.Decision{Status: governance.DecisionRejected, Category: 0, AuditEvent: "SECURITY_POLICY_VIOLATION", Reason: reason}
	}
	if dec.Status != governance.DecisionRejected && dec.Status != governance.DecisionQuotaExceeded {
		return false
	}
	claims, _ := auth.ClaimsFromContext(r.Context())
	s.auditGovernanceBlock(r.Context(), govAuditBlock{projectID: projectID, actorID: claims.Sub, mode: "summary", dec: dec})
	writeJSON(w, http.StatusOK, map[string]any{
		"status": dec.Status, "category": dec.Category, "audit_event": dec.AuditEvent,
		"mutates_baseline_directly": false, "numeric_verified": false, "reason": dec.Reason,
	})
	return true
}

func (s *Server) summaryTasks(r *http.Request) ([]domain.Task, error) {
	projectID := r.PathValue("projectID")
	if s.pg != nil {
		return s.pg.ListTasks(r.Context(), projectID)
	}
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	return append([]domain.Task(nil), s.store.tasks[projectID]...), nil
}

func taskSummaryFacts(tasks []domain.Task) []summaryFact {
	counts := make(map[domain.TaskStatus]int)
	for _, task := range tasks {
		counts[task.Status]++
	}
	return []summaryFact{
		{ID: "concluidas", Text: fmt.Sprintf("Concluídas: %d.", counts[domain.StatusDone])},
		{ID: "em_andamento", Text: fmt.Sprintf("Em andamento: %d.", counts[domain.StatusInProgress])},
		{ID: "em_revisao", Text: fmt.Sprintf("Em revisão: %d.", counts[domain.StatusInReview])},
		{ID: "a_iniciar", Text: fmt.Sprintf("A iniciar: %d.", counts[domain.StatusTodo])},
		{ID: "canceladas", Text: fmt.Sprintf("Canceladas: %d.", counts[domain.StatusCancelled])},
	}
}

func selectSummaryFacts(raw string, facts []summaryFact) ([]string, bool) {
	var selection struct {
		IDs []string `json:"fact_ids"`
	}
	if err := json.Unmarshal([]byte(raw), &selection); err != nil || len(selection.IDs) == 0 || len(selection.IDs) > 3 {
		return nil, false
	}
	available := make(map[string]string, len(facts))
	for _, fact := range facts {
		available[fact.ID] = fact.Text
	}
	result := make([]string, 0, len(selection.IDs))
	for _, id := range selection.IDs {
		text, ok := available[id]
		if !ok {
			return nil, false
		}
		result = append(result, text)
		delete(available, id)
	}
	return result, true
}
