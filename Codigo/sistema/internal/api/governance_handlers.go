package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/governance"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

type proposalDecisionCtx struct {
	projectID      string
	proposalID     string
	actorID        string
	currentVersion int64
	meta           string
	req            decideProposalReq
}

func (s *Server) requireManagerDecision(w http.ResponseWriter, r *http.Request) (string, auth.Claims, bool) {
	projectID := r.PathValue("projectID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	role, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub)
	if err != nil || role != auth.RoleManager {
		writeErr(w, http.StatusForbidden, "manager role on this project is required")
		return "", auth.Claims{}, false
	}
	return projectID, claims, true
}

func (s *Server) govStore() (governancePersister, bool) {
	gp, ok := s.pg.(governancePersister)
	return gp, ok
}

func (s *Server) handleListProposals(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	s.expireGovernanceLazy(r.Context(), projectID)
	if s.pg == nil {
		s.store.mu.RLock()
		out := append([]AIProposalRecord(nil), s.store.proposals[projectID]...)
		s.store.mu.RUnlock()
		writeJSON(w, http.StatusOK, nonNilSlice(out))
		return
	}
	gp, ok := s.govStore()
	if !ok {
		writeErr(w, http.StatusInternalServerError, "governance persistence unavailable")
		return
	}
	rows, err := gp.ListAIProposals(r.Context(), projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load proposals")
		return
	}
	out := make([]AIProposalRecord, 0, len(rows))
	for _, row := range rows {
		out = append(out, mapPGProposalToAPI(row))
	}
	writeJSON(w, http.StatusOK, out)
}

type decideProposalReq struct {
	Decision      string `json:"decision"`
	Confirmed     bool   `json:"confirmed"`
	Justification string `json:"justification"`
}

func validateProposalDoubleConfirm(prop AIProposalRecord, currentP85 float64, req decideProposalReq) string {
	needs := prop.RequiresDoubleConfirm ||
		prop.ActionType == "UPDATE_PROJECT_BASELINE" ||
		prop.Warning != "" ||
		governance.CheckCumulativeDrift(prop.DeltaP85, currentP85)
	if !needs {
		return ""
	}
	if !req.Confirmed {
		return "Dupla confirmação obrigatória para aprovar esta proposta."
	}
	if len(strings.TrimSpace(req.Justification)) < 10 {
		return "Informe uma justificativa com pelo menos 10 caracteres."
	}
	return ""
}

func (s *Server) handleDecideProposal(w http.ResponseWriter, r *http.Request) {
	projectID, claims, ok := s.requireManagerDecision(w, r)
	if !ok {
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
	pctx := proposalDecisionCtx{projectID: projectID, proposalID: r.PathValue("proposalID"), actorID: claims.Sub, req: req}
	if decision == "REJECTED" {
		s.rejectProposalFlow(w, r.Context(), pctx)
		return
	}
	s.approveProposalFlow(w, r.Context(), pctx)
}

func (s *Server) rejectProposalFlow(w http.ResponseWriter, ctx context.Context, pctx proposalDecisionCtx) {
	updated, code, msg := s.applyRejectProposal(ctx, storage.ProposalDecisionInput{ProjectID: pctx.projectID, ProposalID: pctx.proposalID, Decision: "REJECTED"})
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	entry, err := s.appendAuditEvent(ctx, auditEventInput{projectID: pctx.projectID, actorID: pctx.actorID, actionType: "PROPOSAL_REJECTED", payloadCanonical: marshalCanonicalMeta(map[string]string{"proposal_id": pctx.proposalID, "decision": "REJECTED"})})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"proposal": updated, "audit_entry": entry})
}

func (s *Server) applyRejectProposal(ctx context.Context, in storage.ProposalDecisionInput) (AIProposalRecord, int, string) {
	if s.pg != nil {
		gp, ok := s.govStore()
		if !ok {
			return AIProposalRecord{}, http.StatusInternalServerError, "governance persistence unavailable"
		}
		rec, err := gp.DecideAIProposal(ctx, in)
		if errors.Is(err, sql.ErrNoRows) {
			return AIProposalRecord{}, http.StatusNotFound, "pending proposal not found"
		}
		if err != nil {
			return AIProposalRecord{}, http.StatusInternalServerError, "failed to reject proposal"
		}
		return mapPGProposalToAPI(rec), 0, ""
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	for i := range s.store.proposals[in.ProjectID] {
		item := &s.store.proposals[in.ProjectID][i]
		if item.ID == in.ProposalID && item.Status == "PENDING_APPROVAL" {
			item.Status = "REJECTED"
			return *item, 0, ""
		}
	}
	return AIProposalRecord{}, http.StatusNotFound, "pending proposal not found"
}

func (s *Server) loadProposalForApproval(w http.ResponseWriter, ctx context.Context, pctx proposalDecisionCtx) (govProjectSnapshot, AIProposalRecord, bool) {
	snap, err := s.loadGovSnapshot(ctx, pctx.projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load project")
		return govProjectSnapshot{}, AIProposalRecord{}, false
	}
	prop, found, err := s.findProposalByID(ctx, pctx.projectID, pctx.proposalID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load proposal")
		return govProjectSnapshot{}, AIProposalRecord{}, false
	}
	if !found {
		writeErr(w, http.StatusNotFound, "pending proposal not found")
		return govProjectSnapshot{}, AIProposalRecord{}, false
	}
	return snap, prop, true
}

func (s *Server) approveProposalFlow(w http.ResponseWriter, ctx context.Context, pctx proposalDecisionCtx) {
	snap, prop, ok := s.loadProposalForApproval(w, ctx, pctx)
	if !ok {
		return
	}
	if prop.Status != "PENDING_APPROVAL" {
		writeErr(w, http.StatusConflict, "Esta proposta não está mais pendente.")
		return
	}
	if prop.BaseStateVersion != snap.project.StateVersion {
		pctx.currentVersion = snap.project.StateVersion
		s.markAndRespondStaleProposal(w, ctx, pctx)
		return
	}
	if msg := validateProposalDoubleConfirm(prop, snap.baseline.P85, pctx.req); msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	pctx.meta = marshalCanonicalMeta(map[string]string{"proposal_id": pctx.proposalID, "decision": "APPROVED", "justification": strings.TrimSpace(pctx.req.Justification)})
	if s.pg != nil {
		s.approveProposalPG(w, ctx, storage.ApplyProposalInput{ProjectID: pctx.projectID, ProposalID: pctx.proposalID, ActorID: pctx.actorID, NewRiskID: newUUIDv4(), PayloadCanonical: pctx.meta})
		return
	}
	s.approveProposalMemory(w, ctx, pctx)
}

func (s *Server) findProposalByID(ctx context.Context, projectID, proposalID string) (AIProposalRecord, bool, error) {
	if s.pg != nil {
		return s.findProposalByIDPG(ctx, projectID, proposalID)
	}
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	for _, p := range s.store.proposals[projectID] {
		if p.ID == proposalID {
			return p, true, nil
		}
	}
	return AIProposalRecord{}, false, nil
}

func (s *Server) findProposalByIDPG(ctx context.Context, projectID, proposalID string) (AIProposalRecord, bool, error) {
	gp, ok := s.govStore()
	if !ok {
		return AIProposalRecord{}, false, errors.New("governance persistence unavailable")
	}
	rows, err := gp.ListAIProposals(ctx, projectID)
	if err != nil {
		return AIProposalRecord{}, false, err
	}
	for _, r := range rows {
		if r.ID == proposalID {
			return mapPGProposalToAPI(r), true, nil
		}
	}
	return AIProposalRecord{}, false, nil
}

func (s *Server) approveProposalPG(w http.ResponseWriter, ctx context.Context, in storage.ApplyProposalInput) {
	gp, ok := s.govStore()
	if !ok {
		writeErr(w, http.StatusInternalServerError, "governance persistence unavailable")
		return
	}
	rec, err := gp.ApplyApprovedProposalTx(ctx, in)
	if err != nil {
		writeApproveProposalErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"proposal": mapPGProposalToAPI(rec)})
}

func writeApproveProposalErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, storage.ErrProposalStale):
		writeErr(w, http.StatusConflict, "Estado do projeto avançou — proposta marcada como STALE. Reexecute a simulação what-if antes de aprovar.")
	case errors.Is(err, storage.ErrProposalExpired):
		writeErr(w, http.StatusConflict, "Esta proposta expirou e não pode mais ser aprovada.")
	case errors.Is(err, storage.ErrDAGCycle):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, sql.ErrNoRows):
		writeErr(w, http.StatusNotFound, "pending proposal not found")
	default:
		writeErr(w, http.StatusInternalServerError, "failed to apply approved proposal")
	}
}

func (s *Server) applyMemoryProposalApproval(pctx proposalDecisionCtx) (AIProposalRecord, int, string) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	proj := s.store.projects[pctx.projectID]
	list := s.store.proposals[pctx.projectID]
	idx := -1
	for i := range list {
		if list[i].ID == pctx.proposalID && list[i].Status == "PENDING_APPROVAL" {
			idx = i
			break
		}
	}
	if idx < 0 {
		return AIProposalRecord{}, http.StatusNotFound, "pending proposal not found"
	}
	if created, err := time.Parse(time.RFC3339, list[idx].CreatedAt); err == nil && time.Since(created) > storage.ProposalMaxAge {
		list[idx].Status = "EXPIRED"
		return AIProposalRecord{}, http.StatusConflict, "Esta proposta expirou e não pode mais ser aprovada."
	}
	if list[idx].BaseStateVersion != proj.StateVersion {
		list[idx].Status = "STALE"
		return AIProposalRecord{}, http.StatusConflict, "Estado do projeto avançou — proposta marcada como STALE."
	}
	return finalizeMemoryApproval(memApprovalFinalize{proj: &proj, list: list, idx: idx, projects: s.store.projects}), 0, ""
}

type memApprovalFinalize struct {
	proj     *domain.Project
	list     []AIProposalRecord
	idx      int
	projects map[string]domain.Project
}

func finalizeMemoryApproval(in memApprovalFinalize) AIProposalRecord {
	in.list[in.idx].Status = "APPROVED"
	in.proj.StateVersion++
	if in.list[in.idx].ActionType == "UPDATE_PROJECT_BASELINE" {
		in.proj.BaselineVersion++
	}
	in.projects[in.proj.ID] = *in.proj
	for i := range in.list {
		if i != in.idx && in.list[i].Status == "PENDING_APPROVAL" {
			in.list[i].Status = "STALE"
		}
	}
	return in.list[in.idx]
}

func (s *Server) approveProposalMemory(w http.ResponseWriter, ctx context.Context, pctx proposalDecisionCtx) {
	updated, code, msg := s.applyMemoryProposalApproval(pctx)
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	entry, _ := s.appendAuditEvent(ctx, auditEventInput{projectID: pctx.projectID, actorID: pctx.actorID, actionType: "PROPOSAL_APPROVED", payloadCanonical: pctx.meta})
	writeJSON(w, http.StatusOK, map[string]any{"proposal": updated, "audit_entry": entry})
}
