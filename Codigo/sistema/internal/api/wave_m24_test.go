package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/githubsync"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

const validTinyPNGDataURL = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

func seedOwnerScenario(t *testing.T) (*Server, string, string, string, string) {
	t.Helper()
	srv, _, _ := setupTestServer(t)
	ctx := context.Background()
	owner, _ := srv.users.CreateUser(ctx, storage.UserRecord{ID: "u-owner", Name: "Carlos", Email: "carlos@t.test", Role: auth.RoleManager, GitHubUsername: "carlinn1"})
	coMgr, _ := srv.users.CreateUser(ctx, storage.UserRecord{ID: "u-comgr", Name: "Paulo", Email: "paulo@t.test", Role: auth.RoleManager, GitHubUsername: "paulocerqr"})
	projID := "proj-m24"
	srv.store.mu.Lock()
	srv.store.projects[projID] = domain.Project{ID: projID, Name: "carlinn1/TCC-01", TargetDays: 30, CRev: 0.8, Lambda: 4}
	srv.store.github[projID] = storedGitHubIntegration{RepoOwner: "carlinn1", RepoName: "TCC-01"}
	srv.store.commits[projID] = []StoredCommit{
		{CommitRecord: githubsync.CommitRecord{SHA: "s1", AuthorLogin: "carlinn1", MessageSanitized: "fix: filter search", Branch: "main", CommittedAt: time.Now()}},
	}
	srv.store.mu.Unlock()
	_ = srv.users.UpsertProjectMember(ctx, storage.ProjectMember{ProjectID: projID, UserID: owner.ID, Name: owner.Name, Email: owner.Email, Role: auth.RoleManager, GitHubUsername: owner.GitHubUsername}, owner.ID)
	_ = srv.users.UpsertProjectMember(ctx, storage.ProjectMember{ProjectID: projID, UserID: coMgr.ID, Name: coMgr.Name, Email: coMgr.Email, Role: auth.RoleManager, GitHubUsername: coMgr.GitHubUsername}, owner.ID)
	ownerTok, _ := srv.verifier.SignHS256(auth.Claims{Sub: owner.ID, Role: auth.RoleManager, Exp: time.Now().Add(time.Hour).Unix()})
	coMgrTok, _ := srv.verifier.SignHS256(auth.Claims{Sub: coMgr.ID, Role: auth.RoleManager, Exp: time.Now().Add(time.Hour).Unix()})
	return srv, projID, ownerTok, coMgrTok, owner.ID
}

func TestRepoOwnerCannotBeRemovedOrDemoted(t *testing.T) {
	srv, projID, _, coMgrTok, ownerID := seedOwnerScenario(t)
	if r := doJSON(srv, jsonReq{http.MethodDelete, "/api/v1/projects/" + projID + "/members/" + ownerID, coMgrTok, ""}); r.Code != http.StatusForbidden {
		t.Fatalf("expected 403 removing repo owner, got %d: %s", r.Code, r.Body.String())
	}
	if r := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/" + projID + "/members", coMgrTok, `{"email":"carlos@t.test","role":"AUDITOR"}`}); r.Code != http.StatusForbidden {
		t.Fatalf("expected 403 demoting repo owner, got %d: %s", r.Code, r.Body.String())
	}
}

func TestProjectIconRBACAndValidation(t *testing.T) {
	srv, projID, ownerTok, _, _ := seedOwnerScenario(t)
	ctx := context.Background()
	aud, _ := srv.users.CreateUser(ctx, storage.UserRecord{ID: "u-aud", Name: "Aud", Email: "a@t.test", Role: auth.RoleAuditor})
	_ = srv.users.UpsertProjectMember(ctx, storage.ProjectMember{ProjectID: projID, UserID: aud.ID, Role: auth.RoleAuditor}, "u-owner")
	audTok, _ := srv.verifier.SignHS256(auth.Claims{Sub: aud.ID, Role: auth.RoleAuditor, Exp: time.Now().Add(time.Hour).Unix()})

	if r := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/projects/" + projID + "/icon", audTok, `{"icon_data_url":"` + validTinyPNGDataURL + `"}`}); r.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for AUDITOR updating icon, got %d", r.Code)
	}
	if r := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/projects/" + projID + "/icon", ownerTok, `{"icon_data_url":"data:image/svg+xml;base64,PHN2Zz4="}`}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for SVG icon, got %d", r.Code)
	}
	if r := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/projects/" + projID + "/icon", ownerTok, `{"icon_data_url":"` + validTinyPNGDataURL + `"}`}); r.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid PNG icon, got %d: %s", r.Code, r.Body.String())
	}
	if r := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/projects/" + projID + "/icon", ownerTok, `{"icon_data_url":""}`}); r.Code != http.StatusOK {
		t.Fatalf("expected 200 resetting icon, got %d", r.Code)
	}
}

func TestDeleteNotificationAntiIDORAndActivityQuerySearch(t *testing.T) {
	srv, projID, ownerTok, coMgrTok, _ := seedOwnerScenario(t)
	notifRec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/" + projID + "/invites", ownerTok, `{"email":"paulo@t.test","role":"AUDITOR"}`})
	if notifRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 inviting AUDITOR by email, got %d: %s", notifRec.Code, notifRec.Body.String())
	}
	var notif ProjectNotification
	_ = json.Unmarshal(notifRec.Body.Bytes(), &notif)
	if r := doJSON(srv, jsonReq{http.MethodDelete, "/api/v1/notifications/" + notif.ID, ownerTok, ""}); r.Code != http.StatusForbidden {
		t.Fatalf("expected 403 deleting another user's notification, got %d", r.Code)
	}
	if r := doJSON(srv, jsonReq{http.MethodDelete, "/api/v1/notifications/" + notif.ID, coMgrTok, ""}); r.Code != http.StatusOK {
		t.Fatalf("expected 200 deleting own notification, got %d", r.Code)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+projID+"/activity?type=COMMIT&q=fix", nil)
	req.Header.Set("Authorization", "Bearer "+ownerTok)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	var items []ActivityItem
	_ = json.Unmarshal(rec.Body.Bytes(), &items)
	if len(items) != 1 || items[0].Type != "COMMIT" {
		t.Fatalf("expected 1 commit matching q=fix, got %+v", items)
	}
}

func TestLinkUnlinkedAndPreserveEstimates(t *testing.T) {
	srv, projID, ownerTok, _, _ := seedOwnerScenario(t)
	if r := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/" + projID + "/unlinked/link", ownerTok, `{"kind":"commit","ref":"missing-sha","task_id":"t1"}`}); r.Code != http.StatusNotFound {
		t.Fatalf("expected 404 linking nonexistent commit, got %d", r.Code)
	}
	if r := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/" + projID + "/unlinked/link", ownerTok, `{"kind":"commit","ref":"s1","task_id":"t1"}`}); r.Code != http.StatusOK {
		t.Fatalf("expected 200 linking existing commit, got %d: %s", r.Code, r.Body.String())
	}
	srv.store.mu.Lock()
	srv.store.tasks[projID] = []domain.Task{{ID: "t1", ProjectID: projID, ExternalKey: "#1", TO: 2, TM: 5, TP: 8, NeedsEstimate: false}}
	srv.store.mu.Unlock()
	preserved, err := srv.preserveCalibratedEstimates(context.Background(), projID, []domain.Task{{ID: "t1", ProjectID: projID, ExternalKey: "#1", TO: 1, TM: 2, TP: 4, NeedsEstimate: true}})
	if err != nil || preserved[0].NeedsEstimate || preserved[0].TM != 5 {
		t.Fatalf("expected calibrated estimate preserved, got err=%v task=%+v", err, preserved[0])
	}
}
