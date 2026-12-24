package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestGitHubConfigureAntiIDORAndNoSecretLeak(t *testing.T) {
	srv, _, _ := setupTestServer(t)

	regA := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"A","email":"gha@unb.br","password":"password123","role":"MANAGER"}`})
	regB := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"B","email":"ghb@unb.br","password":"password123","role":"MANAGER"}`})
	var sessA, sessB struct{ Token string `json:"token"` }
	_ = json.Unmarshal(regA.Body.Bytes(), &sessA)
	_ = json.Unmarshal(regB.Body.Bytes(), &sessB)

	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", sessA.Token, `{"id":"p1","name":"TCC2","target_days":20}`})

	// UserB (not a member of p1) blocked with 403
	idor := doJSON(srv, jsonReq{http.MethodPut, "/api/v1/projects/p1/github", sessB.Token, `{"repo_owner":"carlinn1","repo_name":"TCC-01"}`})
	if idor.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-member configuring github, got %d", idor.Code)
	}

	// UserA configures GitHub with secret PAT -> 200 and PAT never returned in JSON
	ok := doJSON(srv, jsonReq{http.MethodPut, "/api/v1/projects/p1/github", sessA.Token, `{"repo_owner":"carlinn1","repo_name":"TCC-01","access_token":"ghp_secret_999"}`})
	if ok.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", ok.Code, ok.Body.String())
	}
	if strings.Contains(ok.Body.String(), "ghp_secret_999") {
		t.Fatalf("secret access_token leaked in response: %s", ok.Body.String())
	}
}
