package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/githubsync"
)

func setupProjectsTestServer(t *testing.T) (*Server, *httptest.Server, *atomic.Int32, map[string]string) {
	t.Helper()
	var calls atomic.Int32
	var lastAuth atomic.Value
	lastAuth.Store("")
	var mu sync.Mutex
	linkedBoards := map[string]bool{"PVT_linked": true}

	gql := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login/oauth/access_token" {
			writeJSON(w, http.StatusOK, map[string]string{"access_token": "gho_refreshed_owner_tok"})
			return
		}
		if r.URL.Path == "/user" {
			writeJSON(w, http.StatusOK, map[string]any{"id": 1001, "login": "carlinn1", "name": "Carlos"})
			return
		}
		if r.URL.Path != "/graphql" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		calls.Add(1)
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		lastAuth.Store(tok)
		if tok == "tok_no_scope" {
			w.Header().Set("X-OAuth-Scopes", "repo, read:user")
		} else {
			w.Header().Set("X-OAuth-Scopes", "repo, read:user, project")
		}
		var body struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.Contains(body.Query, "RepoProjects"):
			nodes := make([]map[string]any, 0)
			if linkedBoards["PVT_linked"] {
				nodes = append(nodes, map[string]any{
					"id": "PVT_linked", "number": 1, "title": "Board Main",
					"url": "https://github.com/users/carlinn1/projects/1", "closed": false,
					"fields": map[string]any{"nodes": []map[string]any{{
						"id": "PVTSSF_1", "name": "Status",
						"options": []map[string]any{
							{"id": "opt_todo", "name": "Todo"},
							{"id": "opt_done", "name": "Done"},
						},
					}}},
					"items": map[string]any{
						"pageInfo": map[string]any{"hasNextPage": false},
						"nodes": []map[string]any{{
							"id": "PVTI_1", "type": "ISSUE",
							"statusValue": map[string]any{"field": map[string]any{"id": "PVTSSF_1", "name": "Status"}, "optionId": "opt_todo", "name": "Todo"},
							"content":     map[string]any{"__typename": "Issue", "id": "I_1", "number": 10, "title": "Task #10", "state": "OPEN", "url": "https://github.com/carlinn1/tcc/issues/10"},
						}},
					},
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"repository": map[string]any{
					"id": "R_1", "nameWithOwner": "carlinn1/tcc",
					"owner":      map[string]any{"__typename": "User", "id": "U_1", "login": "carlinn1"},
					"projectsV2": map[string]any{"pageInfo": map[string]any{"hasNextPage": false}, "nodes": nodes},
				}},
			})
		case strings.Contains(body.Query, "ViewerProjects"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"viewer": map[string]any{"projectsV2": map[string]any{"nodes": []map[string]any{
					{"id": "PVT_linked", "number": 1, "title": "Board Main", "url": "https://github.com/users/carlinn1/projects/1"},
					{"id": "PVT_avail", "number": 2, "title": "Board Extra", "url": "https://github.com/users/carlinn1/projects/2"},
				}}}},
			})
		case strings.Contains(body.Query, "createProjectV2"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"createProjectV2": map[string]any{"projectV2": map[string]any{"id": "PVT_new", "number": 3, "title": body.Variables["title"], "url": "https://github.com/users/carlinn1/projects/3"}}},
			})
		case strings.Contains(body.Query, "linkProjectV2ToRepository"):
			linkedBoards[body.Variables["projectId"].(string)] = true
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"linkProjectV2ToRepository": map[string]any{"repository": map[string]any{"id": "R_1"}}}})
		case strings.Contains(body.Query, "addProjectV2DraftIssue"):
			if tok == "tok_no_scope" {
				_ = json.NewEncoder(w).Encode(map[string]any{"errors": []map[string]any{{"type": "INSUFFICIENT_SCOPES", "message": "missing project scope"}}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"addProjectV2DraftIssue": map[string]any{"projectItem": map[string]any{"id": "PVTI_draft"}}}})
		case strings.Contains(body.Query, "updateProjectV2ItemFieldValue"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"updateProjectV2ItemFieldValue": map[string]any{"projectV2Item": map[string]any{"id": body.Variables["itemId"]}}}})
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(gql.Close)

	srv, _, _ := setupTestServer(t)
	cli, err := githubsync.NewProjectsClient(gql.URL, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	srv.ghProjects = cli
	srv.oauth.GitHubAuthBaseURL = gql.URL
	srv.oauth.GitHubAPIBaseURL = gql.URL
	srv.oauth.GitHubClientID = "cid"
	srv.oauth.GitHubClientSecret = "csec"
	srv.oauth.StateSecret = "test-state-secret-32-bytes-long!"
	srv.oauth.HTTPClient = gql.Client()

	mgrTok := registerAndToken(t, srv, "Mgr", "mgr@t.com", auth.RoleManager, "carlinn1", "tok_mgr")
	devTok := registerAndToken(t, srv, "Dev", "dev@t.com", auth.RoleDeveloper, "dev1", "tok_dev")
	audTok := registerAndToken(t, srv, "Aud", "aud@t.com", auth.RoleAuditor, "", "")
	outTok := registerAndToken(t, srv, "Out", "out@t.com", auth.RoleManager, "out1", "tok_out")

	srv.store.mu.Lock()
	srv.store.projects["p1"] = domain.Project{ID: "p1", Name: "TCC", TargetDays: 20, StateVersion: 1, BaselineVersion: 1, CRev: 0.8, Lambda: 4}
	srv.store.tasks["p1"] = []domain.Task{{ID: "t10", ProjectID: "p1", ExternalKey: "#10", TitleSanitized: "Task #10", TO: 1, TM: 2, TP: 4, ProgressC: 0.5, Status: domain.StatusInProgress}}
	encOwner, _ := srv.sealer.Encrypt("tok_owner_fallback")
	srv.store.github["p1"] = storedGitHubIntegration{RepoOwner: "carlinn1", RepoName: "tcc", AccessTokenEnc: encOwner, SyncStatus: "SYNCED"}
	srv.store.mu.Unlock()

	mgrUser, _ := srv.users.GetUserByEmail(context.Background(), "mgr@t.com")
	devUser, _ := srv.users.GetUserByEmail(context.Background(), "dev@t.com")
	audUser, _ := srv.users.GetUserByEmail(context.Background(), "aud@t.com")
	addTestMember(t, srv, "p1", mgrUser.ID, auth.RoleManager)
	addTestMember(t, srv, "p1", devUser.ID, auth.RoleDeveloper)
	addTestMember(t, srv, "p1", audUser.ID, auth.RoleAuditor)

	return srv, gql, &calls, map[string]string{"mgr": mgrTok, "dev": devTok, "aud": audTok, "out": outTok}
}

func registerAndToken(t *testing.T, srv *Server, name, email string, role auth.Role, ghLogin, ghTok string) string {
	t.Helper()
	reg := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"` + name + `","email":"` + email + `","password":"password123"}`})
	if reg.Code != http.StatusCreated {
		t.Fatalf("register %s failed: %d %s", email, reg.Code, reg.Body.String())
	}
	var body struct {
		Token string `json:"token"`
		User  struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	_ = json.Unmarshal(reg.Body.Bytes(), &body)
	if ghLogin != "" && ghTok != "" {
		enc, _ := srv.sealer.Encrypt(ghTok)
		_, _ = srv.users.LinkGitHubAccount(context.Background(), body.User.ID, "id-"+ghLogin, ghLogin, enc)
	}
	_ = role
	return body.Token
}

func TestProjectsRBACAntiIDORAndConfusedDeputy(t *testing.T) {
	srv, _, calls, toks := setupProjectsTestServer(t)

	// Outsider blocked on read and write
	if rec := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p1/github/boards", toks["out"], ""}); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider GET boards expected 403, got %d", rec.Code)
	}
	// AUDITOR can read via integration fallback and receives enriched Issue task metrics (BUG-01)
	audGet := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p1/github/boards", toks["aud"], ""})
	if audGet.Code != http.StatusOK || !strings.Contains(audGet.Body.String(), `"token_mode":"integration_readonly"`) {
		t.Fatalf("auditor read fallback failed: %d %s", audGet.Code, audGet.Body.String())
	}
	if !strings.Contains(audGet.Body.String(), `"content_type":"Issue"`) || !strings.Contains(audGet.Body.String(), `"has_task":true`) || !strings.Contains(audGet.Body.String(), `"progress":0.5`) {
		t.Fatalf("BUG-01 regression: expected enriched Issue payload with content_type/has_task/progress, got %s", audGet.Body.String())
	}
	// Invisible/bidi-only draft title rejected with 400 (BUG-02)
	bidiBad := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/github/boards/PVT_linked/items", toks["dev"], `{"kind":"draft","title":"\u200b\u202e   "}`})
	if bidiBad.Code != http.StatusBadRequest {
		t.Fatalf("BUG-02 regression: expected 400 for invisible-only draft title, got %d %s", bidiBad.Code, bidiBad.Body.String())
	}
	// INSUFFICIENT_SCOPES preserved through POST /items (BUG-02) & cache hit never masks unknown caller scope (BUG-03)
	noScopeTok := registerAndToken(t, srv, "NoScope", "noscope@t.com", auth.RoleDeveloper, "ns1", "tok_no_scope")
	nsUser, _ := srv.users.GetUserByEmail(context.Background(), "noscope@t.com")
	addTestMember(t, srv, "p1", nsUser.ID, auth.RoleDeveloper)
	nsGet := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p1/github/boards", noScopeTok, ""})
	if nsGet.Code != http.StatusOK || !strings.Contains(nsGet.Body.String(), `"needs_project_scope":true`) {
		t.Fatalf("BUG-03 regression: expected needs_project_scope=true even after cache warmed by auditor, got %d %s", nsGet.Code, nsGet.Body.String())
	}
	nsAdd := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/github/boards/PVT_linked/items", noScopeTok, `{"kind":"draft","title":"Valid title"}`})
	if nsAdd.Code != http.StatusForbidden || !strings.Contains(nsAdd.Body.String(), `"code":"INSUFFICIENT_SCOPES"`) {
		t.Fatalf("BUG-02 regression: expected 403 INSUFFICIENT_SCOPES on add draft, got %d %s", nsAdd.Code, nsAdd.Body.String())
	}
	// AUDITOR blocked from mutations
	if rec := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/projects/p1/github/boards/PVT_linked/items/PVTI_1/status", toks["aud"], `{"field_id":"PVTSSF_1","option_id":"opt_done"}`}); rec.Code != http.StatusForbidden {
		t.Fatalf("auditor PATCH status expected 403, got %d", rec.Code)
	}
	// DEVELOPER blocked from create & available & link
	if rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/github/boards", toks["dev"], `{"title":"X"}`}); rec.Code != http.StatusForbidden {
		t.Fatalf("developer create board expected 403, got %d", rec.Code)
	}
	if rec := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p1/github/boards/available", toks["dev"], ""}); rec.Code != http.StatusForbidden {
		t.Fatalf("developer available boards expected 403, got %d", rec.Code)
	}
	// Confused deputy: DEVELOPER cannot mutate boardID not linked to p1
	if rec := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/projects/p1/github/boards/PVT_other_repo/items/PVTI_1/status", toks["dev"], `{"field_id":"PVTSSF_1","option_id":"opt_done"}`}); rec.Code != http.StatusForbidden && rec.Code != http.StatusNotFound {
		t.Fatalf("unlinked boardID expected 403/404, got %d %s", rec.Code, rec.Body.String())
	}
	// DEVELOPER can add draft and move item on linked board
	add := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/github/boards/PVT_linked/items", toks["dev"], `{"kind":"draft","title":"Nota interna","body":"Detalhes"}`})
	if add.Code != http.StatusOK {
		t.Fatalf("developer add draft failed: %d %s", add.Code, add.Body.String())
	}
	// Cache check + move invalidation + audit hygiene
	before := calls.Load()
	_ = doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p1/github/boards", toks["mgr"], ""})
	_ = doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p1/github/boards", toks["mgr"], ""})
	if got := calls.Load() - before; got != 1 {
		t.Fatalf("expected 1 GraphQL call for 2 cached reads, got %d", got)
	}
	mv := doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/projects/p1/github/boards/PVT_linked/items/PVTI_1/status", toks["dev"], `{"field_id":"PVTSSF_1","option_id":"opt_done"}`})
	if mv.Code != http.StatusOK {
		t.Fatalf("developer move failed: %d %s", mv.Code, mv.Body.String())
	}
	srv.store.mu.RLock()
	logs := srv.store.auditLogs["p1"]
	srv.store.mu.RUnlock()
	if len(logs) < 2 {
		t.Fatalf("expected audit logs for add and move, got %d", len(logs))
	}
	for _, entry := range logs {
		if strings.Contains(entry.PayloadCanonical, "tok_") || strings.Contains(entry.PayloadCanonical, "Nota interna") {
			t.Fatalf("audit payload leaked token or free text: %s", entry.PayloadCanonical)
		}
	}
}

func TestProjectsScopeCacheHitAndOwnerTokenRefresh(t *testing.T) {
	srv, _, _, toks := setupProjectsTestServer(t)

	// Warm cache with manager (has project scope)
	r1 := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p1/github/boards", toks["mgr"], ""})
	if r1.Code != http.StatusOK || !strings.Contains(r1.Body.String(), `"needs_project_scope":false`) {
		t.Fatalf("expected mgr needs_project_scope=false, got %d %s", r1.Code, r1.Body.String())
	}
	// Simulate concurrent cache reads & scope checks (race detector sanity)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			srv.boards.SetScopes("u1", "tok1", []string{"repo"})
			_, _ = srv.boards.GetHasProjectScope("u1", "tok1")
			srv.boards.Set("p1", githubsync.RepoProjectsResult{OwnerLogin: "carlinn1"})
			_, _ = srv.boards.Get("p1")
		}()
	}
	wg.Wait()

	// Complete mode=connect for repo owner -> refreshes fallback token in store.github["p1"]
	cStart := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/auth/oauth/github/start?mode=connect", toks["mgr"], ""})
	var sb struct{ State string `json:"state"` }
	_ = json.Unmarshal(cStart.Body.Bytes(), &sb)
	ex := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/oauth/github/exchange", toks["mgr"], `{"code":"c1","state":"` + sb.State + `"}`})
	if ex.Code != http.StatusOK {
		t.Fatalf("mode=connect exchange failed: %d %s", ex.Code, ex.Body.String())
	}
	srv.store.mu.RLock()
	enc := srv.store.github["p1"].AccessTokenEnc
	srv.store.mu.RUnlock()
	dec, _ := srv.sealer.Decrypt(enc)
	if dec != "gho_refreshed_owner_tok" {
		t.Fatalf("expected owner fallback token refreshed on mode=connect, got %q", dec)
	}
}

func TestProjectsEventualConsistencyRetriesAndSkipsStaleCache(t *testing.T) {
	srv, _, calls, toks := setupProjectsTestServer(t)
	srv.boards.retryDelay = 1 * time.Millisecond

	// Add item returns full enriched item payload for immediate UI render
	add := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/github/boards/PVT_linked/items", toks["dev"], `{"kind":"draft","title":"Instant card","body":"Rendered right away"}`})
	if add.Code != http.StatusOK || !strings.Contains(add.Body.String(), `"item":`) || !strings.Contains(add.Body.String(), `"Instant card"`) {
		t.Fatalf("expected created item payload in POST /items response, got %d %s", add.Code, add.Body.String())
	}

	// Missing expect_board_id triggers retry attempts and never caches stale snapshot
	before := calls.Load()
	rMiss := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p1/github/boards?refresh=1&expect_board_id=PVT_eventual", toks["mgr"], ""})
	if rMiss.Code != http.StatusOK {
		t.Fatalf("expected 200 even after retry exhaustion, got %d", rMiss.Code)
	}
	if got := calls.Load() - before; got != maxBoardRetryAttempts {
		t.Fatalf("expected %d GraphQL attempts for missing expect_board_id, got %d", maxBoardRetryAttempts, got)
	}
	if _, cached := srv.boards.Get("p1"); cached {
		t.Fatalf("stale snapshot missing expect_board_id must not be cached")
	}
}
