package api

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/githubsync"
)

func TestGitHubConfigureAntiIDORAndNoSecretLeak(t *testing.T) {
	srv, _, _ := setupTestServer(t)

	regA := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"A","email":"gha@unb.br","password":"password123"}`})
	regB := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"B","email":"ghb@unb.br","password":"password123"}`})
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

func newMockGitHubIssuesServer(t *testing.T, issueJSON *string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/issues"):
			_, _ = w.Write([]byte(*issueJSON))
		case strings.HasSuffix(r.URL.Path, "/actions/runs"):
			_, _ = w.Write([]byte(`{"workflow_runs":[]}`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
}

func assertCalibratedTaskAfterReview(t *testing.T, got domain.Task) {
	t.Helper()
	if got.Status != domain.StatusInReview || math.Abs(got.ProgressC-0.85) > 1e-9 {
		t.Fatalf("expected IN_REVIEW/0.85, got %s/%.4f", got.Status, got.ProgressC)
	}
	if got.TO != 2 || got.TM != 3 || got.TP != 5 || got.NeedsEstimate {
		t.Fatalf("calibrated estimates not preserved: TO=%.1f TM=%.1f TP=%.1f NeedsEstimate=%v", got.TO, got.TM, got.TP, got.NeedsEstimate)
	}
}

func TestSyncGitHubAllPropagatesCRevAndPreservesCalibratedEstimates(t *testing.T) {
	srv, _, _ := setupTestServer(t)
	issuePayload := `[{"number":7,"title":"Status nativo","state":"open","status":{"id":4,"name":"In progress","category":"started"}}]`
	ghSrv := newMockGitHubIssuesServer(t, &issuePayload)
	defer ghSrv.Close()
	srv.ghSyncer, _ = githubsync.NewClient(ghSrv.URL, 0)
	projID := "proj-crev-85"
	tokEnc, _ := srv.sealer.Encrypt("ghp_test_token")
	cfg := storedGitHubIntegration{RepoOwner: "carlinn1", RepoName: "TCC-01", AccessTokenEnc: tokEnc}
	srv.store.mu.Lock()
	srv.store.projects[projID] = domain.Project{ID: projID, Name: "TCC-01", TargetDays: 20, CRev: 0.85, Lambda: 4.0}
	srv.store.github[projID] = cfg
	srv.store.mu.Unlock()
	sc := syncProjectCtx{projectID: projID, cfg: cfg, actorID: "mgr-1"}
	if _, err := srv.syncGitHubAll(context.Background(), sc); err != nil {
		t.Fatalf("initial syncGitHubAll failed: %v", err)
	}
	srv.store.mu.Lock()
	srv.store.tasks[projID][0].TO, srv.store.tasks[projID][0].TM, srv.store.tasks[projID][0].TP, srv.store.tasks[projID][0].NeedsEstimate = 2, 3, 5, false
	srv.store.mu.Unlock()
	issuePayload = `[{"number":7,"title":"Status nativo","state":"open","body":"- [x] A\n- [ ] B","status":{"id":5,"name":"In review","category":"started"}}]`
	if _, err := srv.syncGitHubAll(context.Background(), sc); err != nil {
		t.Fatalf("second syncGitHubAll failed: %v", err)
	}
	srv.store.mu.RLock()
	got := srv.store.tasks[projID][0]
	srv.store.mu.RUnlock()
	assertCalibratedTaskAfterReview(t, got)
}
