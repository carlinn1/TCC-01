package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/githubsync"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

type spyAIClient struct {
	calls atomic.Int32
	resp  string
	err   error
}

func (a *spyAIClient) ListModels(_ context.Context) (aiModelsCatalog, error) {
	return aiModelsCatalog{}, nil
}

func (a *spyAIClient) Propose(_ context.Context, _ aiProposeReq) (string, error) {
	a.calls.Add(1)
	if a.err != nil {
		return "", a.err
	}
	return a.resp, nil
}

type webhookTestReq struct {
	projectID  string
	deliveryID string
	event      string
	secret     string
	body       []byte
}

func sendSignedWebhook(srv *Server, in webhookTestReq) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/github/"+in.projectID, bytes.NewReader(in.body))
	if in.deliveryID != "" {
		req.Header.Set("X-GitHub-Delivery", in.deliveryID)
	}
	if in.event != "" {
		req.Header.Set("X-GitHub-Event", in.event)
	}
	if in.secret != "" {
		req.Header.Set("X-Hub-Signature-256", signWebhookPayload(in.secret, in.body))
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func setupWebhookPipelineServer(t *testing.T) (*Server, string, string) {
	t.Helper()
	srv, _, _ := setupTestServer(t)
	reg := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"Mgr","email":"wh-pipe@unb.br","password":"password123"}`})
	var sess struct{ Token string `json:"token"` }
	_ = json.Unmarshal(reg.Body.Bytes(), &sess)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", sess.Token, `{"id":"p-pipe","name":"Pipe Proj","target_days":20}`}), http.StatusCreated)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPut, "/api/v1/projects/p-pipe/github", sess.Token, `{"repo_owner":"carlinn1","repo_name":"TCC-01","webhook_secret":"whsec_pipe_123"}`}), http.StatusOK)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p-pipe/tasks", sess.Token, `{"id":"t-10","external_key":"#10","title_sanitized":"Issue 10","t_o":2,"t_m":4,"t_p":8,"status":"TODO","needs_estimate":true}`}), http.StatusCreated)
	srv.store.mu.Lock()
	srv.store.pullRequests["p-pipe"] = []StoredPullRequest{{PullRequestRecord: githubsync.PullRequestRecord{Number: 42}, TaskID: "t-10"}}
	srv.store.mu.Unlock()
	return srv, sess.Token, "whsec_pipe_123"
}

// BDD-01: missing secret -> 401, missing event -> 400, oversized body -> 413, repo mismatch -> 400, ping ignored.
func TestWebhookFailClosedValidationAndUnsupportedIgnored(t *testing.T) {
	srv, tok, sec := setupWebhookPipelineServer(t)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", tok, `{"id":"p-nosec","name":"No Secret","target_days":10}`}), http.StatusCreated)
	mustStatus(t, sendSignedWebhook(srv, webhookTestReq{projectID: "p-nosec", deliveryID: "d0", event: "push", body: []byte(`{}`)}), http.StatusUnauthorized)
	mustStatus(t, sendSignedWebhook(srv, webhookTestReq{projectID: "p-pipe", deliveryID: "d1", secret: sec, body: []byte(`{}`)}), http.StatusBadRequest)
	big := []byte(`{"pad":"` + strings.Repeat("a", MaxRequestBodyBytes+10) + `"}`)
	mustStatus(t, sendSignedWebhook(srv, webhookTestReq{projectID: "p-pipe", deliveryID: "d2", event: "push", secret: sec, body: big}), http.StatusRequestEntityTooLarge)
	mustStatus(t, sendSignedWebhook(srv, webhookTestReq{projectID: "p-pipe", deliveryID: "d3", event: "push", secret: sec, body: []byte(`{"repository":{"full_name":"evil/other"}}`)}), http.StatusBadRequest)

	ping := sendSignedWebhook(srv, webhookTestReq{projectID: "p-pipe", deliveryID: "d4", event: "ping", secret: sec, body: []byte(`{"zen":"keep it simple"}`)})
	mustStatus(t, ping, http.StatusOK)
	if !strings.Contains(ping.Body.String(), `"ignored"`) {
		t.Fatalf("expected unsupported event ignored, got %s", ping.Body.String())
	}
}

// BDD-02: workflow_run action=in_progress/cancelled ignored, success->CI_SUCCESS, failure->CI_FAILURE + PR task_id + html_url validation.
func TestWebhookCIClassificationAndPRTaskResolution(t *testing.T) {
	srv, tok, sec := setupWebhookPipelineServer(t)
	// Non-completed and neutral conclusions ignored.
	mustStatus(t, sendSignedWebhook(srv, webhookTestReq{projectID: "p-pipe", deliveryID: "ci-1", event: "workflow_run", secret: sec, body: []byte(`{"action":"in_progress","repository":{"full_name":"carlinn1/TCC-01"},"workflow_run":{"id":1,"name":"CI","conclusion":null}}`)}), http.StatusOK)
	mustStatus(t, sendSignedWebhook(srv, webhookTestReq{projectID: "p-pipe", deliveryID: "ci-2", event: "workflow_run", secret: sec, body: []byte(`{"action":"completed","repository":{"full_name":"carlinn1/TCC-01"},"workflow_run":{"id":2,"name":"CI","conclusion":"cancelled"}}`)}), http.StatusOK)
	// Success recorded as CI_SUCCESS (never CI_FAILURE).
	mustStatus(t, sendSignedWebhook(srv, webhookTestReq{projectID: "p-pipe", deliveryID: "ci-3", event: "workflow_run", secret: sec, body: []byte(`{"action":"completed","repository":{"full_name":"carlinn1/TCC-01"},"workflow_run":{"id":3,"name":"CI","conclusion":"success"}}`)}), http.StatusAccepted)
	// Failure with linked PR #42 resolves task_id="t-10" and strips unsafe html_url.
	failBody := []byte(`{"action":"completed","repository":{"full_name":"carlinn1/TCC-01"},"workflow_run":{"id":4,"name":"Build <script>","conclusion":"failure","html_url":"javascript:alert(1)","pull_requests":[{"number":42}]}}`)
	mustStatus(t, sendSignedWebhook(srv, webhookTestReq{projectID: "p-pipe", deliveryID: "ci-4", event: "workflow_run", secret: sec, body: failBody}), http.StatusAccepted)
	// PR #999 unknown -> task_id nil (never maps pr_number -> #999).
	orphanBody := []byte(`{"action":"completed","repository":{"full_name":"carlinn1/TCC-01"},"workflow_run":{"id":5,"name":"Lint","conclusion":"timed_out","html_url":"https://github.com/carlinn1/TCC-01/actions/runs/5","pull_requests":[{"number":999}]}}`)
	mustStatus(t, sendSignedWebhook(srv, webhookTestReq{projectID: "p-pipe", deliveryID: "ci-5", event: "workflow_run", secret: sec, body: orphanBody}), http.StatusAccepted)

	// BDD-05: allowlist filter, limit clamp, and anti-IDOR.
	mustStatus(t, doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p-pipe/events?event_type=DROP_TABLE", tok, ""}), http.StatusBadRequest)
	evResp := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p-pipe/events?event_type=CI_FAILURE&limit=500", tok, ""})
	mustStatus(t, evResp, http.StatusOK)
	var events []storage.ProjectEventRecord
	_ = json.Unmarshal(evResp.Body.Bytes(), &events)
	if len(events) != 2 {
		t.Fatalf("expected exactly 2 CI_FAILURE events, got %d: %s", len(events), evResp.Body.String())
	}
	if strings.Contains(evResp.Body.String(), "javascript:alert") || strings.Contains(evResp.Body.String(), "<script>") {
		t.Fatalf("unsanitized content leaked in events response: %s", evResp.Body.String())
	}
	if events[0].TaskID != nil || events[1].TaskID == nil || *events[1].TaskID != "t-10" {
		t.Fatalf("unexpected task_id mapping: %+v", events)
	}
}

// BDD-02 + BDD-03: ApplyGitEvent preserves estimates/needs_estimate, bumps state_version, and debouncer stops cleanly.
func TestWebhookApplyGitEventAndDebouncerLifecycle(t *testing.T) {
	srv, _, sec := setupWebhookPipelineServer(t)
	srv.initWebhookDebouncer(context.Background(), 20*time.Millisecond)
	defer srv.StopWebhookDebouncer()
	srv.webhookDebouncer.Stop()
	// Re-init after Stop to ensure clean lifecycle reset.
	srv.initWebhookDebouncer(context.Background(), 25*time.Millisecond)

	prOpened := []byte(`{"action":"opened","repository":{"full_name":"carlinn1/TCC-01"},"pull_request":{"number":42,"draft":false,"merged":false}}`)
	mustStatus(t, sendSignedWebhook(srv, webhookTestReq{projectID: "p-pipe", deliveryID: "pr-1", event: "pull_request", secret: sec, body: prOpened}), http.StatusAccepted)
	srv.store.mu.RLock()
	task := srv.store.tasks["p-pipe"][0]
	proj := srv.store.projects["p-pipe"]
	srv.store.mu.RUnlock()
	if task.Status != domain.StatusInReview || !task.NeedsEstimate || task.TO != 2 || task.TM != 4 || task.TP != 8 {
		t.Fatalf("unexpected task after ApplyGitEvent: %+v", task)
	}
	if proj.StateVersion != 3 {
		t.Fatalf("expected state_version bumped 2 -> 3 (after task seed), got %d", proj.StateVersion)
	}
}

// BDD-04: CI_FAILURE AI trigger pins task_id, deduplicates workflow_run+check_suite within 10 min, and checks quota first.
func TestWebhookCIFailureAIDedupAndTaskPinning(t *testing.T) {
	srv, _, sec := setupWebhookPipelineServer(t)
	spy := &spyAIClient{resp: `{"action_type":"CREATE_DRAFT_RISK","task_id":"t-10","risk_prob":0.35,"risk_impact":2.0,"summary_text":"Falha recorrente no CI do PR 42."}`}
	srv.aiClient = spy
	srv.ciAITrigger = newCIAITrigger(true)
	defer srv.StopWebhookDebouncer()

	wr := []byte(`{"action":"completed","repository":{"full_name":"carlinn1/TCC-01"},"workflow_run":{"id":10,"name":"CI","conclusion":"failure","pull_requests":[{"number":42}]}}`)
	cs := []byte(`{"action":"completed","repository":{"full_name":"carlinn1/TCC-01"},"check_suite":{"id":11,"conclusion":"failure","pull_requests":[{"number":42}]}}`)
	mustStatus(t, sendSignedWebhook(srv, webhookTestReq{projectID: "p-pipe", deliveryID: "ai-1", event: "workflow_run", secret: sec, body: wr}), http.StatusAccepted)
	mustStatus(t, sendSignedWebhook(srv, webhookTestReq{projectID: "p-pipe", deliveryID: "ai-2", event: "check_suite", secret: sec, body: cs}), http.StatusAccepted)
	srv.ciAITrigger.wg.Wait()
	if got := spy.calls.Load(); got != 1 {
		t.Fatalf("expected 1 AI call due to 10-min (projectID, taskID) dedup across workflow_run+check_suite, got %d", got)
	}
	srv.store.mu.RLock()
	drafts := len(srv.store.draftRisks["p-pipe"])
	ver := srv.store.projects["p-pipe"].StateVersion
	srv.store.mu.RUnlock()
	if drafts != 1 {
		t.Fatalf("expected 1 quarantined draft_risk, got %d", drafts)
	}
	if ver != 2 {
		t.Fatalf("expected CI_FAILURE NOT to bump state_version (GF-08; seeded v2), got %d", ver)
	}
}
