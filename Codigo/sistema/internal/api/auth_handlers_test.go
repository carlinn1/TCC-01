package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestRegisterLoginCaseInsensitiveAndNoPasswordLeak(t *testing.T) {
	srv, _, _ := setupTestServer(t)

	// GF-01 (CWE-269): sending role during public registration must be rejected with 400
	esc := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"Hack","email":"hack@unb.br","password":"strongPassword123","role":"MANAGER"}`})
	if esc.Code != http.StatusBadRequest {
		t.Fatalf("GF-01 CWE-269 violation: expected 400 when role is supplied on register, got %d", esc.Code)
	}

	rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"Alice","email":"  Alice@UnB.br ","password":"strongPassword123"}`})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "password_hash") || strings.Contains(rec.Body.String(), "$2a$") {
		t.Fatalf("GF-04 violation: password_hash leaked in response: %s", rec.Body.String())
	}

	// Duplicate case-insensitive email -> 409 (GF-03)
	dup := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"Alice2","email":"alice@unb.br","password":"strongPassword123"}`})
	if dup.Code != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate case-insensitive email, got %d", dup.Code)
	}

	// Wrong password & unknown user return identical generic 401 (GF-02)
	badPass := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/login", "", `{"email":"alice@unb.br","password":"wrongPassword"}`})
	noUser := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/login", "", `{"email":"nobody@unb.br","password":"wrongPassword"}`})
	if badPass.Code != http.StatusUnauthorized || noUser.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for both badPass (%d) and noUser (%d)", badPass.Code, noUser.Code)
	}
}

func TestProfileUpdateMassAssignmentAvatarAndIDOR(t *testing.T) {
	srv, _, _ := setupTestServer(t)

	regA := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"MgrA","email":"mgra@unb.br","password":"strongPassword123"}`})
	regB := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"MgrB","email":"mgrb@unb.br","password":"strongPassword123"}`})
	var sessA, sessB struct{ Token string `json:"token"` }
	_ = json.Unmarshal(regA.Body.Bytes(), &sessA)
	_ = json.Unmarshal(regB.Body.Bytes(), &sessB)

	// Mass assignment of role rejected (GF-06)
	mass := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/users/me", sessA.Token, `{"name":"Hack","role":"AUDITOR"}`})
	if mass.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on mass assignment, got %d", mass.Code)
	}

	// Valid PNG avatar accepted (GF-05)
	pngB64 := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00})
	okPatch := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/users/me", sessA.Token, `{"name":"Mgr A Updated","github_username":"carlinn1","avatar_data_url":"` + pngB64 + `"}`})
	if okPatch.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid profile update, got %d: %s", okPatch.Code, okPatch.Body.String())
	}

	// MgrA creates project p1; MgrB (another MANAGER) must get 403 on p1/members (GF-01 IDOR)
	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", sessA.Token, `{"id":"p1","name":"Proj A","target_days":15}`})
	idor := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p1/members", sessB.Token, ""})
	if idor.Code != http.StatusForbidden {
		t.Fatalf("GF-01 IDOR violation: MgrB should get 403 on Proj A members, got %d", idor.Code)
	}

	// MgrA cannot demote themselves as the last MANAGER of p1 -> 400
	demoteSelf := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/members", sessA.Token, `{"email":"mgra@unb.br","role":"DEVELOPER"}`})
	if demoteSelf.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when demoting last project MANAGER, got %d", demoteSelf.Code)
	}

	// MgrA can assign role to a GitHub collaborator by github_username (pre-provisions user) -> 201
	ghAssign := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/members", sessA.Token, `{"github_username":"paulocerqr","role":"AUDITOR"}`})
	if ghAssign.Code != http.StatusCreated {
		t.Fatalf("expected 201 when assigning role by github_username, got %d: %s", ghAssign.Code, ghAssign.Body.String())
	}
}

func TestDisplayNameSanitizationValidationAndSyncGitHubName(t *testing.T) {
	srv, _ := setupOAuthTestServer(t, true, true)

	// BDD-04: control/bidi-only and >120 runes rejected with 400 on register and PATCH /users/me
	if r := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"\u202e\x07","email":"bad1@unb.br","password":"strongPassword123"}`}); r.Code != http.StatusBadRequest {
		t.Fatalf("register with bidi/control-only name expected 400, got %d", r.Code)
	}
	if r := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"` + strings.Repeat("a", 121) + `","email":"bad2@unb.br","password":"strongPassword123"}`}); r.Code != http.StatusBadRequest {
		t.Fatalf("register with >120 rune name expected 400, got %d", r.Code)
	}

	reg := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"  Alice\u202e  ","email":"alice2@unb.br","password":"strongPassword123"}`})
	if reg.Code != http.StatusCreated || !strings.Contains(reg.Body.String(), `"name":"Alice"`) {
		t.Fatalf("expected sanitized name Alice on register, got %d: %s", reg.Code, reg.Body.String())
	}
	var sess struct{ Token string `json:"token"` }
	_ = json.Unmarshal(reg.Body.Bytes(), &sess)

	if r := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/users/me", sess.Token, `{"name":"\u202e\x07"}`}); r.Code != http.StatusBadRequest {
		t.Fatalf("PATCH with bidi/control-only name expected 400, got %d", r.Code)
	}
	if r := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/users/me", sess.Token, `{"name":"` + strings.Repeat("b", 121) + `"}`}); r.Code != http.StatusBadRequest {
		t.Fatalf("PATCH with >120 rune name expected 400, got %d", r.Code)
	}

	// BDD-01: valid PATCH persists and GET /auth/me returns updated sanitized name
	if r := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/users/me", sess.Token, `{"name":"Alice\u200b Silva"}`}); r.Code != http.StatusOK {
		t.Fatalf("valid PATCH expected 200, got %d: %s", r.Code, r.Body.String())
	}
	me := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/auth/me", sess.Token, ""})
	if me.Code != http.StatusOK || !strings.Contains(me.Body.String(), `"name":"Alice Silva"`) {
		t.Fatalf("GET /auth/me expected persisted Alice Silva, got %d: %s", me.Code, me.Body.String())
	}

	// BDD-03: sync-github-name without connected GitHub -> 400
	if r := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/users/me/sync-github-name", sess.Token, ""}); r.Code != http.StatusBadRequest {
		t.Fatalf("sync-github-name without connection expected 400, got %d", r.Code)
	}

	// Connect GitHub and test sync-github-name success
	cStart := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/auth/oauth/github/start?mode=connect", sess.Token, ""})
	var cBody struct{ State string `json:"state"` }
	_ = json.Unmarshal(cStart.Body.Bytes(), &cBody)
	if r := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/oauth/github/exchange", sess.Token, `{"code":"c1","state":"` + cBody.State + `"}`}); r.Code != http.StatusOK {
		t.Fatalf("connect failed: %d %s", r.Code, r.Body.String())
	}
	synced := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/users/me/sync-github-name", sess.Token, ""})
	if synced.Code != http.StatusOK || !strings.Contains(synced.Body.String(), `"name":"Carlos Silva"`) {
		t.Fatalf("sync-github-name expected Carlos Silva, got %d: %s", synced.Code, synced.Body.String())
	}
}
