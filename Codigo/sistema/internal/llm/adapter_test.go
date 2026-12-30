package llm

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGeminiClientUsesHeaderNotURL(t *testing.T) {
	var seenHeader, seenQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHeader = r.Header.Get("x-goog-api-key")
		seenQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"{\"action_type\":\"GENERATE_STATUS_SUMMARY\"}"}]}}]}`))
	}))
	defer srv.Close()

	client, err := NewGeminiClient(HTTPConfig{BaseURL: srv.URL, APIKey: "gem-secret-key", Model: "gemini-2.5-flash"})
	if err != nil {
		t.Fatalf("NewGeminiClient failed: %v", err)
	}
	out, err := client.GenerateJSON(context.Background(), "sys", "usr")
	if err != nil {
		t.Fatalf("GenerateJSON failed: %v", err)
	}
	if seenHeader != "gem-secret-key" || strings.Contains(seenQuery, "key=") {
		t.Fatalf("GF-06 violation: key must be in header only (hdr=%q query=%q)", seenHeader, seenQuery)
	}
	if !strings.Contains(out, "GENERATE_STATUS_SUMMARY") {
		t.Fatalf("unexpected gemini output: %s", out)
	}
}

func TestOpenAICompatClientLlama3(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"action_type\":\"CREATE_DRAFT_RISK\"}"}}]}`))
	}))
	defer srv.Close()

	client, err := NewOpenAICompatClient(HTTPConfig{BaseURL: srv.URL, Model: "llama3"})
	if err != nil {
		t.Fatalf("NewOpenAICompatClient failed: %v", err)
	}
	out, err := client.GenerateJSON(context.Background(), "sys", "usr")
	if err != nil || !strings.Contains(out, "CREATE_DRAFT_RISK") {
		t.Fatalf("unexpected llama3 output: err=%v out=%s", err, out)
	}
}

func TestRateLimiterSixPerMinuteDeterministic(t *testing.T) {
	now := time.Date(2027, 5, 1, 10, 0, 0, 0, time.UTC)
	rl := NewRateLimiter(6, func() time.Time { return now })

	for i := 0; i < 6; i++ {
		if !rl.Allow("proj-1") {
			t.Fatalf("call %d should be allowed", i+1)
		}
	}
	if rl.Allow("proj-1") {
		t.Fatal("7th call in same minute must be blocked (RNF07)")
	}
	now = now.Add(61 * time.Second)
	if !rl.Allow("proj-1") {
		t.Fatal("call after 60s window must be allowed")
	}
}

func TestOpenAICompatPreservesProviderFailureStatus(t *testing.T) {
	for _, tc := range []struct {
		name       string
		httpStatus int
		body       string
	}{
		{"HTTP error", http.StatusTooManyRequests, `{"error":{"message":"private provider detail"}}`},
		{"embedded error", http.StatusOK, `{"error":{"code":429,"message":"private provider detail"},"choices":[]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.httpStatus)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			client, err := NewOpenAICompatClient(HTTPConfig{BaseURL: srv.URL})
			if err != nil {
				t.Fatal(err)
			}
			_, err = client.GenerateJSON(context.Background(), "system", "user")
			var upstream *UpstreamError
			if !errors.As(err, &upstream) || upstream.Status != http.StatusTooManyRequests {
				t.Fatalf("expected upstream rate limit, got %v", err)
			}
			if strings.Contains(err.Error(), "private provider detail") {
				t.Fatal("provider detail escaped the adapter")
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGeminiClientHonorsMaxTokensAndBlocksRedirects(t *testing.T) {
	var seenBody string
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		seenBody = string(b)
		return &http.Response{
			StatusCode: http.StatusFound,
			Header:     http.Header{"Location": []string{"http://evil.example/steal"}},
			Body:       http.NoBody,
		}, nil
	})
	client, err := NewGeminiClient(HTTPConfig{BaseURL: "https://generativelanguage.googleapis.com", APIKey: "k", MaxTokens: 512, Transport: rt})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.GenerateJSON(context.Background(), "sys", "usr")
	var up *UpstreamError
	if !errors.As(err, &up) || up.Status != http.StatusFound {
		t.Fatalf("expected 302 blocked without redirect follow, got %v", err)
	}
	if !strings.Contains(seenBody, `"maxOutputTokens":512`) {
		t.Fatalf("expected maxOutputTokens=512, got %s", seenBody)
	}
}

func TestCatalogCanonicalKeysOnlyAndMaxTokens1024(t *testing.T) {
	t.Setenv("GROQ_API_KEY", "")
	t.Setenv("GROQ", "legacy-alias-must-be-ignored")
	cat := NewCatalog()
	if cat.Options()[1].Configured {
		t.Fatal("GF-06: legacy alias GROQ must not configure provider")
	}
	t.Setenv("GROQ_API_KEY", "canonical-groq-key")
	cat = NewCatalog()
	if !cat.Options()[1].Configured {
		t.Fatal("expected canonical GROQ_API_KEY to configure Groq")
	}
	cli, err := cat.Client("groq", "openai/gpt-oss-120b")
	if err != nil {
		t.Fatal(err)
	}
	oc, ok := cli.(*OpenAICompatClient)
	if !ok || oc.cfg.MaxTokens != 1024 {
		t.Fatalf("RNF07: expected MaxTokens=1024, got %+v", oc)
	}
}
