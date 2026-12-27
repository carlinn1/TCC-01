package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/audit"
	"github.com/carlinn1/tcc-sistema/internal/auth"
)

// AIProposalRecord represents a governed Category 2 proposal awaiting human approval (RF08/RF09).
type AIProposalRecord struct {
	ID                     string  `json:"id"`
	ProjectID              string  `json:"project_id"`
	ActionType             string  `json:"action_type"`
	Category               int     `json:"category"`
	BaseStateVersion       int64   `json:"base_state_version"`
	Summary                string  `json:"summary"`
	RawRationaleUnverified string  `json:"raw_rationale_unverified"`
	DeltaP50               float64 `json:"delta_p50"`
	DeltaP85               float64 `json:"delta_p85"`
	DeltaP95               float64 `json:"delta_p95"`
	Status                 string  `json:"status"`
	CreatedAt              string  `json:"created_at"`
}

// DraftRiskRecord represents a quarantined AI-suggested risk (weight 0 in Monte Carlo until promoted).
type DraftRiskRecord struct {
	ID               string  `json:"id"`
	ProjectID        string  `json:"project_id"`
	Title            string  `json:"title"`
	Probability      float64 `json:"probability"`
	ImpactDays       float64 `json:"impact_days"`
	BaseStateVersion int64   `json:"base_state_version"`
	Status           string  `json:"status"`
	CreatedAt        string  `json:"created_at"`
	ExpiresAt        string  `json:"expires_at"`
}

func (s *Server) appendAuditEvent(projectID, actorID, actionType, payloadCanonical string) audit.LogEntry {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	logs := s.store.auditLogs[projectID]
	prevHash := "0000000000000000000000000000000000000000000000000000000000000000"
	seq := int64(1)
	if len(logs) > 0 {
		last := logs[len(logs)-1]
		prevHash = last.Hash
		seq = last.Seq + 1
	}
	entry := audit.LogEntry{
		ProjectID:        projectID,
		Seq:              seq,
		Timestamp:        time.Now().UTC(),
		ActorID:          actorID,
		ActionType:       actionType,
		PayloadCanonical: payloadCanonical,
		PrevHash:         prevHash,
	}
	entry.Hash = audit.ComputeEntryHash(entry)
	s.store.auditLogs[projectID] = append(logs, entry)
	if s.pg != nil {
		_ = s.pg.InsertAuditLog(context.Background(), projectID, actorID, actionType, payloadCanonical)
	}
	return entry
}

func (s *Server) handleListProposals(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	s.store.mu.RLock()
	out := append([]AIProposalRecord(nil), s.store.proposals[projectID]...)
	s.store.mu.RUnlock()
	if out == nil {
		out = []AIProposalRecord{}
	}
	writeJSON(w, http.StatusOK, out)
}

type decideProposalReq struct {
	Decision      string `json:"decision"`
	Justification string `json:"justification"`
}

func (s *Server) handleDecideProposal(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	proposalID := r.PathValue("proposalID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	role, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub)
	if err != nil || role != auth.RoleManager {
		writeErr(w, http.StatusForbidden, "manager role on this project is required")
		return
	}
	var req decideProposalReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid decision payload")
		return
	}
	decision := strings.ToUpper(strings.TrimSpace(req.Decision))
	if decision != "APPROVED" && decision != "REJECTED" {
		writeErr(w, http.StatusBadRequest, "decision must be APPROVED or REJECTED")
		return
	}

	s.store.mu.Lock()
	list := s.store.proposals[projectID]
	foundIdx := -1
	for i := range list {
		if list[i].ID == proposalID {
			foundIdx = i
			break
		}
	}
	if foundIdx < 0 {
		s.store.mu.Unlock()
		writeErr(w, http.StatusNotFound, "proposal not found")
		return
	}
	list[foundIdx].Status = decision
	updated := list[foundIdx]
	s.store.proposals[projectID] = list
	s.store.mu.Unlock()

	entry := s.appendAuditEvent(
		projectID,
		claims.Sub,
		"PROPOSAL_"+decision,
		fmt.Sprintf(`{"proposal_id":"%s","decision":"%s"}`, proposalID, decision),
	)
	writeJSON(w, http.StatusOK, map[string]any{"proposal": updated, "audit_entry": entry})
}

func (s *Server) handleListDraftRisks(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	s.store.mu.RLock()
	out := append([]DraftRiskRecord(nil), s.store.draftRisks[projectID]...)
	s.store.mu.RUnlock()
	if out == nil {
		out = []DraftRiskRecord{}
	}
	writeJSON(w, http.StatusOK, out)
}

type decideDraftReq struct {
	Decision string `json:"decision"`
}

func (s *Server) handleDecideDraftRisk(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	draftID := r.PathValue("draftID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	role, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub)
	if err != nil || role != auth.RoleManager {
		writeErr(w, http.StatusForbidden, "manager role on this project is required")
		return
	}
	var req decideDraftReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid draft decision payload")
		return
	}
	decision := strings.ToUpper(strings.TrimSpace(req.Decision))
	if decision != "PROMOTED" && decision != "REJECTED" {
		writeErr(w, http.StatusBadRequest, "decision must be PROMOTED or REJECTED")
		return
	}

	s.store.mu.Lock()
	list := s.store.draftRisks[projectID]
	foundIdx := -1
	for i := range list {
		if list[i].ID == draftID {
			foundIdx = i
			break
		}
	}
	if foundIdx < 0 {
		s.store.mu.Unlock()
		writeErr(w, http.StatusNotFound, "draft risk not found")
		return
	}
	list[foundIdx].Status = decision
	updated := list[foundIdx]
	s.store.draftRisks[projectID] = list
	s.store.mu.Unlock()

	entry := s.appendAuditEvent(
		projectID,
		claims.Sub,
		"DRAFT_RISK_"+decision,
		fmt.Sprintf(`{"draft_id":"%s","decision":"%s"}`, draftID, decision),
	)
	writeJSON(w, http.StatusOK, map[string]any{"draft_risk": updated, "audit_entry": entry})
}
