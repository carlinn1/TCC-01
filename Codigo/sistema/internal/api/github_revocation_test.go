package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

func TestGitHubRevocationAndInviteGuard(t *testing.T) {
	collabs := []map[string]any{
		{"login": "carlinn1", "avatar_url": "", "permissions": map[string]bool{"admin": true, "maintain": true, "push": true}},
	}
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(collabs)
	}))
	defer ghSrv.Close()

	srv, _, _ := setupTestServer(t)
	srv.oauth.GitHubAPIBaseURL = ghSrv.URL
	encTok, _ := srv.sealer.Encrypt("gho_test_token")
	ctx := context.Background()

	mgr, err := srv.users.CreateUser(ctx, storage.UserRecord{
		ID: "u-mgr", Name: "Carlos", Email: "carlos@t.test", Role: auth.RoleManager,
		GitHubUsername: "carlinn1", GitHubTokenEnc: encTok,
	})
	if err != nil {
		t.Fatalf("create manager: %v", err)
	}
	dev, err := srv.users.CreateUser(ctx, storage.UserRecord{
		ID: "u-dev", Name: "Paulo", Email: "paulo@t.test", Role: auth.RoleDeveloper,
		GitHubUsername: "paulocerqr",
	})
	if err != nil {
		t.Fatalf("create dev: %v", err)
	}

	projID := "proj-revoke-1"
	srv.store.mu.Lock()
	srv.store.projects[projID] = domain.Project{ID: projID, Name: "carlinn1/TCC-01", TargetDays: 30, CRev: 0.8, Lambda: 4}
	srv.store.github[projID] = storedGitHubIntegration{RepoOwner: "carlinn1", RepoName: "TCC-01", AccessTokenEnc: encTok}
	srv.store.mu.Unlock()
	_ = srv.users.UpsertProjectMember(ctx, storage.ProjectMember{ProjectID: projID, UserID: mgr.ID, Name: mgr.Name, Email: mgr.Email, Role: auth.RoleManager, GitHubUsername: mgr.GitHubUsername}, mgr.ID)
	_ = srv.users.UpsertProjectMember(ctx, storage.ProjectMember{ProjectID: projID, UserID: dev.ID, Name: dev.Name, Email: dev.Email, Role: auth.RoleDeveloper, GitHubUsername: dev.GitHubUsername}, mgr.ID)

	mgrTok, _ := srv.verifier.SignHS256(auth.Claims{Sub: mgr.ID, Role: auth.RoleManager, Exp: time.Now().Add(time.Hour).Unix()})

	// 1. Listing collaborators reconciles removals (paulocerqr is absent in GitHub response)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+projID+"/github/collaborators", nil)
	req.Header.Set("Authorization", "Bearer "+mgrTok)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 listing collaborators, got %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := srv.users.GetMemberRole(ctx, projID, dev.ID); err == nil {
		t.Fatalf("expected paulocerqr to be removed from project_members after leaving GitHub")
	}
	if _, err := srv.users.GetMemberRole(ctx, projID, mgr.ID); err != nil {
		t.Fatalf("expected manager carlinn1 to remain in project_members")
	}

	// 2. Empty collaborators list must NOT remove remaining members (safety guard)
	collabs = []map[string]any{}
	reqEmpty := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+projID+"/github/collaborators", nil)
	reqEmpty.Header.Set("Authorization", "Bearer "+mgrTok)
	recEmpty := httptest.NewRecorder()
	srv.ServeHTTP(recEmpty, reqEmpty)
	if _, err := srv.users.GetMemberRole(ctx, projID, mgr.ID); err != nil {
		t.Fatalf("empty GitHub response must NOT orphan the project")
	}

	// 3. Re-inviting paulocerqr while NOT a GitHub collaborator must return 403
	collabs = []map[string]any{
		{"login": "carlinn1", "avatar_url": "", "permissions": map[string]bool{"admin": true, "maintain": true, "push": true}},
	}
	body, _ := json.Marshal(map[string]any{"github_username": "paulocerqr", "role": "DEVELOPER"})
	reqInv := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+projID+"/invites", bytes.NewReader(body))
	reqInv.Header.Set("Authorization", "Bearer "+mgrTok)
	recInv := httptest.NewRecorder()
	srv.ServeHTTP(recInv, reqInv)
	if recInv.Code != http.StatusForbidden {
		t.Fatalf("expected 403 inviting non-collaborator, got %d: %s", recInv.Code, recInv.Body.String())
	}

	// 4. Once paulocerqr is back on GitHub, inviting succeeds (201)
	collabs = append(collabs, map[string]any{"login": "paulocerqr", "avatar_url": "", "permissions": map[string]bool{"push": true}})
	body2, _ := json.Marshal(map[string]any{"github_username": "paulocerqr", "role": "DEVELOPER"})
	reqInv2 := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+projID+"/invites", bytes.NewReader(body2))
	reqInv2.Header.Set("Authorization", "Bearer "+mgrTok)
	recInv2 := httptest.NewRecorder()
	srv.ServeHTTP(recInv2, reqInv2)
	if recInv2.Code != http.StatusCreated {
		t.Fatalf("expected 201 inviting active GitHub collaborator, got %d: %s", recInv2.Code, recInv2.Body.String())
	}
}
