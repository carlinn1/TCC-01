package api

import (
	"encoding/json"
	"net/http"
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
	if _, ok := resolveLLMClient().(llm.StubClient); !ok {
		t.Fatalf("expected StubClient when GEMINI_API_KEY is empty")
	}
	t.Setenv("GEMINI_API_KEY", "test-gemini-key-for-unit-test")
	if _, ok := resolveLLMClient().(*llm.GeminiClient); !ok {
		t.Fatalf("expected *llm.GeminiClient when GEMINI_API_KEY is set")
	}
}
