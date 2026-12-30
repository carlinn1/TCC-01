package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/storage"
)

type draftDecisionCtx struct {
	projectID string
	draftID   string
	actorID   string
	snap      govProjectSnapshot
}

func (s *Server) handleListDraftRisks(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	s.expireGovernanceLazy(r.Context(), projectID)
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
	dctx := draftDecisionCtx{projectID: projectID, draftID: r.PathValue("draftID"), actorID: claims.Sub}
	if decision == "PROMOTED" {
		s.promoteDraftToCat2(w, r.Context(), dctx)
		return
	}
	s.rejectDraftRisk(w, r.Context(), dctx)
}

func (s *Server) rejectDraftRisk(w http.ResponseWriter, ctx context.Context, dctx draftDecisionCtx) {
	updated, code, msg := s.applyDraftReject(ctx, dctx.projectID, dctx.draftID)
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	entry, err := s.appendAuditEvent(ctx, auditEventInput{projectID: dctx.projectID, actorID: dctx.actorID, actionType: "DRAFT_RISK_REJECTED", payloadCanonical: marshalCanonicalMeta(map[string]string{"draft_id": dctx.draftID, "decision": "REJECTED"})})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"draft_risk": updated, "audit_entry": entry})
}

func (s *Server) applyDraftReject(ctx context.Context, projectID, draftID string) (DraftRiskRecord, int, string) {
	if s.pg != nil {
		gp, ok := s.govStore()
		if !ok {
			return DraftRiskRecord{}, http.StatusInternalServerError, "governance persistence unavailable"
		}
		rec, err := gp.DecideDraftRisk(ctx, storage.DraftDecisionInput{ProjectID: projectID, DraftID: draftID, Decision: "REJECTED"})
		if errors.Is(err, sql.ErrNoRows) {
			return DraftRiskRecord{}, http.StatusNotFound, "draft risk not found"
		}
		if err != nil {
			return DraftRiskRecord{}, http.StatusInternalServerError, "failed to reject draft risk"
		}
		return mapPGDraftToAPI(rec), 0, ""
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	for i := range s.store.draftRisks[projectID] {
		item := &s.store.draftRisks[projectID][i]
		if item.ID == draftID && item.Status == "DRAFT" {
			item.Status = "REJECTED"
			return *item, 0, ""
		}
	}
	return DraftRiskRecord{}, http.StatusNotFound, "draft risk not found"
}

// promoteDraftToCat2 runs CompareCRN outside DB locks and queues a Cat. 2 proposal (GF-01 Option A).
func (s *Server) promoteDraftToCat2(w http.ResponseWriter, ctx context.Context, dctx draftDecisionCtx) {
	snap, err := s.loadGovSnapshot(ctx, dctx.projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load project")
		return
	}
	if !snap.hasBase {
		writeErr(w, http.StatusUnprocessableEntity, "Execute uma simulação baseline antes de promover um rascunho de risco.")
		return
	}
	dctx.snap = snap
	if s.pg != nil {
		s.promoteDraftPG(w, ctx, dctx)
		return
	}
	s.promoteDraftMemory(w, ctx, dctx)
}

func findActiveDraftPG(rows []storage.DraftRiskStorageRecord, draftID string) *storage.DraftRiskStorageRecord {
	for i := range rows {
		if rows[i].ID == draftID && rows[i].Status == "DRAFT" {
			return &rows[i]
		}
	}
	return nil
}

func buildDraftPromotionRecord(snap govProjectSnapshot, target storage.DraftRiskStorageRecord) (storage.AIProposalStorageRecord, error) {
	crn, diffRows, err := computeDraftPromotionCRN(snap, target)
	if err != nil {
		return storage.AIProposalStorageRecord{}, err
	}
	active := true
	diff := proposalDiffPayload{
		ApprovedProposalDiff: storage.ApprovedProposalDiff{
			DraftRiskID: target.ID, TaskID: target.TaskID, ProbP: &target.ProbP, ImpactDays: &target.ImpactDays, IsActive: &active,
		},
		Summary: "Avaliar risco · " + target.DescriptionPlain, Diff: diffRows,
		DeltaMeanF: crn.DeltaMeanF, DeltaP50: crn.DeltaP50, DeltaP85: crn.DeltaP85, DeltaP95: crn.DeltaP95,
		DeltaCritIndices: crn.DeltaCritIndices,
	}
	return storage.AIProposalStorageRecord{
		ID: newUUIDv4(), ProjectID: snap.project.ID, ScenarioID: snap.baseline.ID,
		ActionType: "ACTIVATE_OR_MITIGATE_RISK", Category: 2, BaseStateVersion: snap.project.StateVersion,
		ProposedDiff: marshalCanonicalMeta(diff), RawRationaleUnverified: target.DescriptionPlain,
		VerifierPassed: true, Status: "PENDING_APPROVAL",
	}, nil
}

func writePromoteDraftErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, storage.ErrDraftExpired):
		writeErr(w, http.StatusConflict, "Este rascunho expirou e não pode ser promovido.")
	case errors.Is(err, storage.ErrVersionConflict):
		writeErr(w, http.StatusConflict, "O estado do projeto mudou durante a simulação CRN. Tente promover novamente.")
	case errors.Is(err, sql.ErrNoRows):
		writeErr(w, http.StatusNotFound, "active draft risk not found")
	default:
		writeErr(w, http.StatusInternalServerError, "failed to promote draft risk")
	}
}

func (s *Server) promoteDraftPG(w http.ResponseWriter, ctx context.Context, dctx draftDecisionCtx) {
	gp, ok := s.govStore()
	if !ok {
		writeErr(w, http.StatusInternalServerError, "governance persistence unavailable")
		return
	}
	rows, err := gp.ListDraftRisks(ctx, dctx.projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load draft risks")
		return
	}
	target := findActiveDraftPG(rows, dctx.draftID)
	if target == nil {
		writeErr(w, http.StatusNotFound, "active draft risk not found")
		return
	}
	proposal, err := buildDraftPromotionRecord(dctx.snap, *target)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	propRec, draftRec, err := gp.PromoteDraftRiskToProposalTx(ctx, storage.PromoteDraftInput{
		ProjectID: dctx.projectID, DraftID: dctx.draftID, ActorID: dctx.actorID,
		PayloadCanonical: marshalCanonicalMeta(map[string]string{"draft_id": dctx.draftID, "decision": "PROMOTED"}),
		Proposal:         proposal,
	})
	if err != nil {
		writePromoteDraftErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"draft_risk": mapPGDraftToAPI(draftRec), "proposal": mapPGProposalToAPI(propRec)})
}

func (s *Server) promoteDraftMemory(w http.ResponseWriter, ctx context.Context, dctx draftDecisionCtx) {
	copyDraft, ok := s.snapshotActiveDraftMemory(dctx.projectID, dctx.draftID)
	if !ok {
		writeErr(w, http.StatusNotFound, "active draft risk not found")
		return
	}
	if s.checkAndExpireDraftMemory(dctx.projectID, copyDraft, dctx.snap.project.StateVersion) {
		writeErr(w, http.StatusConflict, "Este rascunho expirou e não pode ser promovido.")
		return
	}
	crn, diffRows, err := computeDraftPromotionCRN(dctx.snap, storage.DraftRiskStorageRecord{ID: copyDraft.ID, TaskID: copyDraft.TaskID, ProbP: copyDraft.Probability, ImpactDays: copyDraft.ImpactDays})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	prop := AIProposalRecord{
		ID: newUUIDv4(), ProjectID: dctx.projectID, ActionType: "ACTIVATE_OR_MITIGATE_RISK",
		Category: 2, BaseStateVersion: dctx.snap.project.StateVersion, Summary: "Avaliar risco · " + copyDraft.Title,
		Diff: diffRows, DeltaMeanF: crn.DeltaMeanF, DeltaP50: crn.DeltaP50, DeltaP85: crn.DeltaP85,
		DeltaP95: crn.DeltaP95, DeltaCritIndices: crn.DeltaCritIndices, RawRationaleUnverified: copyDraft.Title,
		Status: "PENDING_APPROVAL", CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	s.commitMemoryDraftPromotion(dctx.projectID, dctx.draftID, prop)
	copyDraft.Status = "PROMOTED"
	_, _ = s.appendAuditEvent(ctx, auditEventInput{projectID: dctx.projectID, actorID: dctx.actorID, actionType: "DRAFT_RISK_PROMOTED", payloadCanonical: marshalCanonicalMeta(map[string]string{"draft_id": dctx.draftID, "decision": "PROMOTED"})})
	writeJSON(w, http.StatusOK, map[string]any{"draft_risk": copyDraft, "proposal": prop})
}

func (s *Server) snapshotActiveDraftMemory(projectID, draftID string) (DraftRiskRecord, bool) {
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	for _, d := range s.store.draftRisks[projectID] {
		if d.ID == draftID && d.Status == "DRAFT" {
			return d, true
		}
	}
	return DraftRiskRecord{}, false
}

func (s *Server) commitMemoryDraftPromotion(projectID, draftID string, prop AIProposalRecord) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	for i := range s.store.draftRisks[projectID] {
		if s.store.draftRisks[projectID][i].ID == draftID {
			s.store.draftRisks[projectID][i].Status = "PROMOTED"
		}
	}
	s.store.proposals[projectID] = append([]AIProposalRecord{prop}, s.store.proposals[projectID]...)
}
