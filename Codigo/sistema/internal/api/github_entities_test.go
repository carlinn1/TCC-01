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
	"github.com/carlinn1/tcc-sistema/internal/githubsync"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

func seedP1Project(t *testing.T) (*Server, string, string, string) {
	t.Helper()
	srv, _, _ := setupTestServer(t)
	ctx := context.Background()
	mgr, _ := srv.users.CreateUser(ctx, storage.UserRecord{ID: "u-mgr", Name: "Carlos", Email: "c@t.test", Role: auth.RoleManager})
	outsider, _ := srv.users.CreateUser(ctx, storage.UserRecord{ID: "u-out", Name: "Outsider", Email: "o@t.test", Role: auth.RoleAuditor})
	projID := "proj-p1-sim"
	srv.store.mu.Lock()
	srv.store.projects[projID] = domain.Project{ID: projID, Name: "Repo P1", TargetDays: 10, CRev: 0.8, Lambda: 4}
	srv.store.tasks[projID] = []domain.Task{
		{ID: "tA", ProjectID: projID, ExternalKey: "#1", TitleSanitized: "Task A", TO: 2, TM: 2, TP: 2, Status: domain.StatusTodo},
		{ID: "tB", ProjectID: projID, ExternalKey: "#2", TitleSanitized: "Task B", TO: 1, TM: 2, TP: 4, Status: domain.StatusTodo, NeedsEstimate: true},
		{ID: "tC", ProjectID: projID, ExternalKey: "#3", TitleSanitized: "Task C", TO: 3, TM: 3, TP: 3, Status: domain.StatusTodo},
	}
	srv.store.deps[projID] = []domain.Dependency{
		{ProjectID: projID, PredID: "tA", SuccID: "tB"},
		{ProjectID: projID, PredID: "tB", SuccID: "tC"},
	}
	srv.store.pullRequests[projID] = []StoredPullRequest{
		{PullRequestRecord: githubsync.PullRequestRecord{Number: 10, Title: "PR stalled", State: "OPEN_REVIEW", AuthorLogin: "dev1", UpdatedAt: time.Now().Add(-96 * time.Hour)}},
	}
	srv.store.commits[projID] = []StoredCommit{
		{CommitRecord: githubsync.CommitRecord{SHA: "abc123", AuthorLogin: "dev1", MessageSanitized: "fix: orphan", Branch: "main", CommittedAt: time.Now()}},
	}
	srv.store.mu.Unlock()
	_ = srv.users.UpsertProjectMember(ctx, storage.ProjectMember{ProjectID: projID, UserID: mgr.ID, Role: auth.RoleManager}, mgr.ID)
	mgrTok, _ := srv.verifier.SignHS256(auth.Claims{Sub: mgr.ID, Role: auth.RoleManager, Exp: time.Now().Add(time.Hour).Unix()})
	outTok, _ := srv.verifier.SignHS256(auth.Claims{Sub: outsider.ID, Role: auth.RoleAuditor, Exp: time.Now().Add(time.Hour).Unix()})
	return srv, projID, mgrTok, outTok
}

func TestP1AntiIDOROnNewRoutes(t *testing.T) {
	srv, projID, _, outTok := seedP1Project(t)
	for _, path := range []string{"/activity", "/pull-requests", "/commits", "/ci-runs", "/unlinked", "/simulations/history", "/milestones", "/bottlenecks"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+projID+path, nil)
		req.Header.Set("Authorization", "Bearer "+outTok)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for outsider on %s, got %d", path, rec.Code)
		}
	}
}

func TestNeedsEstimateSimulationBlocksOfficialAndExcludesPartial(t *testing.T) {
	srv, projID, mgrTok, _ := seedP1Project(t)
	simPath := "/api/v1/projects/" + projID + "/simulations"
	histPath := "/api/v1/projects/" + projID + "/simulations/history"

	if rec := doJSON(srv, jsonReq{http.MethodPost, simPath, mgrTok, ""}); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 incomplete_forecast, got %d: %s", rec.Code, rec.Body.String())
	}
	partRec := doJSON(srv, jsonReq{http.MethodPost, simPath, mgrTok, `{"allow_partial":true}`})
	if partRec.Code != http.StatusOK {
		t.Fatalf("expected 200 partial preview, got %d: %s", partRec.Code, partRec.Body.String())
	}
	var partResp map[string]any
	_ = json.Unmarshal(partRec.Body.Bytes(), &partResp)
	if partResp["is_partial"] != true {
		t.Fatalf("expected is_partial=true, got %v", partResp["is_partial"])
	}
	var hist []SimulationHistoryEntry
	_ = json.Unmarshal(doJSON(srv, jsonReq{http.MethodGet, histPath, mgrTok, ""}).Body.Bytes(), &hist)
	if len(hist) != 0 {
		t.Fatalf("partial preview must NOT appear in history, got %d", len(hist))
	}
}

func TestOfficialSimulationRecordedAfterEstimate(t *testing.T) {
	srv, projID, mgrTok, _ := seedP1Project(t)
	eBody, _ := json.Marshal(map[string]any{"t_o": 1, "t_m": 2, "t_p": 3})
	reqEst := httptest.NewRequest(http.MethodPatch, "/api/v1/projects/"+projID+"/tasks/tB/estimate", bytes.NewReader(eBody))
	reqEst.Header.Set("Authorization", "Bearer "+mgrTok)
	recEst := httptest.NewRecorder()
	srv.ServeHTTP(recEst, reqEst)
	if recEst.Code != http.StatusOK {
		t.Fatalf("expected 200 updating estimate, got %d", recEst.Code)
	}
	if rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/" + projID + "/simulations", mgrTok, ""}); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 official simulation after estimate, got %d", rec.Code)
	}
	var hist []SimulationHistoryEntry
	_ = json.Unmarshal(doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/" + projID + "/simulations/history", mgrTok, ""}).Body.Bytes(), &hist)
	if len(hist) != 1 {
		t.Fatalf("expected 1 official history entry, got %d", len(hist))
	}
}
