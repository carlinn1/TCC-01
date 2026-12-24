package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGitHubReposListImportAndDerivedRoles(t *testing.T) {
	mockGH := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/oauth/access_token":
			writeJSON(w, http.StatusOK, map[string]string{"access_token": "gho_repo_test_token"})
		case "/user":
			writeJSON(w, http.StatusOK, map[string]any{"id": 777, "login": "carlinn1", "name": "Carlos"})
		case "/user/emails":
			writeJSON(w, http.StatusOK, []map[string]any{{"email": "carlos@unb.br", "primary": true, "verified": true}})
		case "/user/repos":
			writeJSON(w, http.StatusOK, []map[string]any{
				{"id": 1, "name": "TCC-01", "full_name": "carlinn1/TCC-01", "description": "Gêmeo Digital", "owner": map[string]string{"login": "carlinn1"}, "permissions": map[string]bool{"admin": true, "push": true, "pull": true}},
				{"id": 2, "name": "lib-x", "full_name": "org/lib-x", "owner": map[string]string{"login": "org"}, "permissions": map[string]bool{"admin": false, "push": true, "pull": true}},
				{"id": 3, "name": "docs-ro", "full_name": "org/docs-ro", "owner": map[string]string{"login": "org"}, "permissions": map[string]bool{"admin": false, "push": false, "pull": true}},
			})
		case "/repos/carlinn1/TCC-01":
			writeJSON(w, http.StatusOK, map[string]any{
				"id": 1, "name": "TCC-01", "full_name": "carlinn1/TCC-01", "owner": map[string]string{"login": "carlinn1"},
				"permissions": map[string]bool{"admin": true, "push": true, "pull": true},
			})
		case "/repos/carlinn1/TCC-01/issues":
			writeJSON(w, http.StatusOK, []map[string]any{
				{"number": 10, "title": "Implementar OAuth", "state": "open"},
				{"number": 11, "title": "PR ignorado", "state": "open", "pull_request": map[string]string{"url": "https://api.github.com/pr/11"}},
			})
		case "/repos/carlinn1/TCC-01/collaborators":
			writeJSON(w, http.StatusOK, []map[string]any{
				{"login": "carlinn1", "avatar_url": "https://avatars.githubusercontent.com/u/777", "permissions": map[string]bool{"admin": true, "push": true}},
				{"login": "dev-col", "avatar_url": "", "permissions": map[string]bool{"admin": false, "push": true}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockGH.Close()

	srv, _, _ := setupTestServer(t)
	srv.oauth = OAuthConfig{
		AppBaseURL:         "http://localhost:3000",
		GitHubClientID:     "gh-cid",
		GitHubClientSecret: "gh-csec",
		GitHubAuthBaseURL:  mockGH.URL,
		GitHubAPIBaseURL:   mockGH.URL,
		StateSecret:        "test-state-secret-32-bytes-12345",
		HTTPClient:         mockGH.Client(),
	}

	// Sign in via GitHub OAuth to store encrypted token
	start := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/auth/oauth/github/start", "", ""})
	var st struct{ State string `json:"state"` }
	_ = json.Unmarshal(start.Body.Bytes(), &st)
	ex := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/oauth/github/exchange", "", `{"code":"c1","state":"` + st.State + `"}`})
	var sess struct{ Token string `json:"token"` }
	_ = json.Unmarshal(ex.Body.Bytes(), &sess)

	// 1. List repositories -> 3 repos with MANAGER, DEVELOPER, AUDITOR
	reposRec := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/github/repositories", sess.Token, ""})
	if reposRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on list repos, got %d: %s", reposRec.Code, reposRec.Body.String())
	}
	var repos []GitHubRepoSummary
	_ = json.Unmarshal(reposRec.Body.Bytes(), &repos)
	if len(repos) != 3 || repos[0].DerivedRole != "MANAGER" || repos[1].DerivedRole != "DEVELOPER" || repos[2].DerivedRole != "AUDITOR" {
		t.Fatalf("unexpected derived roles: %+v", repos)
	}

	// 2. Path traversal blocked (GF-02)
	badImp := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/github/repositories/import", sess.Token, `{"repo_owner":"..","repo_name":"TCC-01","target_days":20}`})
	if badImp.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on path traversal, got %d", badImp.Code)
	}

	// 3. Import specific repository -> creates project, derives MANAGER role, imports 1 issue (ignoring PR)
	imp := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/github/repositories/import", sess.Token, `{"repo_owner":"carlinn1","repo_name":"TCC-01","target_days":25}`})
	if imp.Code != http.StatusCreated {
		t.Fatalf("expected 201 on import, got %d: %s", imp.Code, imp.Body.String())
	}
	var impBody struct {
		Project       struct{ ID string `json:"id"` } `json:"project"`
		DerivedRole   string                          `json:"derived_role"`
		ImportedTasks int                             `json:"imported_tasks"`
	}
	_ = json.Unmarshal(imp.Body.Bytes(), &impBody)
	if impBody.DerivedRole != "MANAGER" || impBody.ImportedTasks != 1 || impBody.Project.ID == "" {
		t.Fatalf("unexpected import result: %+v", impBody)
	}

	// 4. Collaborators endpoint accessible to project MANAGER
	collabRec := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/" + impBody.Project.ID + "/github/collaborators", sess.Token, ""})
	if collabRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on collaborators, got %d: %s", collabRec.Code, collabRec.Body.String())
	}
}
