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
