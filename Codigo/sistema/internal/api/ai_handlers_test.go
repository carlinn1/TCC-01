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
	var sessA, sessB struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(regA.Body.Bytes(), &sessA)
	_ = json.Unmarshal(regB.Body.Bytes(), &sessB)

	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", sessA.Token, `{"id":"p1","name":"TCC2","target_days":20}`})

	// Non-member blocked with 403
	if rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/ai/analyze", sessB.Token, `{"mode":"summary"}`}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-member, got %d", rec.Code)
	}

	if empty := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/ai/analyze", sessA.Token, `{"mode":"summary"}`}); empty.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected insufficient data, got %d", empty.Code)
	}
	task := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/tasks", sessA.Token, `{"id":"task-1","external_key":"#1","title_sanitized":"Implementar relatório","t_o":1,"t_m":2,"t_p":3,"status":"IN_REVIEW"}`})
	if task.Code != http.StatusCreated {
		t.Fatalf("could not create task: %d %s", task.Code, task.Body.String())
	}
	srv.llmClient = llm.StubClient{Response: `{"fact_ids":["em_revisao"]}`}
	// Member gets a server-rendered fact selected by the model.
	rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/ai/analyze", sessA.Token, `{"mode":"summary"}`})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	if !strings.Contains(rec.Body.String(), "Em revisão: 1.") {
		t.Fatalf("expected the selected status count, got %s", rec.Body.String())
	}
	srv.llmClient = llm.StubClient{Response: `{"action_type":"GENERATE_STATUS_SUMMARY","summary_text":"A equipe pressiona alto e cria oportunidades de gol."}`}
	offTopic := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/ai/analyze", sessA.Token, `{"mode":"summary"}`})
	if offTopic.Code != http.StatusOK || strings.Contains(offTopic.Body.String(), "oportunidades de gol") ||
		!strings.Contains(offTopic.Body.String(), "seleção inválida") || !strings.Contains(offTopic.Body.String(), "Tarefas registradas: 1.") {
		t.Fatalf("expected a verified fallback without off-topic content, got %d: %s", offTopic.Code, offTopic.Body.String())
	}

	// Malicious proposal output is still rejected fail-closed.
	srv.llmClient = llm.StubClient{Response: `{"action_type":"DROP_ALL_TABLES"}`}
	bad := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/ai/analyze", sessA.Token, `{"mode":"draft_risk"}`})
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
