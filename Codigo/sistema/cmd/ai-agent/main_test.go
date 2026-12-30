package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/carlinn1/tcc-sistema/internal/llm"
)

const testM2MToken = "0123456789abcdef0123456789abcdef"

type errLLM struct{ err error }

func (e errLLM) GenerateJSON(_ context.Context, _, _ string) (string, error) { return "", e.err }

func newTestAgentState(cli llm.Client, label, mode string) *agentState {
	return &agentState{
		defaultClient: cli,
		defaultLabel:  label,
		defaultMode:   mode,
		catalog:       llm.NewCatalog(),
		limiter:       llm.NewRateLimiter(llm.MaxCallsPerMinute, nil),
		tokenHash:     hashInternalToken(testM2MToken),
	}
}

func assertModelsCatalogPayload(t *testing.T, raw []byte) {
	t.Helper()
	var body struct {
		DefaultLabel string               `json:"default_label"`
		Mode         string               `json:"mode"`
		Providers    []llm.ProviderOption `json:"providers"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	if body.DefaultLabel != "Gemini 2.5 Flash" || body.Mode != "live" || len(body.Providers) != 3 || !body.Providers[1].Configured {
		t.Fatalf("unexpected catalog schema: %+v", body)
	}
}

// BDD-02: M2M auth, /healthz exempt, /models exact schema, required project_id, and typed errors without secret leak.
func TestAgentM2MAuthHealthzAndModelsSchema(t *testing.T) {
	t.Setenv("GROQ_API_KEY", "super-secret-groq-key")
	t.Setenv("GROQ", "")
	handler := newTestAgentState(llm.StubClient{Response: `{"ok":true}`}, "Gemini 2.5 Flash", "live").routes()

	hz := httptest.NewRecorder()
	handler.ServeHTTP(hz, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if hz.Code != http.StatusOK {
		t.Fatalf("healthz must stay public, got %d", hz.Code)
	}
	unauth := httptest.NewRecorder()
	handler.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, "/internal/v1/models", nil))
	if unauth.Code != http.StatusUnauthorized || !strings.Contains(unauth.Body.String(), "INTERNAL_AUTH") {
		t.Fatalf("expected 401 INTERNAL_AUTH, got %d %s", unauth.Code, unauth.Body.String())
	}
	req := httptest.NewRequest(http.MethodGet, "/internal/v1/models", nil)
	req.Header.Set(internalTokenHeader, testM2MToken)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "super-secret-groq-key") {
		t.Fatalf("unexpected /models response: %d %s", rec.Code, rec.Body.String())
	}
	assertModelsCatalogPayload(t, rec.Body.Bytes())
}

func TestAgentProposeValidationCatalogAndUpstreamErrors(t *testing.T) {
	wrapped := fmt.Errorf("secret-provider-body: %w", &llm.UpstreamError{Status: http.StatusTooManyRequests})
	st := newTestAgentState(errLLM{err: wrapped}, "IA simulada", "stub")
	handler := st.routes()

	post := func(payload string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/internal/v1/propose", strings.NewReader(payload))
		r.Header.Set(internalTokenHeader, testM2MToken)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	if rec := post(`{"system_prompt":"s","user_prompt":"u"}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "MISSING_PROJECT_ID") {
		t.Fatalf("expected 400 MISSING_PROJECT_ID, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := post(`{"project_id":"p1","provider":"groq","model":"nvidia/nemotron-3.5-super-vl:free"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 UNKNOWN_MODEL, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := post(`{"project_id":"p1","provider":"nvidia","model":"deepseek-ai/deepseek-v4.1-flash"}`); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 UNAVAILABLE_MODEL, got %d %s", rec.Code, rec.Body.String())
	}
	rec := post(`{"project_id":"p1","system_prompt":"s","user_prompt":"u"}`)
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), `"upstream_status":429`) {
		t.Fatalf("expected 429 UPSTREAM_ERROR, got %d %s", rec.Code, rec.Body.String())
	}
	if _, err := validateInternalToken("too-short-token"); err == nil {
		t.Fatal("expected fail-closed error for internal token < 32 chars")
	}
	if strings.Contains(rec.Body.String(), "secret-provider-body") {
		t.Fatalf("upstream response leaked provider body: %s", rec.Body.String())
	}
}

func assertResolvedLLM(t *testing.T, wantMode, wantLabel string) llm.Client {
	t.Helper()
	cli, label, mode, err := resolveDefaultLLM()
	if err != nil || mode != wantMode {
		t.Fatalf("got mode=%q label=%q err=%v; want mode=%q", mode, label, err, wantMode)
	}
	if wantLabel != "" && label != wantLabel {
		t.Fatalf("got label=%q; want %q", label, wantLabel)
	}
	return cli
}

func TestResolveDefaultLLMPrecedenceAndAutoGemini(t *testing.T) {
	t.Setenv("LLM_PROVIDER", "")
	t.Setenv("GEMINI_API_KEY", "")
	assertResolvedLLM(t, "stub", "IA simulada")

	t.Setenv("GEMINI_API_KEY", "test-gem-key")
	if _, ok := assertResolvedLLM(t, "live", "").(*llm.GeminiClient); !ok {
		t.Fatalf("GF-03: expected *llm.GeminiClient")
	}
	t.Setenv("LLM_PROVIDER", "stub")
	assertResolvedLLM(t, "stub", "")

	t.Setenv("LLM_PROVIDER", "llama3")
	t.Setenv("LLAMA3_MODEL", "llama3.1:8b")
	if _, ok := assertResolvedLLM(t, "live", "Llama-3 (llama3.1:8b)").(*llm.OpenAICompatClient); !ok {
		t.Fatalf("expected *llm.OpenAICompatClient")
	}
	t.Setenv("LLM_PROVIDER", "invalid-provider")
	if _, _, _, err := resolveDefaultLLM(); err == nil {
		t.Fatal("expected fail-closed error on unknown LLM_PROVIDER")
	}
}
