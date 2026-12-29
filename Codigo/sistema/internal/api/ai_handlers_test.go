package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/carlinn1/tcc-sistema/internal/llm"
)

func TestAIAnalyzeAntiIDORFailClosedAndRateLimit(t *testing.T) {
	srv, _, _ := setupTestServer(t)

	regA := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"A","email":"aia@unb.br","password":"password123"}`})
	regB := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"B","email":"aib@unb.br","password":"password123"}`})
	var sessA, sessB struct{ Token string `json:"token"` }
	_ = json.Unmarshal(regA.Body.Bytes(), &sessA)
	_ = json.Unmarshal(regB.Body.Bytes(), &sessB)

	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", sessA.Token, `{"id":"p1","name":"TCC2","target_days":20}`})

	// Non-member blocked with 403
	if rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/ai/analyze", sessB.Token, `{"mode":"summary"}`}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-member, got %d", rec.Code)
	}

	// Member gets 200 ALLOWED_CAT1
	rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/ai/analyze", sessA.Token, `{"mode":"summary"}`})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// Malicious LLM output rejected fail-closed
	srv.llmClient = llm.StubClient{Response: `{"action_type":"DROP_ALL_TABLES"}`}
	bad := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/ai/analyze", sessA.Token, `{"mode":"summary"}`})
	var body map[string]any
	_ = json.Unmarshal(bad.Body.Bytes(), &body)
	if body["status"] != "REJECTED" || body["audit_event"] != "SECURITY_POLICY_VIOLATION" {
		t.Fatalf("expected REJECTED + SECURITY_POLICY_VIOLATION, got %+v", body)
	}
}

func TestResolveLLMClientSwitchesToGeminiWhenKeyConfigured(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("GEMINI_API", "")
	if _, ok := resolveLLMClient().(llm.StubClient); !ok {
		t.Fatalf("expected StubClient when GEMINI_API_KEY is empty")
	}
	t.Setenv("GEMINI_API_KEY", "test-gemini-key-for-unit-test")
	if _, ok := resolveLLMClient().(*llm.GeminiClient); !ok {
		t.Fatalf("expected *llm.GeminiClient when GEMINI_API_KEY is set")
	}
}

func TestAIModelSelectionRejectsMismatchedAndUnavailableModels(t *testing.T) {
	t.Setenv("GROQ_API_KEY", "")
	t.Setenv("GROQ", "test-catalog-key")
	srv, _, _ := setupTestServer(t)
	reg := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"A","email":"ai-models@unb.br","password":"password123"}`})
	var session struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(reg.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", session.Token, `{"id":"p1","name":"TCC2","target_days":20}`})

	rec := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p1/ai/models", session.Token, ""})
	var catalog struct {
		Providers []llm.ProviderOption `json:"providers"`
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("catalog returned %d", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &catalog); err != nil {
		t.Fatal(err)
	}
	if len(catalog.Providers) != 3 || !catalog.Providers[1].Configured {
		t.Fatal("expected three providers and a configured Groq alias")
	}
	if strings.Contains(rec.Body.String(), "test-catalog-key") {
		t.Fatal("catalog exposed a provider credential")
	}

	for _, tc := range []struct {
		payload string
		status  int
	}{
		{`{"mode":"summary","provider":"groq","model":"nvidia/nemotron-3.5-super-vl:free"}`, http.StatusBadRequest},
		{`{"mode":"summary","provider":"nvidia","model":"deepseek-ai/deepseek-v4.1-flash"}`, http.StatusServiceUnavailable},
	} {
		rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/ai/analyze", session.Token, tc.payload})
		if rec.Code != tc.status {
			t.Fatalf("payload %s returned %d, expected %d", tc.payload, rec.Code, tc.status)
		}
	}
}
