package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/githubsync"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

func newMockDetailServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/org/priv/issues/42":
			_ = json.NewEncoder(w).Encode(map[string]any{"title": "Secret Issue", "state": "open", "body": "Details\nmail@priv.test", "user": map[string]string{"login": "carlinn1"}})
		case "/repos/org/priv/issues/42/comments":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"user": map[string]string{"login": "bob"}, "body": "Nice work", "created_at": time.Now().UTC()}})
		case "/repos/org/priv/pulls/7":
			_ = json.NewEncoder(w).Encode(map[string]any{"title": "PR Title", "state": "open", "body": "PR desc", "user": map[string]string{"login": "carlinn1"}})
		case "/repos/org/priv/pulls/7/files":
			bigPatch := strings.Repeat("+line\n", 450)
			_ = json.NewEncoder(w).Encode([]map[string]any{{"filename": "big.go", "status": "added", "additions": 450, "deletions": 0, "patch": bigPatch}})
		case "/repos/org/priv/actions/runs/99":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "CI Build", "conclusion": "success", "status": "completed"})
		case "/repos/org/priv/actions/runs/99/jobs":
			_ = json.NewEncoder(w).Encode(map[string]any{"jobs": []map[string]any{{"name": "test", "status": "completed", "conclusion": "success"}}})
		case "/repos/org/priv/commits/abcdef1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sha": "abcdef1", "commit": map[string]any{"message": "fix: bug\nCo-authored-by: X <x@y.com>", "author": map[string]any{"date": time.Now().UTC()}},
				"files": []map[string]any{{"filename": "main.go", "status": "modified", "additions": 2, "deletions": 1, "patch": "+ok\n-old"}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestActivityDetailAuditorAndSecurityGuards(t *testing.T) {
	ghMock := newMockDetailServer(t)
	defer ghMock.Close()
	srv, _, _ := setupTestServer(t)
	cli, err := githubsync.NewClient(ghMock.URL, 5*time.Second)
	if err != nil {
		t.Fatalf("new github client: %v", err)
	}
	srv.ghSyncer = cli
	ctx := context.Background()
	aud, _ := srv.users.CreateUser(ctx, storage.UserRecord{ID: "u-prof", Name: "Professor", Email: "prof@unb.br", Role: auth.RoleAuditor})
	out, _ := srv.users.CreateUser(ctx, storage.UserRecord{ID: "u-out", Name: "Out", Email: "out@t.test", Role: auth.RoleAuditor})
	encTok, _ := srv.sealer.Encrypt("gho_secret_owner_tok")
	srv.store.mu.Lock()
	srv.store.github["p-priv"] = storedGitHubIntegration{RepoOwner: "org", RepoName: "priv", AccessTokenEnc: encTok}
	srv.store.mu.Unlock()
	_ = srv.users.UpsertProjectMember(ctx, storage.ProjectMember{ProjectID: "p-priv", UserID: aud.ID, Role: auth.RoleAuditor}, aud.ID)
	audTok, _ := srv.verifier.SignHS256(auth.Claims{Sub: aud.ID, Role: auth.RoleAuditor, Exp: time.Now().Add(time.Hour).Unix()})
	outTok, _ := srv.verifier.SignHS256(auth.Claims{Sub: out.ID, Role: auth.RoleAuditor, Exp: time.Now().Add(time.Hour).Unix()})

	// Outsider blocked (403)
	if r := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p-priv/activity/detail?type=ISSUE&id=42", outTok, ""}); r.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for outsider, got %d", r.Code)
	}
	// Path traversal blocked (400)
	if r := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p-priv/activity/detail?type=ISSUE&id=../secret", audTok, ""}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid id, got %d", r.Code)
	}
	// AUDITOR reads private issue using project token (200)
	iss := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p-priv/activity/detail?type=ISSUE&id=42", audTok, ""})
	if iss.Code != http.StatusOK || strings.Contains(iss.Body.String(), "mail@priv.test") || !strings.Contains(iss.Body.String(), "Nice work") {
		t.Fatalf("unexpected issue detail: code=%d body=%s", iss.Code, iss.Body.String())
	}
	// AUDITOR reads commit diff sanitized (200)
	cm := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p-priv/activity/detail?type=COMMIT&id=abcdef1", audTok, ""})
	if cm.Code != http.StatusOK || strings.Contains(cm.Body.String(), "Co-authored-by") || !strings.Contains(cm.Body.String(), "main.go") {
		t.Fatalf("unexpected commit detail: code=%d body=%s", cm.Code, cm.Body.String())
	}
	// AUDITOR reads PR with truncated patch (200)
	pr := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p-priv/activity/detail?type=PR&id=7", audTok, ""})
	if pr.Code != http.StatusOK || !strings.Contains(pr.Body.String(), `"truncated":true`) {
		t.Fatalf("expected truncated PR patch, code=%d body=%s", pr.Code, pr.Body.String())
	}
	// AUDITOR reads CI run and jobs (200)
	ci := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p-priv/activity/detail?type=CI&id=99", audTok, ""})
	if ci.Code != http.StatusOK || !strings.Contains(ci.Body.String(), "CI Build") || !strings.Contains(ci.Body.String(), `"test"`) {
		t.Fatalf("unexpected CI detail: code=%d body=%s", ci.Code, ci.Body.String())
	}
	// Corrupted encrypted token fails closed (500)
	srv.store.mu.Lock()
	srv.store.github["p-bad"] = storedGitHubIntegration{RepoOwner: "org", RepoName: "priv", AccessTokenEnc: "corrupted-ciphertext"}
	srv.store.mu.Unlock()
	_ = srv.users.UpsertProjectMember(ctx, storage.ProjectMember{ProjectID: "p-bad", UserID: aud.ID, Role: auth.RoleAuditor}, aud.ID)
	if r := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p-bad/activity/detail?type=ISSUE&id=42", audTok, ""}); r.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 for corrupted token, got %d", r.Code)
	}
	// Missing integration returns 404
	_ = srv.users.UpsertProjectMember(ctx, storage.ProjectMember{ProjectID: "p-none", UserID: aud.ID, Role: auth.RoleAuditor}, aud.ID)
	if r := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p-none/activity/detail?type=ISSUE&id=42", audTok, ""}); r.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing integration, got %d", r.Code)
	}
}
