package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/aicontract"
)

const (
	aiModelsTimeout     = 5 * time.Second
	aiProposeTimeout    = 95 * time.Second
	aiMaxRespBytes      = 1 << 20
	aiMaxCallsPerMinute = 6
	aiTokenHeader       = "X-Internal-Token"
)

// aiProviderOption mirrors the JSON contract consumed by assistant.tsx.
type aiProviderOption = aicontract.ProviderOption

// aiModelsCatalog mirrors GET /internal/v1/models and GET /api/v1/projects/{id}/ai/models.
type aiModelsCatalog = aicontract.ModelsCatalog

type aiProposeReq struct {
	ProjectID    string `json:"project_id"`
	Provider     string `json:"provider,omitempty"`
	Model        string `json:"model,omitempty"`
	SystemPrompt string `json:"system_prompt"`
	UserPrompt   string `json:"user_prompt"`
}

// AIAgentClient calls the isolated ai-agent service over ai-isolated-net (decoupled from provider adapters).
type AIAgentClient interface {
	ListModels(ctx context.Context) (aiModelsCatalog, error)
	Propose(ctx context.Context, req aiProposeReq) (string, error)
}

type aiAgentError struct {
	HTTPStatus     int    `json:"-"`
	ErrorCode      string `json:"error_code"`
	UpstreamStatus int    `json:"upstream_status,omitempty"`
}

func (e *aiAgentError) Error() string {
	return "ai-agent error: " + e.ErrorCode
}

type httpAIAgentClient struct {
	baseURL       string
	token         string
	modelsClient  *http.Client
	proposeClient *http.Client
}

// NewHTTPAIAgentClient builds a redirect-blocking M2M client with differentiated timeouts (GF-05, GF-09).
func NewHTTPAIAgentClient(baseURL, token string) (AIAgentClient, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("invalid AI_AGENT_URL")
	}
	if len(strings.TrimSpace(token)) < 32 {
		return nil, errors.New("AI_AGENT_INTERNAL_TOKEN must be >= 32 characters")
	}
	noRedirect := func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	return &httpAIAgentClient{
		baseURL:       strings.TrimRight(u.String(), "/"),
		token:         strings.TrimSpace(token),
		modelsClient:  &http.Client{Timeout: aiModelsTimeout, CheckRedirect: noRedirect},
		proposeClient: &http.Client{Timeout: aiProposeTimeout, CheckRedirect: noRedirect},
	}, nil
}

type aiHTTPReq struct {
	client *http.Client
	method string
	path   string
	body   []byte
}

func (c *httpAIAgentClient) doRequest(ctx context.Context, r aiHTTPReq) ([]byte, error) {
	var rdr io.Reader
	if r.body != nil {
		rdr = bytes.NewReader(r.body)
	}
	req, err := http.NewRequestWithContext(ctx, r.method, c.baseURL+r.path, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set(aiTokenHeader, c.token)
	if r.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, aiMaxRespBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		ae := &aiAgentError{HTTPStatus: resp.StatusCode, ErrorCode: "UPSTREAM_ERROR"}
		_ = json.Unmarshal(raw, ae)
		return nil, ae
	}
	return raw, nil
}

func (c *httpAIAgentClient) ListModels(ctx context.Context) (aiModelsCatalog, error) {
	raw, err := c.doRequest(ctx, aiHTTPReq{client: c.modelsClient, method: http.MethodGet, path: "/internal/v1/models"})
	if err != nil {
		return aiModelsCatalog{}, err
	}
	var cat aiModelsCatalog
	if err := json.Unmarshal(raw, &cat); err != nil {
		return aiModelsCatalog{}, errors.New("invalid ai-agent catalog response")
	}
	return cat, nil
}

func (c *httpAIAgentClient) Propose(ctx context.Context, req aiProposeReq) (string, error) {
	payload, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	raw, err := c.doRequest(ctx, aiHTTPReq{client: c.proposeClient, method: http.MethodPost, path: "/internal/v1/propose", body: payload})
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

type stubAIAgentClient struct {
	response string
}

func (s stubAIAgentClient) ListModels(_ context.Context) (aiModelsCatalog, error) {
	return aiModelsCatalog{DefaultLabel: "IA simulada", Mode: "stub", Providers: []aiProviderOption{}}, nil
}

func (s stubAIAgentClient) Propose(_ context.Context, req aiProposeReq) (string, error) {
	if req.Provider != "" || req.Model != "" {
		return "", &aiAgentError{HTTPStatus: http.StatusBadRequest, ErrorCode: "UNKNOWN_MODEL"}
	}
	return s.response, nil
}

func resolveAIAgentClient() AIAgentClient {
	baseURL := strings.TrimSpace(os.Getenv("AI_AGENT_URL"))
	token := strings.TrimSpace(os.Getenv("AI_AGENT_INTERNAL_TOKEN"))
	if baseURL != "" {
		if cli, err := NewHTTPAIAgentClient(baseURL, token); err == nil {
			return cli
		}
	}
	return stubAIAgentClient{
		response: `{"action_type":"GENERATE_STATUS_SUMMARY","summary_text":"Cronograma monitorado sob governança fail-closed. Nenhuma mutação direta aplicada."}`,
	}
}

type aiRateLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	history map[string][]time.Time
}

func newAIRateLimiter(limit int) *aiRateLimiter {
	if limit <= 0 {
		limit = aiMaxCallsPerMinute
	}
	return &aiRateLimiter{limit: limit, window: time.Minute, history: make(map[string][]time.Time)}
}

func (rl *aiRateLimiter) Allow(projectID string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := time.Now()
	cutoff := now.Add(-rl.window)
	ts := rl.history[projectID]
	kept := ts[:0]
	for _, t := range ts {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= rl.limit {
		rl.history[projectID] = kept
		return false
	}
	rl.history[projectID] = append(kept, now)
	return true
}
