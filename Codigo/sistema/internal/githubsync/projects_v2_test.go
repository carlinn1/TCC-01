package githubsync

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestProjectsV2BlocksSSRFAndCrossHostRedirect(t *testing.T) {
	if _, err := NewProjectsClient("https://evil.example.com", 2*time.Second); err == nil {
		t.Fatalf("expected SSRF rejection for non-github host")
	}
	if _, err := NewProjectsClient("http://api.github.com", 2*time.Second); err == nil {
		t.Fatalf("expected rejection for plain HTTP api.github.com")
	}

	targetHit := false
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer evil.Close()

	var seenAuth bool
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization") != ""
		http.Redirect(w, r, evil.URL, http.StatusFound)
	}))
	defer redir.Close()

	cli, err := NewProjectsClient(redir.URL, 2*time.Second)
	if err != nil {
		t.Fatalf("unexpected loopback error: %v", err)
	}
	_, err = cli.ListRepoProjects(context.Background(), RepoRef{Owner: "carlinn1", Name: "TCC-01"}, "tok_secret")
	if err == nil {
		t.Fatalf("expected redirect rejection error")
	}
	if targetHit {
		t.Fatalf("cross-host redirect followed!")
	}
	if !seenAuth {
		t.Fatalf("sanity: loopback server should have received initial request")
	}
}

func TestProjectsV2ListSupportsUserOrgRenamedStatusAndPagination(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/graphql" || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("X-OAuth-Scopes", "repo, project, read:user")
		var body struct {
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		ownerType := "User"
		ownerID := "U_kgDO1"
		if body.Variables["owner"] == "unb-org" {
			ownerType = "Organization"
			ownerID = "O_kgDO2"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"rateLimit": map[string]any{"cost": 1, "remaining": 4990, "resetAt": "2026-12-30T01:00:00Z"},
				"repository": map[string]any{
					"id":            "R_repo1",
					"nameWithOwner": body.Variables["owner"].(string) + "/repo",
					"owner":         map[string]any{"__typename": ownerType, "id": ownerID, "login": body.Variables["owner"]},
					"projectsV2": map[string]any{
						"pageInfo": map[string]any{"hasNextPage": true},
						"nodes": []map[string]any{{
							"id":               "PVT_1",
							"number":           3,
							"title":            "Sprint TCC",
							"url":              "https://github.com/users/carlinn1/projects/3",
							"closed":           false,
							"shortDescription": "Quadro principal",
							"fields": map[string]any{
								"nodes": []map[string]any{{
									"id":   "PVTSSF_stage",
									"name": "Etapa",
									"options": []map[string]any{
										{"id": "opt_todo", "name": "A fazer", "color": "GRAY"},
										{"id": "opt_doing", "name": "Em andamento", "color": "YELLOW"},
									},
								}},
							},
							"items": map[string]any{
								"pageInfo": map[string]any{"hasNextPage": true},
								"nodes": []map[string]any{
									{
										"id":          "PVTI_1",
										"type":        "ISSUE",
										"updatedAt":   "2026-12-29T12:00:00Z",
										"statusValue": nil,
										"fieldValues": map[string]any{
											"nodes": []map[string]any{{
												"field":    map[string]any{"id": "PVTSSF_stage", "name": "Etapa"},
												"optionId": "opt_doing",
												"name":     "Em andamento",
											}},
										},
										"content": map[string]any{
											"__typename": "Issue",
											"id":         "I_1",
											"number":     42,
											"title":      "Implementar Kanban",
											"state":      "OPEN",
											"url":        "https://github.com/carlinn1/repo/issues/42",
											"labels":     map[string]any{"nodes": []map[string]any{{"name": "enhancement"}}},
											"assignees":  map[string]any{"nodes": []map[string]any{{"login": "carlinn1"}}},
										},
									},
									{
										"id":        "PVTI_2",
										"type":      "DRAFT_ISSUE",
										"updatedAt": "2026-12-29T13:00:00Z",
										"content": map[string]any{
											"__typename": "DraftIssue",
											"id":         "DI_1",
											"title":      "Rascunho seguro",
											"body":       "<script>alert(1)</script>",
										},
									},
								},
							},
						}},
					},
				},
			},
		})
	}))
	defer srv.Close()

	cli, err := NewProjectsClient(srv.URL, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	resUser, err := cli.ListRepoProjects(context.Background(), RepoRef{Owner: "carlinn1", Name: "repo"}, "tok")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resUser.OwnerType != "User" || resUser.OwnerID != "U_kgDO1" || !resUser.HasNextProjects {
		t.Fatalf("unexpected user repo meta: %+v", resUser)
	}
	if len(resUser.Projects) != 1 || !resUser.Projects[0].HasNextItems || resUser.Projects[0].StatusFieldID != "PVTSSF_stage" {
		t.Fatalf("unexpected project meta: %+v", resUser.Projects)
	}
	if resUser.Projects[0].Items[0].StatusOptionID != "opt_doing" || resUser.Projects[0].Items[0].ContentNumber != 42 {
		t.Fatalf("expected fallback fieldValues status resolution, got %+v", resUser.Projects[0].Items[0])
	}
	if resUser.Projects[0].Items[0].ContentType != "Issue" || resUser.Projects[0].Items[1].ContentType != "DraftIssue" {
		t.Fatalf("BUG-01 regression: expected ContentType Issue/DraftIssue, got %q / %q", resUser.Projects[0].Items[0].ContentType, resUser.Projects[0].Items[1].ContentType)
	}
	if !strings.Contains(strings.Join(resUser.OAuthScopes, ","), "project") {
		t.Fatalf("expected parsed X-OAuth-Scopes to include project, got %v", resUser.OAuthScopes)
	}

	resOrg, err := cli.ListRepoProjects(context.Background(), RepoRef{Owner: "unb-org", Name: "repo"}, "tok")
	if err != nil || resOrg.OwnerType != "Organization" || resOrg.OwnerID != "O_kgDO2" {
		t.Fatalf("expected org resolution, got %+v err=%v", resOrg, err)
	}
}

func TestProjectsV2ErrorClassificationAvoidsFalseReconnectLoop(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		scopes   string
		payload  map[string]any
		wantCode string
	}{
		{
			name:   "explicit insufficient scopes",
			status: 200,
			scopes: "repo, read:user",
			payload: map[string]any{
				"errors": []map[string]any{{"type": "INSUFFICIENT_SCOPES", "message": "Your token has not been granted the required scopes."}},
			},
			wantCode: ErrCodeInsufficientScopes,
		},
		{
			name:   "forbidden WITH project scope is permission denied not reconnect",
			status: 200,
			scopes: "repo, project, read:user",
			payload: map[string]any{
				"errors": []map[string]any{{"type": "FORBIDDEN", "message": "Resource not accessible by personal account"}},
			},
			wantCode: ErrCodePermissionDenied,
		},
		{
			name:   "forbidden WITHOUT project scope is insufficient scopes",
			status: 200,
			scopes: "repo, read:user",
			payload: map[string]any{
				"errors": []map[string]any{{"type": "FORBIDDEN", "message": "Resource not accessible"}},
			},
			wantCode: ErrCodeInsufficientScopes,
		},
		{
			name:   "SAML organization block",
			status: 200,
			scopes: "repo, project",
			payload: map[string]any{
				"errors": []map[string]any{{"type": "FORBIDDEN", "message": "Resource protected by organization SAML enforcement."}},
			},
			wantCode: ErrCodeOrgPolicyBlocked,
		},
		{
			name:   "rate limited",
			status: 200,
			scopes: "repo, project",
			payload: map[string]any{
				"errors": []map[string]any{{"type": "RATE_LIMITED", "message": "API rate limit already exceeded"}},
			},
			wantCode: ErrCodeRateLimited,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.scopes != "" {
					w.Header().Set("X-OAuth-Scopes", tc.scopes)
				}
				w.WriteHeader(tc.status)
				_ = json.NewEncoder(w).Encode(tc.payload)
			}))
			defer srv.Close()
			cli, _ := NewProjectsClient(srv.URL, 2*time.Second)
			_, err := cli.ListRepoProjects(context.Background(), RepoRef{Owner: "o", Name: "r"}, "tok")
			var pe *ProjectsError
			if !errors.As(err, &pe) || pe.Code != tc.wantCode {
				t.Fatalf("got err=%v want code=%s", err, tc.wantCode)
			}
		})
	}
}

func TestProjectsV2PartialBoardCreated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query string `json:"query"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("X-OAuth-Scopes", "repo, project")
		if strings.Contains(body.Query, "createProjectV2") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"createProjectV2": map[string]any{
						"projectV2": map[string]any{
							"id":     "PVT_new9",
							"number": 9,
							"title":  "Sprint 01",
							"url":    "https://github.com/users/carlinn1/projects/9",
						},
					},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"errors": []map[string]any{{"type": "INTERNAL", "message": "link failed"}},
		})
	}))
	defer srv.Close()

	cli, _ := NewProjectsClient(srv.URL, 2*time.Second)
	_, err := cli.CreateAndLinkProject(context.Background(), CreateProjectParams{
		OwnerID:      "U_1",
		RepositoryID: "R_1",
		Title:        "Sprint 01",
		Token:        "tok",
	})
	var pe *ProjectsError
	if !errors.As(err, &pe) || pe.Code != ErrCodePartialBoardCreated {
		t.Fatalf("expected PARTIAL_BOARD_CREATED, got %v", err)
	}
	if pe.BoardID != "PVT_new9" || pe.BoardNumber != 9 || pe.BoardURL == "" {
		t.Fatalf("expected created board metadata in error, got %+v", pe)
	}
}
