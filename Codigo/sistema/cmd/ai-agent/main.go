package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/llm"
)

const (
	minInternalTokenLen = 32
	upstreamLLMTimeout  = 90 * time.Second
)

type agentState struct {
	defaultClient llm.Client
	defaultLabel  string
	defaultMode   string
	catalog       llm.Catalog
	limiter       *llm.RateLimiter
	tokenHash     [32]byte
}

func validateInternalToken(raw string) (string, error) {
	token := strings.TrimSpace(raw)
	if len(token) < minInternalTokenLen {
		return "", fmt.Errorf("AI_AGENT_INTERNAL_TOKEN must be >= %d characters (fail-closed)", minInternalTokenLen)
	}
	return token, nil
}

// AI Agent Service (ai-isolated-net): zero SQL drivers, zero DB credentials (BDD-03 / TM-02).
func main() {
	token, err := validateInternalToken(os.Getenv("AI_AGENT_INTERNAL_TOKEN"))
	if err != nil {
		log.Fatalf("[ai-agent] %v", err)
	}
	client, label, mode, err := resolveDefaultLLM()
	if err != nil {
		log.Fatalf("[ai-agent] init llm client: %v", err)
	}
	log.Printf("[ai-agent] default LLM: %s (mode=%s)", label, mode)

	st := &agentState{
		defaultClient: client,
		defaultLabel:  label,
		defaultMode:   mode,
		catalog:       llm.NewCatalog(),
		limiter:       llm.NewRateLimiter(llm.MaxCallsPerMinute, nil),
		tokenHash:     hashInternalToken(token),
	}
	port := envOrDefault("PORT", "8090")
	srv := &http.Server{
		Addr:              "0.0.0.0:" + port,
		Handler:           st.routes(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      105 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	serveGraceful(srv)
}

func serveGraceful(srv *http.Server) {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	go func() {
		log.Printf("[ai-agent] listening on %s", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[ai-agent] listen error: %v", err)
		}
	}()
	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	log.Println("[ai-agent] shutdown complete")
}

// resolveDefaultLLM honors explicit LLM_PROVIDER and auto-selects Gemini when empty with GEMINI_API_KEY (GF-03).
func resolveDefaultLLM() (llm.Client, string, string, error) {
	provider := strings.ToLower(strings.TrimSpace(os.Getenv("LLM_PROVIDER")))
	geminiKey := strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
	if provider == "" {
		if geminiKey != "" {
			provider = "gemini"
			log.Println("[ai-agent] LLM_PROVIDER empty with GEMINI_API_KEY set; auto-selecting gemini (GF-03)")
		} else {
			provider = "stub"
		}
	}
	return buildClientForProvider(provider, geminiKey)
}

func buildClientForProvider(provider, geminiKey string) (llm.Client, string, string, error) {
	switch provider {
	case "gemini":
		model := envOrDefault("GEMINI_MODEL", "gemini-2.5-flash")
		cli, err := llm.NewGeminiClient(llm.HTTPConfig{
			BaseURL:   envOrDefault("GEMINI_BASE_URL", "https://generativelanguage.googleapis.com"),
			APIKey:    geminiKey,
			Model:     model,
			MaxTokens: llm.DefaultMaxTokens,
			Timeout:   upstreamLLMTimeout,
		})
		return cli, "Gemini 2.5 Flash", "live", err
	case "llama3":
		model := envOrDefault("LLAMA3_MODEL", "llama3")
		cli, err := llm.NewOpenAICompatClient(llm.HTTPConfig{
			BaseURL:   envOrDefault("OLLAMA_BASE_URL", "http://127.0.0.1:11434"),
			APIKey:    strings.TrimSpace(os.Getenv("OLLAMA_API_KEY")),
			Model:     model,
			MaxTokens: llm.DefaultMaxTokens,
			Timeout:   upstreamLLMTimeout,
		})
		return cli, fmt.Sprintf("Llama-3 (%s)", model), "live", err
	case "stub":
		return llm.StubClient{Response: `{"action_type":"GENERATE_STATUS_SUMMARY","summary_text":"Status estável."}`}, "IA simulada", "stub", nil
	default:
		return nil, "", "", fmt.Errorf("unknown LLM_PROVIDER %q (allowed: gemini, llama3, stub)", provider)
	}
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
