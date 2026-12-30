package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/audit"
	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

func (s *Server) appendAuditEvent(ctx context.Context, in auditEventInput) (audit.LogEntry, error) {
	if s.pg != nil {
		return s.appendAuditEventPG(ctx, in)
	}
	return s.appendAuditEventMemory(in), nil
}

func (s *Server) appendAuditEventPG(ctx context.Context, in auditEventInput) (audit.LogEntry, error) {
	entry := audit.LogEntry{
		ProjectID: in.projectID, Timestamp: time.Now().UTC(),
		ActorID: in.actorID, ActionType: in.actionType, PayloadCanonical: in.payloadCanonical,
	}
	if app, ok := s.pg.(auditAppender); ok {
		seq, hash, err := app.AppendAuditLog(ctx, entry)
		if err != nil {
			return audit.LogEntry{}, err
		}
		entry.Seq, entry.Hash = seq, hash
		return entry, nil
	}
	err := s.pg.InsertAuditLog(ctx, storage.AuditLogInput{
		ProjectID: in.projectID, ActorID: in.actorID, ActionType: in.actionType, PayloadCanonical: in.payloadCanonical,
	})
	return entry, err
}

func (s *Server) appendAuditEventMemory(in auditEventInput) audit.LogEntry {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	logs := s.store.auditLogs[in.projectID]
	prevHash, seq := audit.GenesisHash, int64(1)
	if len(logs) > 0 {
		prevHash, seq = logs[len(logs)-1].Hash, logs[len(logs)-1].Seq+1
	}
	entry := audit.LogEntry{
		ProjectID: in.projectID, Seq: seq, Timestamp: time.Now().UTC(),
		ActorID: in.actorID, ActionType: in.actionType, PayloadCanonical: in.payloadCanonical, PrevHash: prevHash,
	}
	entry.Hash = audit.ComputeEntryHash(entry)
	s.store.auditLogs[in.projectID] = append(logs, entry)
	return entry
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
	Justification string `json:"justification"`
}

func (s *Server) applyProposalDecision(ctx context.Context, in storage.ProposalDecisionInput) (AIProposalRecord, int, string) {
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
			return AIProposalRecord{}, http.StatusInternalServerError, "failed to decide proposal"
		}
		return mapPGProposalToAPI(rec), 0, ""
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	list := s.store.proposals[in.ProjectID]
	for i := range list {
		if list[i].ID == in.ProposalID {
			list[i].Status = in.Decision
			return list[i], 0, ""
		}
	}
	return AIProposalRecord{}, http.StatusNotFound, "proposal not found"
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
	proposalID := r.PathValue("proposalID")
	updated, code, msg := s.applyProposalDecision(r.Context(), storage.ProposalDecisionInput{ProjectID: projectID, ProposalID: proposalID, Decision: decision})
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	entry, err := s.appendAuditEvent(r.Context(), auditEventInput{projectID: projectID, actorID: claims.Sub, actionType: "PROPOSAL_" + decision, payloadCanonical: marshalCanonicalMeta(map[string]string{"proposal_id": proposalID, "decision": decision})})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"proposal": updated, "audit_entry": entry})
}

func (s *Server) handleListDraftRisks(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	if s.pg == nil {
		s.store.mu.RLock()
		out := append([]DraftRiskRecord(nil), s.store.draftRisks[projectID]...)
		s.store.mu.RUnlock()
		writeJSON(w, http.StatusOK, nonNilSlice(out))
		return
	}
	gp, ok := s.govStore()
	if !ok {
		writeErr(w, http.StatusInternalServerError, "governance persistence unavailable")
		return
	}
	rows, err := gp.ListDraftRisks(r.Context(), projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load draft risks")
		return
	}
	out := make([]DraftRiskRecord, 0, len(rows))
	for _, row := range rows {
		out = append(out, mapPGDraftToAPI(row))
	}
	writeJSON(w, http.StatusOK, out)
}

type decideDraftReq struct {
	Decision string `json:"decision"`
}

func (s *Server) applyDraftDecision(ctx context.Context, in storage.DraftDecisionInput) (DraftRiskRecord, int, string) {
	if s.pg != nil {
		gp, ok := s.govStore()
		if !ok {
			return DraftRiskRecord{}, http.StatusInternalServerError, "governance persistence unavailable"
		}
		rec, err := gp.DecideDraftRisk(ctx, in)
		if errors.Is(err, sql.ErrNoRows) {
			return DraftRiskRecord{}, http.StatusNotFound, "draft risk not found"
		}
		if err != nil {
			return DraftRiskRecord{}, http.StatusInternalServerError, "failed to decide draft risk"
		}
		return mapPGDraftToAPI(rec), 0, ""
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	list := s.store.draftRisks[in.ProjectID]
	for i := range list {
		if list[i].ID == in.DraftID {
			list[i].Status = in.Decision
			return list[i], 0, ""
		}
	}
	return DraftRiskRecord{}, http.StatusNotFound, "draft risk not found"
}

func (s *Server) handleDecideDraftRisk(w http.ResponseWriter, r *http.Request) {
	projectID, claims, ok := s.requireManagerDecision(w, r)
	if !ok {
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
	newRiskID := ""
	if decision == "PROMOTED" {
		newRiskID = newUUIDv4()
	}
	draftID := r.PathValue("draftID")
	updated, code, msg := s.applyDraftDecision(r.Context(), storage.DraftDecisionInput{ProjectID: projectID, DraftID: draftID, Decision: decision, NewRiskID: newRiskID})
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	entry, err := s.appendAuditEvent(r.Context(), auditEventInput{projectID: projectID, actorID: claims.Sub, actionType: "DRAFT_RISK_" + decision, payloadCanonical: marshalCanonicalMeta(map[string]string{"draft_id": draftID, "decision": decision})})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"draft_risk": updated, "audit_entry": entry})
}
