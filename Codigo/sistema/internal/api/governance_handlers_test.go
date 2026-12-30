package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/carlinn1/tcc-sistema/internal/audit"
)

func TestGovernanceProposalDecisionRBACAndSHA256AuditChain(t *testing.T) {
	srv, _, _ := setupTestServer(t)

	regMgr := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"Mgr","email":"gmgr@unb.br","password":"password123"}`})
	regDev := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"Dev","email":"gdev@unb.br","password":"password123"}`})
	var sMgr, sDev struct{ Token string `json:"token"` }
	_ = json.Unmarshal(regMgr.Body.Bytes(), &sMgr)
	_ = json.Unmarshal(regDev.Body.Bytes(), &sDev)

	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", sMgr.Token, `{"id":"p-gov","name":"Gov Proj","target_days":20}`})
	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p-gov/members", sMgr.Token, `{"email":"gdev@unb.br","role":"DEVELOPER"}`})

	// Seed a Cat. 2 proposal via AI analyze what_if
	srv.aiClient = staticAIAgent(`{"action_type":"UPDATE_PROJECT_BASELINE","summary_text":"Revisar baseline"}`)
	aiRec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p-gov/ai/analyze", sMgr.Token, `{"mode":"what_if"}`})
	if aiRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on ai what_if, got %d: %s", aiRec.Code, aiRec.Body.String())
	}

	propRec := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p-gov/proposals", sMgr.Token, ""})
	var props []AIProposalRecord
	_ = json.Unmarshal(propRec.Body.Bytes(), &props)
	if len(props) != 1 || props[0].Status != "PENDING_APPROVAL" {
		t.Fatalf("expected 1 PENDING_APPROVAL proposal, got %+v", props)
	}

	// DEVELOPER blocked with 403 (GF-01)
	devDec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p-gov/proposals/" + props[0].ID + "/decide", sDev.Token, `{"decision":"APPROVED","confirmed":true,"justification":"baseline ok"}`})
	if devDec.Code != http.StatusForbidden {
		t.Fatalf("GF-01 violation: expected 403 for DEVELOPER deciding proposal, got %d", devDec.Code)
	}

	// MANAGER approves -> 200 + SHA-256 audit chain verifiable (GF-02)
	mgrDec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p-gov/proposals/" + props[0].ID + "/decide", sMgr.Token, `{"decision":"APPROVED","confirmed":true,"justification":"baseline ok"}`})
	if mgrDec.Code != http.StatusOK {
		t.Fatalf("expected 200 for MANAGER approval, got %d: %s", mgrDec.Code, mgrDec.Body.String())
	}

	logsRec := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p-gov/audit-logs", sMgr.Token, ""})
	var logs []audit.LogEntry
	_ = json.Unmarshal(logsRec.Body.Bytes(), &logs)
	if len(logs) < 2 {
		t.Fatalf("expected >= 2 chained audit logs, got %d", len(logs))
	}
	if err := audit.VerifyChain(logs); err != nil {
		t.Fatalf("GF-02 violation: audit chain verification failed: %v", err)
	}
}
