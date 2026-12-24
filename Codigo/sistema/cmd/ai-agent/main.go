package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/llm"
)

// AI Agent Service (ai-isolated-net): zero SQL drivers, zero DB credentials (TM-02 / GF-09).
func main() {
	port := envOrDefault("PORT", "8081")
	client, err := buildLLMClient()
	if err != nil {
		log.Fatalf("[ai-agent] init llm client: %v", err)
	}
	limiter := llm.NewRateLimiter(llm.MaxCallsPerMinute, nil)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","service":"ai-agent"}`))
	})
	mux.HandleFunc("POST /internal/v1/propose", handlePropose(client, limiter))

	srv := &http.Server{Addr: "0.0.0.0:" + port, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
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

func buildLLMClient() (llm.Client, error) {
	switch strings.ToLower(envOrDefault("LLM_PROVIDER", "stub")) {
	case "gemini":
		return llm.NewGeminiClient(llm.HTTPConfig{
			BaseURL: envOrDefault("GEMINI_BASE_URL", "https://generativelanguage.googleapis.com"),
			APIKey:  os.Getenv("GEMINI_API_KEY"),
			Model:   envOrDefault("GEMINI_MODEL", "gemini-2.5-flash"),
		})
	case "llama3":
		return llm.NewOpenAICompatClient(llm.HTTPConfig{
			BaseURL: envOrDefault("OLLAMA_BASE_URL", "http://127.0.0.1:11434"),
			APIKey:  os.Getenv("OLLAMA_API_KEY"),
			Model:   envOrDefault("LLAMA3_MODEL", "llama3"),
		})
	default:
		return llm.StubClient{Response: `{"action_type":"GENERATE_STATUS_SUMMARY","summary_text":"Status estável."}`}, nil
	}
}

func handlePropose(client llm.Client, limiter *llm.RateLimiter) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ProjectID    string `json:"project_id"`
			SystemPrompt string `json:"system_prompt"`
			UserPrompt   string `json:"user_prompt"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		if !limiter.Allow(req.ProjectID) {
			http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
			return
		}
		out, err := client.GenerateJSON(r.Context(), req.SystemPrompt, req.UserPrompt)
		if err != nil {
			http.Error(w, "llm upstream error", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(out))
	}
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
