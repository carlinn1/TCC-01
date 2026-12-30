package api

import (
	"context"
	"net/http"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/storage"
)

func (s *Server) markAndRespondStaleProposal(w http.ResponseWriter, ctx context.Context, pctx proposalDecisionCtx) {
	if s.pg != nil {
		gp, ok := s.govStore()
		if !ok {
			writeErr(w, http.StatusInternalServerError, "governance persistence unavailable")
			return
		}
		if err := gp.ExpireStaleGovernance(ctx, pctx.projectID, pctx.currentVersion); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to mark stale proposal")
			return
		}
		writeErr(w, http.StatusConflict, "Estado do projeto avançou — proposta marcada como STALE. Reexecute a simulação what-if antes de aprovar.")
		return
	}
	s.store.mu.Lock()
	for i := range s.store.proposals[pctx.projectID] {
		if s.store.proposals[pctx.projectID][i].ID == pctx.proposalID && s.store.proposals[pctx.projectID][i].Status == "PENDING_APPROVAL" {
			s.store.proposals[pctx.projectID][i].Status = "STALE"
		}
	}
	s.store.mu.Unlock()
	writeErr(w, http.StatusConflict, "Estado do projeto avançou — proposta marcada como STALE.")
}

func (s *Server) expireGovernanceLazy(ctx context.Context, projectID string) {
	snap, err := s.loadGovSnapshot(ctx, projectID)
	if err != nil {
		return
	}
	if s.pg != nil {
		if gp, ok := s.govStore(); ok {
			_ = gp.ExpireStaleGovernance(ctx, projectID, snap.project.StateVersion)
		}
		return
	}
	s.expireGovernanceMemory(projectID, snap.project.StateVersion)
}

func expireOneProposal(p *AIProposalRecord, now time.Time, currentVersion int64) {
	if p.Status != "PENDING_APPROVAL" {
		return
	}
	if created, err := time.Parse(time.RFC3339, p.CreatedAt); err == nil && now.Sub(created) > storage.ProposalMaxAge {
		p.Status = "EXPIRED"
		return
	}
	if p.BaseStateVersion < currentVersion {
		p.Status = "STALE"
	}
}

func isDraftExpiredAt(d DraftRiskRecord, now time.Time, currentVersion int64) bool {
	exp, err := time.Parse(time.RFC3339, d.ExpiresAt)
	return (err == nil && !now.Before(exp)) || (currentVersion-d.BaseStateVersion) > storage.DraftMaxVersionDelta
}

func (s *Server) expireGovernanceMemory(projectID string, currentVersion int64) {
	now := time.Now().UTC()
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	for i := range s.store.proposals[projectID] {
		expireOneProposal(&s.store.proposals[projectID][i], now, currentVersion)
	}
	for i := range s.store.draftRisks[projectID] {
		d := &s.store.draftRisks[projectID][i]
		if d.Status == "DRAFT" && isDraftExpiredAt(*d, now, currentVersion) {
			d.Status = "EXPIRED"
		}
	}
}

func (s *Server) checkAndExpireDraftMemory(projectID string, d DraftRiskRecord, currentVersion int64) bool {
	if !isDraftExpiredAt(d, time.Now().UTC(), currentVersion) {
		return false
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	for i := range s.store.draftRisks[projectID] {
		if s.store.draftRisks[projectID][i].ID == d.ID && s.store.draftRisks[projectID][i].Status == "DRAFT" {
			s.store.draftRisks[projectID][i].Status = "EXPIRED"
		}
	}
	return true
}
