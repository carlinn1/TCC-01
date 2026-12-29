package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestLeaveProjectByRoleAndLastManagerGuard(t *testing.T) {
	srv, _, _ := setupTestServer(t)

	regMgr1 := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"Carlos","email":"carlos@unb.br","password":"strongPassword123"}`})
	regMgr2 := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"CoMgr","email":"comgr@unb.br","password":"strongPassword123"}`})
	regDev := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"Paulo","email":"paulo@unb.br","password":"strongPassword123"}`})
	regAud := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"Aud","email":"aud@unb.br","password":"strongPassword123"}`})
	var sMgr1, sMgr2, sDev, sAud struct{ Token string `json:"token"` }
	_ = json.Unmarshal(regMgr1.Body.Bytes(), &sMgr1)
	_ = json.Unmarshal(regMgr2.Body.Bytes(), &sMgr2)
	_ = json.Unmarshal(regDev.Body.Bytes(), &sDev)
	_ = json.Unmarshal(regAud.Body.Bytes(), &sAud)

	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", sMgr1.Token, `{"id":"p1","name":"TCC2","target_days":30}`})
	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/members", sMgr1.Token, `{"email":"paulo@unb.br","role":"DEVELOPER"}`})
	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/members", sMgr1.Token, `{"email":"aud@unb.br","role":"AUDITOR"}`})

	// Sole MANAGER cannot leave (400 Last-Manager guard)
	if r := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/leave", sMgr1.Token, ""}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when sole MANAGER attempts to leave, got %d: %s", r.Code, r.Body.String())
	}

	// DEVELOPER can leave (200) and project disappears from their list
	if r := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/leave", sDev.Token, ""}); r.Code != http.StatusOK {
		t.Fatalf("expected 200 when DEVELOPER leaves project, got %d: %s", r.Code, r.Body.String())
	}
	if list := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects", sDev.Token, ""}); strings.Contains(list.Body.String(), `"p1"`) {
		t.Fatalf("project p1 should not appear for Paulo after leaving: %s", list.Body.String())
	}

	// AUDITOR can leave (200) and project disappears from their list
	if r := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/leave", sAud.Token, ""}); r.Code != http.StatusOK {
		t.Fatalf("expected 200 when AUDITOR leaves project, got %d: %s", r.Code, r.Body.String())
	}
	if list := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects", sAud.Token, ""}); strings.Contains(list.Body.String(), `"p1"`) {
		t.Fatalf("project p1 should not appear for Auditor after leaving: %s", list.Body.String())
	}

	// Non-last MANAGER can leave (200) once a second MANAGER exists
	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/members", sMgr1.Token, `{"email":"comgr@unb.br","role":"MANAGER"}`})
	if r := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/leave", sMgr1.Token, ""}); r.Code != http.StatusOK {
		t.Fatalf("expected 200 when non-last MANAGER leaves project, got %d: %s", r.Code, r.Body.String())
	}
	// Remaining MANAGER is now the sole MANAGER and cannot leave (400)
	if r := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/leave", sMgr2.Token, ""}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when new sole MANAGER attempts to leave, got %d: %s", r.Code, r.Body.String())
	}

	// Manager removing member via DELETE /members/{userID}
	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/members", sMgr2.Token, `{"email":"paulo@unb.br","role":"DEVELOPER"}`})
	membersResp := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p1/members", sMgr2.Token, ""})
	var members []struct {
		UserID string `json:"user_id"`
		Email  string `json:"email"`
		Role   string `json:"role"`
	}
	_ = json.Unmarshal(membersResp.Body.Bytes(), &members)
	var devID, mgrID string
	for _, m := range members {
		if m.Email == "paulo@unb.br" {
			devID = m.UserID
		}
		if m.Email == "comgr@unb.br" {
			mgrID = m.UserID
		}
	}
	if r := doJSON(srv, jsonReq{http.MethodDelete, "/api/v1/projects/p1/members/" + devID, sDev.Token, ""}); r.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when non-MANAGER removes member, got %d", r.Code)
	}
	if r := doJSON(srv, jsonReq{http.MethodDelete, "/api/v1/projects/p1/members/" + devID, sMgr2.Token, ""}); r.Code != http.StatusOK {
		t.Fatalf("expected 200 when MANAGER removes developer, got %d: %s", r.Code, r.Body.String())
	}
	if r := doJSON(srv, jsonReq{http.MethodDelete, "/api/v1/projects/p1/members/" + mgrID, sMgr2.Token, ""}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when removing sole MANAGER, got %d: %s", r.Code, r.Body.String())
	}
}
