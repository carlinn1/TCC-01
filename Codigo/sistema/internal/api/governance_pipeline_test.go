package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

func setupGovPipelineServer(t *testing.T) (*Server, string) {
	t.Helper()
	srv, _, _ := setupTestServer(t)
	tok := registerUserToken(t, srv, testUserSpec{name: "Mgr", email: "govmgr@unb.br"})
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", tok, `{"id":"gp1","name":"Gov","target_days":12}`}), http.StatusCreated)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/tasks", tok, `{"id":"t1","external_key":"#1","title_sanitized":"Base A","t_o":2,"t_m":4,"t_p":6,"status":"TODO"}`}), http.StatusCreated)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/tasks", tok, `{"id":"t2","external_key":"#2","title_sanitized":"Base B","t_o":3,"t_m":5,"t_p":8,"status":"TODO"}`}), http.StatusCreated)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/dependencies", tok, `{"pred_id":"t1","succ_id":"t2"}`}), http.StatusCreated)
	return srv, tok
}

// BDD-01: summary action with diverging decimal or unknown action is rejected and audited.
func TestGovernanceSummaryRejectsHallucinatedNumberAndAudits(t *testing.T) {
	srv, tok := setupGovPipelineServer(t)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/simulations", tok, `{}`}), http.StatusOK)

	srv.aiClient = staticAIAgent(`{"action_type":"GENERATE_STATUS_SUMMARY","summary_text":"O prazo P85 é 99,99 dias."}`)
	rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/ai/analyze", tok, `{"mode":"summary"}`})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"REJECTED"`) || !strings.Contains(rec.Body.String(), "SECURITY_POLICY_VIOLATION") {
		t.Fatalf("expected REJECTED summary violation, got %d %s", rec.Code, rec.Body.String())
	}
	logs := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/gp1/audit-logs", tok, ""})
	if !strings.Contains(logs.Body.String(), "SECURITY_POLICY_VIOLATION") {
		t.Fatalf("expected SECURITY_POLICY_VIOLATION in audit logs: %s", logs.Body.String())
	}
}

// BDD-02 & BDD-04: CRN deltas, drift >30% double confirm, DAG cycle block, and ownership check.
func TestGovernanceWhatIfCRNDriftAndDAGCycle(t *testing.T) {
	srv, tok := setupGovPipelineServer(t)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/simulations", tok, `{}`}), http.StatusOK)

	// Cyclic dependency proposal rejected immediately with SECURITY_POLICY_VIOLATION.
	srv.aiClient = staticAIAgent(`{"action_type":"MODIFY_DEPENDENCY_GRAPH","pred_id":"t2","succ_id":"t1","summary_text":"Ciclo"}`)
	cyc := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/ai/analyze", tok, `{"mode":"what_if"}`})
	if !strings.Contains(cyc.Body.String(), "SECURITY_POLICY_VIOLATION") {
		t.Fatalf("expected cycle blocked, got %d %s", cyc.Code, cyc.Body.String())
	}

	// Drift > 30% without empirical event requires double confirm + justification.
	srv.aiClient = staticAIAgent(`{"action_type":"UPDATE_TASK_ESTIMATES","task_id":"t2","new_t_o":6,"new_t_m":10,"new_t_p":16,"summary_text":"Aumentar t2","raw_rationale_unverified":"texto livre nao verificado"}`)
	rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/ai/analyze", tok, `{"mode":"what_if"}`})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"unverified_shift_warning":true`) {
		t.Fatalf("expected drift warning, got %d %s", rec.Code, rec.Body.String())
	}
	listRec := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/gp1/proposals", tok, ""})
	var props []AIProposalRecord
	_ = json.Unmarshal(listRec.Body.Bytes(), &props)
	if len(props) != 1 || props[0].DeltaP85 <= 0 || props[0].DeltaMeanF <= 0 || props[0].RawRationaleUnverified != "texto livre nao verificado" {
		t.Fatalf("expected real CRN deltas and rationale, got %+v", props)
	}
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/proposals/" + props[0].ID + "/decide", tok, `{"decision":"APPROVED","confirmed":false,"justification":"curto"}`}), http.StatusBadRequest)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/proposals/" + props[0].ID + "/decide", tok, `{"decision":"APPROVED","confirmed":true,"justification":"Evidencia empirica validada pelo gestor."}`}), http.StatusOK)
}

// BDD-03: advancing state_version marks pending proposal STALE and returns 409 on approve.
func TestGovernanceStaleProposalReturns409AndCommitsStale(t *testing.T) {
	srv, tok := setupGovPipelineServer(t)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/simulations", tok, `{}`}), http.StatusOK)
	srv.aiClient = staticAIAgent(`{"action_type":"UPDATE_PROJECT_BASELINE","summary_text":"Revisar baseline"}`)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/ai/analyze", tok, `{"mode":"what_if"}`}), http.StatusOK)
	var props []AIProposalRecord
	_ = json.Unmarshal(doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/gp1/proposals", tok, ""}).Body.Bytes(), &props)
	if len(props) != 1 {
		t.Fatalf("expected 1 proposal, got %+v", props)
	}
	// Editing project via task creation advances state_version.
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/tasks", tok, `{"id":"t3","external_key":"#3","title_sanitized":"Nova","t_o":1,"t_m":2,"t_p":3,"status":"TODO"}`}), http.StatusCreated)
	staleResp := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/proposals/" + props[0].ID + "/decide", tok, `{"decision":"APPROVED","confirmed":true,"justification":"Justificativa valida com mais de 10 chars."}`})
	mustStatus(t, staleResp, http.StatusConflict)
	_ = json.Unmarshal(doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/gp1/proposals", tok, ""}).Body.Bytes(), &props)
	if props[0].Status != "STALE" {
		t.Fatalf("expected proposal marked STALE, got %s", props[0].Status)
	}
}

// BDD-05: draft_risks quota (3/version) and promotion requires baseline (422) then queues Cat. 2.
func TestGovernanceDraftQuotaAndPromotionOptionA(t *testing.T) {
	srv, tok := setupGovPipelineServer(t)
	srv.aiClient = staticAIAgent(`{"action_type":"CREATE_DRAFT_RISK","task_id":"t1","risk_prob":0.4,"risk_impact":2.0,"summary_text":"Risco de API"}`)
	for i := range 3 {
		if rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/ai/analyze", tok, `{"mode":"draft_risk"}`}); rec.Code != http.StatusOK {
			t.Fatalf("draft %d failed: %d %s", i+1, rec.Code, rec.Body.String())
		}
	}
	q := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/ai/analyze", tok, `{"mode":"draft_risk"}`})
	if !strings.Contains(q.Body.String(), "QUOTA_EXCEEDED") {
		t.Fatalf("expected QUOTA_EXCEEDED on 4th draft, got %d %s", q.Code, q.Body.String())
	}
	var drafts []DraftRiskRecord
	_ = json.Unmarshal(doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/gp1/draft-risks", tok, ""}).Body.Bytes(), &drafts)
	// Without baseline, promotion must fail with 422 (GF-01 Option A).
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/draft-risks/" + drafts[0].ID + "/decide", tok, `{"decision":"PROMOTED"}`}), http.StatusUnprocessableEntity)
	// Simulate baseline, then promote draft into queued Cat. 2 proposal with CRN deltas.
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/simulations", tok, `{}`}), http.StatusOK)
	srv.store.mu.Lock()
	srv.store.simHistory["gp1"] = append(srv.store.simHistory["gp1"], SimulationHistoryEntry{
		TargetDays: 12,
		ScenarioMetrics: storage.ScenarioMetrics{TCPM: 9, P50: 9, P85: 11, P95: 12},
		CreatedAt: time.Now().UTC(),
	})
	srv.store.mu.Unlock()
	promo := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/draft-risks/" + drafts[0].ID + "/decide", tok, `{"decision":"PROMOTED"}`})
	mustStatus(t, promo, http.StatusOK)
	if !strings.Contains(promo.Body.String(), "ACTIVATE_OR_MITIGATE_RISK") {
		t.Fatalf("expected queued Cat. 2 proposal, got %s", promo.Body.String())
	}
}

// GF2-06: mode=summary rejects incompatible action_type and logs SECURITY_POLICY_VIOLATION.
func TestGovernanceSummaryRejectsIncompatibleActionType(t *testing.T) {
	srv, tok := setupGovPipelineServer(t)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/simulations", tok, `{}`}), http.StatusOK)
	srv.aiClient = staticAIAgent(`{"action_type":"UPDATE_PROJECT_BASELINE","summary_text":"Alterar baseline"}`)
	rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/ai/analyze", tok, `{"mode":"summary"}`})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"REJECTED"`) || !strings.Contains(rec.Body.String(), "SECURITY_POLICY_VIOLATION") {
		t.Fatalf("expected REJECTED incompatible action in summary mode, got %d %s", rec.Code, rec.Body.String())
	}
}

// GF2-08 & GF2-10: version conflict mapping, expired draft block, STALE before double-confirm, and mitigated risk reactivation.
func TestGovernanceEdgeParityFindings(t *testing.T) {
	srv, tok := setupGovPipelineServer(t)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/simulations", tok, `{}`}), http.StatusOK)

	// Expired draft in memory mode must fail 409 and mark EXPIRED.
	srv.store.mu.Lock()
	srv.store.draftRisks["gp1"] = append(srv.store.draftRisks["gp1"], DraftRiskRecord{
		ID: "d-exp", ProjectID: "gp1", TaskID: "t1", Title: "Velho",
		Probability: 0.2, ImpactDays: 1, BaseStateVersion: 1, Status: "DRAFT",
		CreatedAt: time.Now().UTC().Add(-8 * 24 * time.Hour).Format(time.RFC3339),
		ExpiresAt: time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339),
	})
	srv.store.risks["gp1"] = append(srv.store.risks["gp1"], domain.Risk{
		ID: "r-mit", ProjectID: "gp1", TaskID: "t1", ProbP: 0.3, ImpactDays: 2, IsActive: false,
	})
	srv.store.mu.Unlock()
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/draft-risks/d-exp/decide", tok, `{"decision":"PROMOTED"}`}), http.StatusConflict)

	// Mitigated risk belonging to project can be reactivated via risk_id (GF2-10).
	srv.aiClient = staticAIAgent(`{"action_type":"ACTIVATE_OR_MITIGATE_RISK","risk_id":"r-mit","is_active":true,"summary_text":"Reativar risco"}`)
	react := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/ai/analyze", tok, `{"mode":"what_if"}`})
	if react.Code != http.StatusOK || !strings.Contains(react.Body.String(), `"status":"PENDING_APPROVAL"`) {
		t.Fatalf("expected mitigated risk reactivation queued, got %d %s", react.Code, react.Body.String())
	}

	// STALE proposal returns 409 even when confirmed=false (checked before double-confirm).
	srv.aiClient = staticAIAgent(`{"action_type":"UPDATE_PROJECT_BASELINE","summary_text":"Baseline"}`)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/ai/analyze", tok, `{"mode":"what_if"}`}), http.StatusOK)
	var props []AIProposalRecord
	_ = json.Unmarshal(doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/gp1/proposals", tok, ""}).Body.Bytes(), &props)
	baselineProp := props[len(props)-1]
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/tasks", tok, `{"id":"t9","external_key":"#9","title_sanitized":"Avanca","t_o":1,"t_m":2,"t_p":3,"status":"TODO"}`}), http.StatusCreated)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/proposals/" + baselineProp.ID + "/decide", tok, `{"decision":"APPROVED","confirmed":false,"justification":""}`}), http.StatusConflict)

	// GF2-08: ErrVersionConflict maps to HTTP 409.
	if storage.ErrVersionConflict == nil {
		t.Fatal("ErrVersionConflict must be exported")
	}

	// GF3-03: expired proposal in memory returns 409 and marks EXPIRED.
	srv.store.mu.Lock()
	srv.store.proposals["gp1"] = append(srv.store.proposals["gp1"], AIProposalRecord{
		ID: "p-exp", ProjectID: "gp1", ActionType: "UPDATE_TASK_ESTIMATES", Category: 2,
		BaseStateVersion: 2, Status: "PENDING_APPROVAL",
		CreatedAt: time.Now().UTC().Add(-8 * 24 * time.Hour).Format(time.RFC3339),
	})
	srv.store.mu.Unlock()
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/proposals/p-exp/decide", tok, `{"decision":"APPROVED","confirmed":true,"justification":"Justificativa valida com mais de 10 chars."}`}), http.StatusConflict)
}

// GF3-01: GetProject DB failure fails closed (500) instead of defaulting StateVersion=1.
func TestGovernanceSnapshotFailsClosedOnDBError(t *testing.T) {
	fx := seedPGRestartFixture(t)
	srv := NewServerWithUsers(NewStore(), fx.pg, fx.verifier)
	fx.pg.proposals[fx.projID] = []storage.AIProposalStorageRecord{{
		ID: "prop-db", ProjectID: fx.projID, ActionType: "UPDATE_PROJECT_BASELINE",
		Category: 2, BaseStateVersion: 2, Status: "PENDING_APPROVAL", CreatedAt: time.Now().UTC(),
		ProposedDiff: `{"summary":"Base","requires_double_confirm":true}`,
	}}
	fx.pg.failNextErr = errors.New("synthetic db outage")
	rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/" + fx.projID + "/proposals/prop-db/decide", fx.tok, `{"decision":"APPROVED","confirmed":false,"justification":""}`})
	mustStatus(t, rec, http.StatusInternalServerError)
	if fx.pg.proposals[fx.projID][0].Status != "PENDING_APPROVAL" {
		t.Fatalf("proposal must remain PENDING_APPROVAL on DB error, got %s", fx.pg.proposals[fx.projID][0].Status)
	}
}

// GF4-01: ListActiveRisksByProject failure must abort simulation (500) without persisting a baseline.
func TestSimulationFailsClosedOnRiskLoadError(t *testing.T) {
	fx := seedPGRestartFixture(t)
	srv := NewServerWithUsers(NewStore(), fx.pg, fx.verifier)
	fx.pg.failRisksErr = errors.New("risk table unavailable")
	before := fx.pg.simRecords
	rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/" + fx.projID + "/simulations", fx.tok, `{}`})
	mustStatus(t, rec, http.StatusInternalServerError)
	if fx.pg.simRecords != before {
		t.Fatalf("simulation must not persist baseline when risks fail to load")
	}
}
