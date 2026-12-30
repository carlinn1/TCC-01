package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
)

const testInternalToken = "0123456789abcdef0123456789abcdef"

func newFakeAIAgentServer(t *testing.T, handler http.HandlerFunc) (*httptest.Server, AIAgentClient) {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(aiTokenHeader) != testInternalToken {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error_code":"INTERNAL_AUTH"}`))
			return
		}
		handler(w, r)
	}))
	t.Cleanup(ts.Close)
	cli, err := NewHTTPAIAgentClient(ts.URL, testInternalToken)
	if err != nil {
		t.Fatalf("NewHTTPAIAgentClient: %v", err)
	}
	return ts, cli
}

type testUserSpec struct {
	name  string
	email string
}

func registerUserToken(t *testing.T, srv *Server, u testUserSpec) string {
	t.Helper()
	rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"` + u.name + `","email":"` + u.email + `","password":"password123"}`})
	var sess struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sess); err != nil || sess.Token == "" {
		t.Fatalf("register %s failed: %d %s", u.email, rec.Code, rec.Body.String())
	}
	return sess.Token
}

func seedAIProject(t *testing.T, srv *Server, tokA string) {
	t.Helper()
	if rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", tokA, `{"id":"p1","name":"TCC2","target_days":20}`}); rec.Code != http.StatusCreated {
		t.Fatalf("create project failed: %d %s", rec.Code, rec.Body.String())
	}
	task := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/tasks", tokA, `{"id":"task-1","external_key":"#1","title_sanitized":"Implementar relatório","t_o":1,"t_m":2,"t_p":3,"status":"IN_REVIEW"}`})
	if task.Code != http.StatusCreated {
		t.Fatalf("could not create task: %d %s", task.Code, task.Body.String())
	}
}

// BDD-03: core-pm and internal/api production code must hold zero LLM keys or internal/llm imports.
func TestCorePMHasZeroLLMKeysOrImports(t *testing.T) {
	files := []string{
		"../../cmd/core-pm/main.go",
		"server.go",
		"ai_handlers.go",
		"ai_summary.go",
		"ai_agent_client.go",
	}
	forbidden := []string{
		"GEMINI_API_KEY", "GEMINI_API",
		"NVIDIA_API_KEY", "NVIDIA_BUILD_API",
		"GROQ_API_KEY", "GROQ",
		"OPENROUTER_API_KEY", "OPEN_ROUTER",
		"NewGeminiClient", "NewOpenAICompatClient",
		"llm.NewCatalog", "internal/llm",
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		assertNoForbiddenTokens(t, forbiddenCheck{label: f, content: string(raw), tokens: forbidden})
	}
	assertGoListDepsFree(t, "./cmd/core-pm", []string{"internal/llm"})
}

func assertGoListDepsFree(t *testing.T, target string, forbidden []string) {
	t.Helper()
	cmd := exec.Command("go", "list", "-deps", target)
	cmd.Dir = "../.."
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps %s failed: %v\n%s", target, err, string(out))
	}
	assertNoForbiddenTokens(t, forbiddenCheck{label: "go list -deps " + target, content: string(out), tokens: forbidden})
}

type govAssertCtx struct {
	srv         *Server
	tokA        string
	proposeResp *string
}

func assertVerifiedSummaryAndGovernance(t *testing.T, ctx govAssertCtx) {
	t.Helper()
	*ctx.proposeResp = `{"fact_ids":["em_revisao"]}`
	rec := doJSON(ctx.srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/ai/analyze", ctx.tokA, `{"mode":"summary"}`})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Em revisão: 1.") {
		t.Fatalf("expected verified selected fact, got %d: %s", rec.Code, rec.Body.String())
	}
	*ctx.proposeResp = `{"action_type":"GENERATE_STATUS_SUMMARY","summary_text":"A equipe pressiona alto e cria oportunidades de gol."}`
	offTopic := doJSON(ctx.srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/ai/analyze", ctx.tokA, `{"mode":"summary"}`})
	if offTopic.Code != http.StatusOK || strings.Contains(offTopic.Body.String(), "oportunidades de gol") || !strings.Contains(offTopic.Body.String(), "seleção inválida") {
		t.Fatalf("expected verified fallback without off-topic text, got %d: %s", offTopic.Code, offTopic.Body.String())
	}
	*ctx.proposeResp = `{"action_type":"DROP_ALL_TABLES"}`
	bad := doJSON(ctx.srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/ai/analyze", ctx.tokA, `{"mode":"draft_risk"}`})
	var body map[string]any
	_ = json.Unmarshal(bad.Body.Bytes(), &body)
	if body["status"] != "REJECTED" || body["audit_event"] != "SECURITY_POLICY_VIOLATION" {
		t.Fatalf("expected REJECTED + SECURITY_POLICY_VIOLATION, got %+v", body)
	}
}

// BDD-04: core-pm proxies /ai/models and /ai/analyze over X-Internal-Token with fail-closed governance.
func TestAIAnalyzeAntiIDORAndFailClosedOverM2M(t *testing.T) {
	srv, _, _ := setupTestServer(t)
	tokA := registerUserToken(t, srv, testUserSpec{"A", "aia@unb.br"})
	tokB := registerUserToken(t, srv, testUserSpec{"B", "aib@unb.br"})
	seedAIProject(t, srv, tokA)

	var proposeResp string
	_, srv.aiClient = newFakeAIAgentServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/internal/v1/models" {
			_, _ = w.Write([]byte(`{"default_label":"Gemini 2.5 Flash","mode":"live","providers":[{"id":"nvidia","label":"NVIDIA","configured":true,"models":[{"id":"m1","label":"M1"}]}]}`))
			return
		}
		_, _ = w.Write([]byte(proposeResp))
	})

	if rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/ai/analyze", tokB, `{"mode":"summary"}`}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-member, got %d", rec.Code)
	}
	if rec := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p1/ai/models", tokA, ""}); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mode":"live"`) {
		t.Fatalf("expected catalog from ai-agent, got %d: %s", rec.Code, rec.Body.String())
	}
	assertVerifiedSummaryAndGovernance(t, govAssertCtx{srv: srv, tokA: tokA, proposeResp: &proposeResp})
}

func TestAIRateLimitAndClientValidation(t *testing.T) {
	if _, err := NewHTTPAIAgentClient("ftp://invalid", testInternalToken); err == nil {
		t.Fatal("expected error for invalid AI_AGENT_URL scheme")
	}
	if _, err := NewHTTPAIAgentClient("http://ai-agent:8090", "short-token"); err == nil {
		t.Fatal("expected error for short internal token")
	}
	srv, _, _ := setupTestServer(t)
	tok := registerUserToken(t, srv, testUserSpec{"RL", "airl@unb.br"})
	seedAIProject(t, srv, tok)
	_, srv.aiClient = newFakeAIAgentServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"fact_ids":["em_revisao"]}`))
	})
	for i := range aiMaxCallsPerMinute {
		if rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/ai/analyze", tok, `{"mode":"summary"}`}); rec.Code != http.StatusOK {
			t.Fatalf("call %d failed: %d %s", i+1, rec.Code, rec.Body.String())
		}
	}
	if rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/ai/analyze", tok, `{"mode":"summary"}`}); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on call %d, got %d", aiMaxCallsPerMinute+1, rec.Code)
	}
}

// BDD-05: distinguish internal M2M auth errors from provider errors and handle unreachable ai-agent.
func TestAIAgentErrorMappingAndUnreachable(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		body       string
		wantStatus int
		wantSubstr string
		forbid     string
	}{
		{"internal_auth", http.StatusUnauthorized, `{"error_code":"INTERNAL_AUTH"}`, http.StatusBadGateway, "autenticação interna", "provedor recusou"},
		{"upstream_429", http.StatusTooManyRequests, `{"error_code":"UPSTREAM_ERROR","upstream_status":429}`, http.StatusTooManyRequests, "limite de uso", ""},
		{"missing_key", http.StatusServiceUnavailable, `{"error_code":"MISSING_PROVIDER_KEY"}`, http.StatusServiceUnavailable, "sem chave configurada", ""},
		{"unknown_model", http.StatusBadRequest, `{"error_code":"UNKNOWN_MODEL"}`, http.StatusBadRequest, "inválido", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, _ := setupTestServer(t)
			tok := registerUserToken(t, srv, testUserSpec{"Err", tc.name + "@unb.br"})
			seedAIProject(t, srv, tok)
			_, srv.aiClient = newFakeAIAgentServer(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/ai/analyze", tok, `{"mode":"summary"}`})
			if rec.Code != tc.wantStatus || !strings.Contains(rec.Body.String(), tc.wantSubstr) {
				t.Fatalf("got %d %s, want %d containing %q", rec.Code, rec.Body.String(), tc.wantStatus, tc.wantSubstr)
			}
			if tc.forbid != "" && strings.Contains(rec.Body.String(), tc.forbid) {
				t.Fatalf("unexpected substring %q in %s", tc.forbid, rec.Body.String())
			}
		})
	}

	srv, _, _ := setupTestServer(t)
	tok := registerUserToken(t, srv, testUserSpec{"Down", "aidown@unb.br"})
	seedAIProject(t, srv, tok)
	ts, cli := newFakeAIAgentServer(t, func(http.ResponseWriter, *http.Request) {})
	ts.Close()
	srv.aiClient = cli
	rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/ai/analyze", tok, `{"mode":"summary"}`})
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "indisponível") {
		t.Fatalf("expected 502 unavailable when ai-agent is down, got %d %s", rec.Code, rec.Body.String())
	}
}
