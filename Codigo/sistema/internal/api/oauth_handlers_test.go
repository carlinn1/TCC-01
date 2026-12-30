package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func setupOAuthTestServer(t *testing.T, ghVerified, googleVerified bool) (*Server, *httptest.Server) {
	t.Helper()
	mockProvider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/oauth/access_token":
			writeJSON(w, http.StatusOK, map[string]string{"access_token": "gho_super_secret_token"})
		case "/user":
			writeJSON(w, http.StatusOK, map[string]any{"id": 4242, "login": "carlinn1", "name": "Carlos Silva"})
		case "/user/emails":
			writeJSON(w, http.StatusOK, []map[string]any{{"email": "carlos@unb.br", "primary": true, "verified": ghVerified}})
		case "/google/token":
			writeJSON(w, http.StatusOK, map[string]string{"access_token": "goog_secret_token"})
		case "/google/userinfo":
			writeJSON(w, http.StatusOK, map[string]any{"sub": "g-sub-999", "email": "carlos@unb.br", "email_verified": googleVerified, "name": "Carlos Google"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(mockProvider.Close)

	srv, _, _ := setupTestServer(t)
	srv.oauth = OAuthConfig{
		AppBaseURL:         "http://localhost:3000",
		GitHubClientID:     "gh-cid",
		GitHubClientSecret: "gh-csec",
		GitHubAuthBaseURL:  mockProvider.URL,
		GitHubAPIBaseURL:   mockProvider.URL,
		GoogleClientID:     "g-cid",
		GoogleClientSecret: "g-csec",
		GoogleAuthURL:      mockProvider.URL + "/google/auth",
		GoogleTokenURL:     mockProvider.URL + "/google/token",
		GoogleUserInfoURL:  mockProvider.URL + "/google/userinfo",
		StateSecret:        "test-oauth-state-secret-32-bytes",
		HTTPClient:         mockProvider.Client(),
	}
	return srv, mockProvider
}

func TestOAuthGitHubLoginPopulatesUsernameAndNeverLeaksToken(t *testing.T) {
	srv, _ := setupOAuthTestServer(t, true, true)

	bad := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/oauth/github/exchange", "", `{"code":"abc","state":"tampered.sig"}`})
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on tampered state, got %d", bad.Code)
	}

	start := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/auth/oauth/github/start", "", ""})
	if start.Code != http.StatusOK {
		t.Fatalf("expected 200 on github start, got %d: %s", start.Code, start.Body.String())
	}
	var startBody struct {
		AuthURL string `json:"auth_url"`
		State   string `json:"state"`
	}
	_ = json.Unmarshal(start.Body.Bytes(), &startBody)
	if !strings.Contains(startBody.AuthURL, "redirect_uri=http%3A%2F%2Flocalhost%3A3000%2Fauth%2Fgithub%2Fcallback") {
		t.Fatalf("unexpected redirect_uri in auth_url: %s", startBody.AuthURL)
	}
	// GF-03a: mode=login MUST NOT request write project scope (least privilege)
	if strings.Contains(startBody.AuthURL, "project") {
		t.Fatalf("GF-03a violation: mode=login must not include project scope, got %s", startBody.AuthURL)
	}

	ex := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/oauth/github/exchange", "", `{"code":"gh-code-1","state":"` + startBody.State + `"}`})
	if ex.Code != http.StatusOK {
		t.Fatalf("expected 200 on github exchange, got %d: %s", ex.Code, ex.Body.String())
	}
	if strings.Contains(ex.Body.String(), "gho_super_secret_token") {
		t.Fatalf("GF-03 violation: raw github oauth token leaked in response")
	}
	var sess struct {
		Token string `json:"token"`
		User  struct {
			GitHubUsername  string `json:"github_username"`
			GitHubConnected bool   `json:"github_connected"`
		} `json:"user"`
	}
	_ = json.Unmarshal(ex.Body.Bytes(), &sess)
	if sess.Token == "" || sess.User.GitHubUsername != "carlinn1" || !sess.User.GitHubConnected {
		t.Fatalf("expected jwt + carlinn1 + github_connected=true, got %+v", sess)
	}

	replay := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/oauth/github/exchange", "", `{"code":"gh-code-1","state":"` + startBody.State + `"}`})
	if replay.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on replayed oauth state, got %d", replay.Code)
	}
}

func TestOAuthConnectBindsToAuthenticatedUserAndRejectsUnverifiedEmail(t *testing.T) {
	srv, _ := setupOAuthTestServer(t, false, false)

	gStart := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/auth/oauth/google/start", "", ""})
	var gStartBody struct{ State string `json:"state"` }
	_ = json.Unmarshal(gStart.Body.Bytes(), &gStartBody)
	gEx := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/oauth/google/exchange", "", `{"code":"g-code","state":"` + gStartBody.State + `"}`})
	if gEx.Code != http.StatusForbidden {
		t.Fatalf("GF-02 violation: expected 403 for unverified google email, got %d", gEx.Code)
	}

	regA := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"UserA","email":"a@unb.br","password":"password123"}`})
	regB := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"UserB","email":"b@unb.br","password":"password123"}`})
	var sessA, sessB struct{ Token string `json:"token"` }
	_ = json.Unmarshal(regA.Body.Bytes(), &sessA)
	_ = json.Unmarshal(regB.Body.Bytes(), &sessB)

	cStart := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/auth/oauth/github/start?mode=connect", sessA.Token, ""})
	var cStartBody struct {
		AuthURL string `json:"auth_url"`
		State   string `json:"state"`
	}
	_ = json.Unmarshal(cStart.Body.Bytes(), &cStartBody)
	if !strings.Contains(cStartBody.AuthURL, "scope=read%3Auser+user%3Aemail+repo+project") {
		t.Fatalf("GF-03a violation: mode=connect must request project scope, got %s", cStartBody.AuthURL)
	}

	hijack := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/oauth/github/exchange", sessB.Token, `{"code":"gh-code","state":"` + cStartBody.State + `"}`})
	if hijack.Code != http.StatusForbidden {
		t.Fatalf("GF-01 violation: expected 403 when different user exchanges connect state, got %d", hijack.Code)
	}

	cStart2 := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/auth/oauth/github/start?mode=connect", sessA.Token, ""})
	var cStartBody2 struct{ State string `json:"state"` }
	_ = json.Unmarshal(cStart2.Body.Bytes(), &cStartBody2)
	okConnect := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/oauth/github/exchange", sessA.Token, `{"code":"gh-code","state":"` + cStartBody2.State + `"}`})
	if okConnect.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid github connect, got %d: %s", okConnect.Code, okConnect.Body.String())
	}

	// Linking same GitHub ID to UserB -> 409 Conflict (GF-02)
	cStartB := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/auth/oauth/github/start?mode=connect", sessB.Token, ""})
	var cStartBodyB struct{ State string `json:"state"` }
	_ = json.Unmarshal(cStartB.Body.Bytes(), &cStartBodyB)
	conflict := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/oauth/github/exchange", sessB.Token, `{"code":"gh-code","state":"` + cStartBodyB.State + `"}`})
	if conflict.Code != http.StatusConflict {
		t.Fatalf("GF-02 violation: expected 409 on duplicate github_id link, got %d", conflict.Code)
	}

	// GitHub unverified email on login -> 403 Forbidden (GF-02)
	ghStart := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/auth/oauth/github/start", "", ""})
	var ghStartBody struct{ State string `json:"state"` }
	_ = json.Unmarshal(ghStart.Body.Bytes(), &ghStartBody)
	ghUnv := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/oauth/github/exchange", "", `{"code":"gh-code","state":"` + ghStartBody.State + `"}`})
	if ghUnv.Code != http.StatusForbidden {
		t.Fatalf("GF-02 violation: expected 403 on unverified github email, got %d", ghUnv.Code)
	}

	// Connected github_username preserved on PATCH /api/v1/users/me (GF-04)
	patch := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/users/me", sessA.Token, `{"name":"UserA Renamed","github_username":"fake-override"}`})
	if patch.Code != http.StatusOK || !strings.Contains(patch.Body.String(), `"github_username":"carlinn1"`) {
		t.Fatalf("GF-04 violation: expected github_username=carlinn1 preserved, got %d: %s", patch.Code, patch.Body.String())
	}

	// Missing OAuth config -> 503 Service Unavailable (GF-06)
	unconfSrv, _, _ := setupTestServer(t)
	unconfSrv.oauth = OAuthConfig{}
	if rec := doJSON(unconfSrv, jsonReq{http.MethodGet, "/api/v1/auth/oauth/github/start", "", ""}); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("GF-06 violation: expected 503 when github oauth unconfigured, got %d", rec.Code)
	}
	if rec := doJSON(unconfSrv, jsonReq{http.MethodGet, "/api/v1/auth/oauth/google/start", "", ""}); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("GF-06 violation: expected 503 when google oauth unconfigured, got %d", rec.Code)
	}
}
