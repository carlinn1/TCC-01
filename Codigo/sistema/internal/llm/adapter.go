package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	DefaultMaxTokens   = 1024
	DefaultHTTPTimeout = 30 * time.Second
	MaxResponseBytes   = 1 << 20
	MaxCallsPerMinute  = 6
)

// Client is the provider-agnostic LLM interface (Llama-3, Gemini 2.5 Flash, Stub).
type Client interface {
	GenerateJSON(ctx context.Context, systemPrompt, userPrompt string) (string, error)
}

// RateLimiter enforces max 6 LLM calls per minute per project (RNF07 / TM-05 / GF-08).
type RateLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	nowFn   func() time.Time
	history map[string][]time.Time
}

// NewRateLimiter creates a thread-safe per-project rate limiter.
func NewRateLimiter(limit int, nowFn func() time.Time) *RateLimiter {
	if limit <= 0 {
		limit = MaxCallsPerMinute
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	return &RateLimiter{
		limit:   limit,
		window:  time.Minute,
		nowFn:   nowFn,
		history: make(map[string][]time.Time),
	}
}

// Allow checks and records one invocation for projectID, pruning expired timestamps (GF-08).
func (rl *RateLimiter) Allow(projectID string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := rl.nowFn()
	cutoff := now.Add(-rl.window)
	kept := pruneWindow(rl.history[projectID], cutoff)
	if len(kept) >= rl.limit {
		rl.history[projectID] = kept
		return false
	}
	rl.history[projectID] = append(kept, now)
	return true
}

func pruneWindow(ts []time.Time, cutoff time.Time) []time.Time {
	kept := ts[:0]
	for _, t := range ts {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	return kept
}

// HTTPConfig configures OpenAI-compatible (Llama-3) or Gemini 2.5 Flash clients.
type HTTPConfig struct {
	BaseURL         string
	APIKey          string
	Model           string
	Timeout         time.Duration
	MaxTokens       int
	DisableThinking bool
	Transport       http.RoundTripper // optional; defaults to http.DefaultTransport (ProxyFromEnvironment)
}

func newHardenedHTTPClient(timeout time.Duration, transport http.RoundTripper) *http.Client {
	if timeout <= 0 {
		timeout = DefaultHTTPTimeout
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		// GF-08: block all redirects so API keys and Authorization headers never leak or downgrade to HTTP.
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func validateBaseURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return errors.New("invalid llm base url")
	}
	if u.Scheme == "https" {
		return nil
	}
	host := u.Hostname()
	if u.Scheme == "http" && (host == "127.0.0.1" || host == "localhost") {
		return nil
	}
	return errors.New("llm base url must use https (or loopback http for local Ollama/tests)")
}

// UpstreamError reports a provider failure without including the upstream body.
type UpstreamError struct {
	Status int
}

func (e *UpstreamError) Error() string {
	return fmt.Sprintf("llm upstream status %d", e.Status)
}

// OpenAICompatClient targets Llama-3 (Ollama/vLLM/OpenAI-compatible) at temperature=0.0.
type OpenAICompatClient struct {
	cfg    HTTPConfig
	client *http.Client
}

// NewOpenAICompatClient constructs a validated Llama-3 OpenAI-compatible client.
func NewOpenAICompatClient(cfg HTTPConfig) (*OpenAICompatClient, error) {
	if err := validateBaseURL(cfg.BaseURL); err != nil {
		return nil, err
	}
	if cfg.Model == "" {
		cfg.Model = "llama3"
	}
	if cfg.MaxTokens <= 0 {
		cfg.MaxTokens = DefaultMaxTokens
	}
	return &OpenAICompatClient{cfg: cfg, client: newHardenedHTTPClient(cfg.Timeout, cfg.Transport)}, nil
}

// GenerateJSON calls /v1/chat/completions with deterministic sampling.
func (c *OpenAICompatClient) GenerateJSON(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
	body := map[string]any{
		"model":       c.cfg.Model,
		"temperature": 0.0,
		"max_tokens":  c.cfg.MaxTokens,
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": userPrompt},
		},
	}
	if c.cfg.DisableThinking {
		body["chat_template_kwargs"] = map[string]bool{"enable_thinking": false}
	}
	raw, err := c.doPost(ctx, strings.TrimRight(c.cfg.BaseURL, "/")+"/v1/chat/completions", body)
	if err != nil {
		return "", err
	}
	return parseOpenAIContent(raw)
}

func parseOpenAIContent(raw []byte) (string, error) {
	var resp struct {
		Error *struct {
			Code json.RawMessage `json:"code"`
		} `json:"error"`
		Choices []struct {
			Message      struct{ Content string } `json:"message"`
			FinishReason string                   `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", errors.New("invalid openai-compatible response")
	}
	if resp.Error != nil {
		var status int
		_ = json.Unmarshal(resp.Error.Code, &status)
		return "", &UpstreamError{Status: status}
	}
	if len(resp.Choices) == 0 || resp.Choices[0].FinishReason == "error" {
		return "", errors.New("incomplete openai-compatible response")
	}
	content := resp.Choices[0].Message.Content
	if strings.TrimSpace(content) == "" {
		return "", errors.New("empty openai-compatible response")
	}
	return content, nil
}

func (c *OpenAICompatClient) doPost(ctx context.Context, endpoint string, payload any) ([]byte, error) {
	buf, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(buf))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	}
	return executeLimited(c.client, req)
}

// GeminiClient targets Gemini 2.5 Flash (free tier) with x-goog-api-key header (GF-06).
type GeminiClient struct {
	cfg    HTTPConfig
	client *http.Client
}

// NewGeminiClient constructs a validated Gemini 2.5 Flash client.
func NewGeminiClient(cfg HTTPConfig) (*GeminiClient, error) {
	if err := validateBaseURL(cfg.BaseURL); err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, errors.New("gemini api key is required")
	}
	if cfg.Model == "" {
		cfg.Model = "gemini-2.5-flash"
	}
	if cfg.MaxTokens <= 0 {
		cfg.MaxTokens = DefaultMaxTokens
	}
	return &GeminiClient{cfg: cfg, client: newHardenedHTTPClient(cfg.Timeout, cfg.Transport)}, nil
}

// GenerateJSON calls Gemini generateContent with x-goog-api-key header (never in URL — GF-06).
func (g *GeminiClient) GenerateJSON(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
	endpoint := fmt.Sprintf("%s/v1beta/models/%s:generateContent", strings.TrimRight(g.cfg.BaseURL, "/"), g.cfg.Model)
	payload := map[string]any{
		"systemInstruction": map[string]any{"parts": []map[string]string{{"text": systemPrompt}}},
		"contents":          []map[string]any{{"role": "user", "parts": []map[string]string{{"text": userPrompt}}}},
		"generationConfig": map[string]any{
			"temperature":      0.0,
			"maxOutputTokens":  g.cfg.MaxTokens,
			"responseMimeType": "application/json",
		},
	}
	buf, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(buf))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", g.cfg.APIKey)

	raw, err := executeLimited(g.client, req)
	if err != nil {
		return "", err
	}
	return extractGeminiText(raw)
}

func extractGeminiText(raw []byte) (string, error) {
	var resp struct {
		Candidates []struct {
			Content struct {
				Parts []struct{ Text string } `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || len(resp.Candidates) == 0 || len(resp.Candidates[0].Content.Parts) == 0 {
		return "", errors.New("invalid gemini response")
	}
	text := strings.TrimSpace(resp.Candidates[0].Content.Parts[0].Text)
	if strings.HasPrefix(text, "```") {
		if idx := strings.Index(text, "\n"); idx >= 0 {
			text = strings.TrimSpace(text[idx+1:])
		}
		text = strings.TrimSpace(strings.TrimSuffix(text, "```"))
	}
	return text, nil
}

func executeLimited(client *http.Client, req *http.Request) ([]byte, error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &UpstreamError{Status: resp.StatusCode}
	}
	return io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes))
}

// StubClient provides deterministic offline responses for CI/TDD.
type StubClient struct{ Response string }

func (s StubClient) GenerateJSON(_ context.Context, _, _ string) (string, error) {
	return s.Response, nil
}
