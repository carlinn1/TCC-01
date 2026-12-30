package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/githubsync"
)

type manageBoardSpy struct {
	mu             sync.Mutex
	ops            []string
	moves          []map[string]any
	hasNextItems   bool
	repoQueryCount int
	issueQueries   []string
}

func setupManageBoardsServer(t *testing.T) (*Server, map[string]string, *manageBoardSpy) {
	t.Helper()
	spy := &manageBoardSpy{}

	gql := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-OAuth-Scopes", "repo, project")
		var body struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		spy.mu.Lock()
		defer spy.mu.Unlock()
		switch {
		case strings.Contains(body.Query, "RepoProjects"):
			spy.repoQueryCount++
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"repository": map[string]any{
				"id": "R_1", "nameWithOwner": "carlinn1/tcc",
				"owner": map[string]any{"__typename": "User", "id": "U_1", "login": "carlinn1"},
				"projectsV2": map[string]any{"pageInfo": map[string]any{"hasNextPage": false}, "nodes": []map[string]any{{
					"id": "PVT_1", "number": 1, "title": "Board 1", "url": "https://github.com/u/p/1",
					"fields": map[string]any{"nodes": []map[string]any{{
						"id": "PVTSSF_1", "name": "Status",
						"options": []map[string]any{{"id": "opt_old_todo", "name": "Todo", "color": "GRAY"}, {"id": "opt_old_done", "name": "Done", "color": "GREEN"}},
					}}},
					"items": map[string]any{"pageInfo": map[string]any{"hasNextPage": spy.hasNextItems}, "nodes": []map[string]any{
						{"id": "PVTI_draft", "type": "DRAFT_ISSUE", "statusValue": map[string]any{"field": map[string]any{"id": "PVTSSF_1", "name": "Status"}, "optionId": "opt_old_todo", "name": "Todo"}, "content": map[string]any{"__typename": "DraftIssue", "id": "DI_1", "title": "Draft", "body": "Notes"}},
						{"id": "PVTI_iss", "type": "ISSUE", "statusValue": map[string]any{"field": map[string]any{"id": "PVTSSF_1", "name": "Status"}, "optionId": "opt_old_done", "name": "Done"}, "content": map[string]any{"__typename": "Issue", "id": "I_10", "number": 10, "title": "Issue 10", "body": "Original Issue Body", "url": "https://github.com/o/r/issues/10"}},
						{"id": "PVTI_pr", "type": "PULL_REQUEST", "content": map[string]any{"__typename": "PullRequest", "id": "PR_20", "number": 20, "title": "PR 20", "url": "https://github.com/o/r/pull/20"}},
					}},
				}}},
			}}})
		case strings.Contains(body.Query, "updateProjectV2DraftIssue"):
			spy.ops = append(spy.ops, "updateDraft")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"updateProjectV2DraftIssue": map[string]any{"draftIssue": map[string]any{"id": "DI_1"}}}})
		case strings.Contains(body.Query, "updateIssue"):
			spy.ops = append(spy.ops, "updateIssue")
			spy.issueQueries = append(spy.issueQueries, body.Query)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"updateIssue": map[string]any{"issue": map[string]any{"id": "I_10"}}}})
		case strings.Contains(body.Query, "convertProjectV2DraftIssueItemToIssue"):
			spy.ops = append(spy.ops, "convert")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"convertProjectV2DraftIssueItemToIssue": map[string]any{"item": map[string]any{"id": "PVTI_draft", "content": map[string]any{"id": "I_55", "number": 55, "title": "Draft\u200b", "body": "Notes\u200b", "state": "OPEN", "url": "https://github.com/o/r/issues/55"}}}}})
		case strings.Contains(body.Query, "archiveProjectV2Item"):
			spy.ops = append(spy.ops, "archive")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"archiveProjectV2Item": map[string]any{"item": map[string]any{"id": "PVTI_iss"}}}})
		case strings.Contains(body.Query, "deleteProjectV2Item"):
			spy.ops = append(spy.ops, "delete")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"deleteProjectV2Item": map[string]any{"deletedItemId": "PVTI_iss"}}})
		case strings.Contains(body.Query, "updateProjectV2Field"):
			spy.ops = append(spy.ops, "updateColumns")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"updateProjectV2Field": map[string]any{"projectV2Field": map[string]any{"options": []map[string]any{
				{"id": "opt_new_afazer", "name": "A fazer", "color": "BLUE"},
				{"id": "opt_new_feito", "name": "Concluído", "color": "GREEN"},
			}}}}})
		case strings.Contains(body.Query, "updateProjectV2ItemFieldValue"):
			spy.ops = append(spy.ops, "move")
			spy.moves = append(spy.moves, body.Variables)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"updateProjectV2ItemFieldValue": map[string]any{"projectV2Item": map[string]any{"id": body.Variables["itemId"]}}}})
		case strings.Contains(body.Query, "updateProjectV2"):
			spy.ops = append(spy.ops, "updateBoard")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"updateProjectV2": map[string]any{"projectV2": map[string]any{"id": "PVT_1", "number": 1, "title": "Novo", "shortDescription": "Desc", "url": "https://github.com/u/p/1", "closed": false}}}})
		case strings.Contains(body.Query, "unlinkProjectV2FromRepository"):
			spy.ops = append(spy.ops, "unlink")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"unlinkProjectV2FromRepository": map[string]any{"repository": map[string]any{"id": "R_1"}}}})
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(gql.Close)

	srv, _, _ := setupTestServer(t)
	cli, _ := githubsync.NewProjectsClient(gql.URL, 2*time.Second)
	srv.ghProjects = cli

	mgrTok := registerAndToken(t, srv, "Mgr", "mgr2@t.com", auth.RoleManager, "carlinn1", "tok_m")
	devTok := registerAndToken(t, srv, "Dev", "dev2@t.com", auth.RoleDeveloper, "dev1", "tok_d")
	audTok := registerAndToken(t, srv, "Aud", "aud2@t.com", auth.RoleAuditor, "", "")

	srv.store.mu.Lock()
	srv.store.projects["p1"] = domain.Project{ID: "p1", Name: "TCC", TargetDays: 20, StateVersion: 1, BaselineVersion: 1, CRev: 0.8, Lambda: 4}
	srv.store.tasks["p1"] = []domain.Task{{ID: "t10", ProjectID: "p1", ExternalKey: "#10", TitleSanitized: "Issue 10", TO: 1, TM: 2, TP: 4, NeedsEstimate: true, Status: domain.StatusTodo}}
	enc, _ := srv.sealer.Encrypt("tok_m")
	srv.store.github["p1"] = storedGitHubIntegration{RepoOwner: "carlinn1", RepoName: "tcc", AccessTokenEnc: enc, SyncStatus: "SYNCED"}
	srv.store.mu.Unlock()

	mgrU, _ := srv.users.GetUserByEmail(context.Background(), "mgr2@t.com")
	devU, _ := srv.users.GetUserByEmail(context.Background(), "dev2@t.com")
	audU, _ := srv.users.GetUserByEmail(context.Background(), "aud2@t.com")
	addTestMember(t, srv, "p1", mgrU.ID, auth.RoleManager)
	addTestMember(t, srv, "p1", devU.ID, auth.RoleDeveloper)
	addTestMember(t, srv, "p1", audU.ID, auth.RoleAuditor)

	return srv, map[string]string{"mgr": mgrTok, "dev": devTok, "aud": audTok}, spy
}

func TestBoardItemManageConvertAndRBAC(t *testing.T) {
	srv, toks, spy := setupManageBoardsServer(t)

	// AUDITOR blocked from all mutations including PERT estimate
	for _, tc := range []jsonReq{
		{http.MethodPatch, "/api/v1/projects/p1/github/boards/PVT_1/items/PVTI_draft", toks["aud"], `{"title":"x"}`},
		{http.MethodDelete, "/api/v1/projects/p1/github/boards/PVT_1/items/PVTI_draft", toks["aud"], ""},
		{http.MethodPost, "/api/v1/projects/p1/github/boards/PVT_1/items/PVTI_draft/convert", toks["aud"], ""},
		{http.MethodPost, "/api/v1/projects/p1/github/boards/PVT_1/items/PVTI_iss/archive", toks["aud"], ""},
		{http.MethodPatch, "/api/v1/projects/p1/tasks/t10/estimate", toks["aud"], `{"t_o":1,"t_m":2,"t_p":3}`},
	} {
		if rec := doJSON(srv, tc); rec.Code != http.StatusForbidden {
			t.Fatalf("auditor expected 403 on %s %s, got %d", tc.method, tc.path, rec.Code)
		}
	}

	// DEVELOPER blocked from board/column configuration
	for _, tc := range []jsonReq{
		{http.MethodPatch, "/api/v1/projects/p1/github/boards/PVT_1", toks["dev"], `{"title":"No"}`},
		{http.MethodPost, "/api/v1/projects/p1/github/boards/PVT_1/unlink", toks["dev"], ""},
		{http.MethodPatch, "/api/v1/projects/p1/github/boards/PVT_1/columns", toks["dev"], `{"columns":[{"name":"A","color":"BLUE"}]}`},
	} {
		if rec := doJSON(srv, tc); rec.Code != http.StatusForbidden {
			t.Fatalf("developer expected 403 on %s %s, got %d", tc.method, tc.path, rec.Code)
		}
	}

	// Editing PullRequest and converting non-DraftIssue are rejected with 400
	if r := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/projects/p1/github/boards/PVT_1/items/PVTI_pr", toks["dev"], `{"title":"PR edit"}`}); r.Code != http.StatusBadRequest {
		t.Fatalf("editing PullRequest expected 400, got %d %s", r.Code, r.Body.String())
	}
	if r := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/github/boards/PVT_1/items/PVTI_iss/convert", toks["dev"], ""}); r.Code != http.StatusBadRequest {
		t.Fatalf("converting Issue expected 400, got %d %s", r.Code, r.Body.String())
	}

	// Title-only edit on Issue omits body so GitHub description is never wiped
	if r := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/projects/p1/github/boards/PVT_1/items/PVTI_iss", toks["dev"], `{"title":"Only Title"}`}); r.Code != http.StatusOK || strings.Contains(r.Body.String(), `"body"`) {
		t.Fatalf("title-only issue edit unexpected response: %d %s", r.Code, r.Body.String())
	}
	if len(spy.issueQueries) == 0 || strings.Contains(spy.issueQueries[0], "body:$body") {
		t.Fatalf("title-only issue edit must not send body in GraphQL mutation: %+v", spy.issueQueries)
	}

	// DEVELOPER can edit draft, edit issue, calibrate PERT, convert draft -> UUID v5 task with needs_estimate=true
	if r := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/projects/p1/github/boards/PVT_1/items/PVTI_draft", toks["dev"], `{"title":"Draft Edit","body":"New"}`}); r.Code != http.StatusOK {
		t.Fatalf("edit draft failed: %d %s", r.Code, r.Body.String())
	}
	if r := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/projects/p1/github/boards/PVT_1/items/PVTI_iss", toks["dev"], `{"title":"Issue Edit","body":"Updated"}`}); r.Code != http.StatusOK {
		t.Fatalf("edit issue failed: %d %s", r.Code, r.Body.String())
	}
	if r := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/projects/p1/tasks/t10/estimate", toks["dev"], `{"t_o":2,"t_m":3,"t_p":5}`}); r.Code != http.StatusOK {
		t.Fatalf("developer PERT calibrate failed: %d %s", r.Code, r.Body.String())
	}
	conv := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/github/boards/PVT_1/items/PVTI_draft/convert", toks["dev"], ""})
	if conv.Code != http.StatusOK || !strings.Contains(conv.Body.String(), `"issue_number":55`) || !strings.Contains(conv.Body.String(), `"needs_estimate":true`) || strings.Contains(conv.Body.String(), `\u200b`) {
		t.Fatalf("convert failed or unsanitized: %d %s", conv.Code, conv.Body.String())
	}
	wantTaskID := githubsync.TaskUUIDForIssue("p1", 55)
	if !strings.Contains(conv.Body.String(), wantTaskID) {
		t.Fatalf("expected deterministic UUID v5 task id %s, got %s", wantTaskID, conv.Body.String())
	}
	if r := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/github/boards/PVT_1/items/PVTI_iss/archive", toks["dev"], ""}); r.Code != http.StatusOK {
		t.Fatalf("archive failed: %d %s", r.Code, r.Body.String())
	}
	if r := doJSON(srv, jsonReq{http.MethodDelete, "/api/v1/projects/p1/github/boards/PVT_1/items/PVTI_iss", toks["dev"], ""}); r.Code != http.StatusOK {
		t.Fatalf("delete failed: %d %s", r.Code, r.Body.String())
	}
}

func TestBoardColumnsUpdatePreservesCardAssignmentsAndBoardLifecycle(t *testing.T) {
	srv, toks, spy := setupManageBoardsServer(t)

	// Warm the cache first, then confirm UpdateBoardColumns forces a fresh GraphQL snapshot.
	if r := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p1/github/boards", toks["mgr"], ""}); r.Code != http.StatusOK {
		t.Fatalf("warm GET boards failed: %d %s", r.Code, r.Body.String())
	}
	beforeCalls := spy.repoQueryCount

	colsBody := `{"columns":[{"previous_id":"opt_old_todo","name":"A fazer","color":"BLUE"},{"previous_id":"opt_old_done","name":"Concluído","color":"GREEN"}]}`
	colRec := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/projects/p1/github/boards/PVT_1/columns", toks["mgr"], colsBody})
	if colRec.Code != http.StatusOK || !strings.Contains(colRec.Body.String(), `"restored_items":2`) {
		t.Fatalf("expected 2 restored items across regenerated optionIds, got %d %s", colRec.Code, colRec.Body.String())
	}
	if spy.repoQueryCount <= beforeCalls {
		t.Fatalf("expected column update to force refresh snapshot (before=%d after=%d)", beforeCalls, spy.repoQueryCount)
	}
	gotMoves := make(map[string]string, len(spy.moves))
	for _, mv := range spy.moves {
		gotMoves[mv["itemId"].(string)] = mv["optionId"].(string)
	}
	if gotMoves["PVTI_draft"] != "opt_new_afazer" || gotMoves["PVTI_iss"] != "opt_new_feito" {
		t.Fatalf("unexpected item->optionId restoration mapping: %+v", gotMoves)
	}

	// Live HasNextItems=true must bypass stale cache and block with 409 Conflict.
	spy.mu.Lock()
	spy.hasNextItems = true
	spy.mu.Unlock()
	if r := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/projects/p1/github/boards/PVT_1/columns", toks["mgr"], colsBody}); r.Code != http.StatusConflict {
		t.Fatalf("expected 409 when live board has >100 items, got %d %s", r.Code, r.Body.String())
	}
	spy.mu.Lock()
	spy.hasNextItems = false
	spy.mu.Unlock()

	if r := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/projects/p1/github/boards/PVT_1", toks["mgr"], `{}`}); r.Code != http.StatusBadRequest {
		t.Fatalf("empty board update expected 400, got %d", r.Code)
	}
	if r := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/projects/p1/github/boards/PVT_1", toks["mgr"], `{"title":"\u200b "}`}); r.Code != http.StatusBadRequest {
		t.Fatalf("invisible board title expected 400, got %d", r.Code)
	}
	if r := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/projects/p1/github/boards/PVT_1/columns", toks["mgr"], `{"columns":[{"name":"Todo","color":"BLUE"},{"name":"todo","color":"GREEN"}]}`}); r.Code != http.StatusBadRequest {
		t.Fatalf("duplicate column names expected 400, got %d", r.Code)
	}
	if r := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/projects/p1/github/boards/PVT_1/columns", toks["mgr"], `{"columns":[{"name":"\u200b","color":"BLUE"}]}`}); r.Code != http.StatusBadRequest {
		t.Fatalf("empty sanitized column name expected 400, got %d", r.Code)
	}
	if r := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/projects/p1/github/boards/PVT_1", toks["mgr"], `{"title":"Novo","short_description":"Desc"}`}); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"short_description":"Desc"`) {
		t.Fatalf("update board failed or dropped short_description: %d %s", r.Code, r.Body.String())
	}
	if r := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/github/boards/PVT_1/unlink", toks["mgr"], ""}); r.Code != http.StatusOK {
		t.Fatalf("unlink board failed: %d %s", r.Code, r.Body.String())
	}
}

func TestBuildColumnMigrationMapPrefersExplicitRenameOverNewSameName(t *testing.T) {
	oldCols := []githubsync.StatusOption{
		{ID: "opt_old_todo", Name: "Todo"},
		{ID: "opt_old_done", Name: "Done"},
	}
	inputs := []columnUpdateInput{
		{PreviousID: "opt_old_todo", Name: "Backlog"},
		{PreviousID: "", PreviousName: "", Name: "Todo"},
		{PreviousID: "", PreviousName: "", Name: "Done"},
	}
	got := buildColumnMigrationMap(inputs, oldCols)
	if got["opt_old_todo"] != "Backlog" {
		t.Fatalf("expected explicit rename opt_old_todo->Backlog, got %+v", got)
	}
	if got["opt_old_done"] != "Done" {
		t.Fatalf("expected fallback opt_old_done->Done, got %+v", got)
	}
}
