package main

import (
	"bufio"
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/carlinn1/tcc-sistema/internal/api"
	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/simulation"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

// GF-05: allow data: exclusively for img-src (avatars) while keeping script-src 'self' and object-src 'none'.
const strictCSP = "default-src 'self'; script-src 'self'; img-src 'self' data:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'"

func buildCorePMHandler(apiSrv *api.Server, allowedOrigin string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","service":"core-pm"}`))
	})
	mux.Handle("/", apiSrv)
	return withSecurityAndCORS(mux, allowedOrigin)
}

func logAIAgentMode(dbURL string) {
	aiURL := strings.TrimSpace(os.Getenv("AI_AGENT_URL"))
	aiToken := strings.TrimSpace(os.Getenv("AI_AGENT_INTERNAL_TOKEN"))
	if dbURL != "" && aiURL == "" {
		log.Fatal("[core-pm] AI_AGENT_URL is required when DATABASE_URL is configured (fail-closed)")
	}
	if (dbURL != "" || aiURL != "") && len(aiToken) < 32 {
		log.Fatal("[core-pm] AI_AGENT_INTERNAL_TOKEN must be >= 32 characters when DATABASE_URL or AI_AGENT_URL is configured")
	}
	if aiURL != "" {
		if _, err := api.NewHTTPAIAgentClient(aiURL, aiToken); err != nil {
			log.Fatalf("[core-pm] invalid AI_AGENT_URL/token configuration (fail-closed): %v", err)
		}
		log.Printf("[core-pm] AI delegated to isolated ai-agent at %s", aiURL)
		return
	}
	log.Println("[core-pm] AI_AGENT_URL not set; using offline stub (dev/test mode)")
}

func validateStartupCorrelationEnv() {
	raw := strings.TrimSpace(os.Getenv("SIM_CORRELATION_RHO"))
	if raw == "" {
		return
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || simulation.ValidateCorrelationRho(v) != nil {
		log.Fatalf("[core-pm] invalid SIM_CORRELATION_RHO=%q (must be finite in [0, 0.99])", raw)
	}
}

func main() {
	loadLocalEnvFile(".env")
	validateStartupCorrelationEnv()
	port := envOrDefault("PORT", "8080")
	allowedOrigin := envOrDefault("CORS_ORIGIN", "http://localhost:3000")
	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dbURL != "" && len(strings.TrimSpace(os.Getenv("SECRETS_ENCRYPTION_KEY"))) != 32 {
		log.Fatal("[core-pm] SECRETS_ENCRYPTION_KEY (32 bytes) is required when DATABASE_URL is configured (GF-03)")
	}
	verifier, err := auth.NewVerifier(resolveJWTSecret(dbURL))
	if err != nil {
		log.Fatalf("[core-pm] init jwt verifier: %v", err)
	}
	userStore, cleanup := initUserStore(dbURL)
	defer cleanup()
	logAIAgentMode(dbURL)

	apiSrv := api.NewServerWithUsers(api.NewStore(), userStore, verifier)
	autoSyncCtx, stopAutoSync := context.WithCancel(context.Background())
	apiSrv.StartAutoSync(autoSyncCtx)
	apiSrv.StartWebhookDebouncer(autoSyncCtx)
	defer func() { stopAutoSync(); apiSrv.StopAutoSync(); apiSrv.StopWebhookDebouncer() }()

	srv := &http.Server{Addr: "0.0.0.0:" + port, Handler: buildCorePMHandler(apiSrv, allowedOrigin), ReadHeaderTimeout: 10 * time.Second}
	serveWithGracefulShutdown(srv, "core-pm")
}

func loadLocalEnvFile(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\uFEFF"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if k != "" && os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
}

func resolveJWTSecret(dbURL string) string {
	secret := strings.TrimSpace(os.Getenv("JWT_SECRET"))
	if dbURL != "" && len(secret) < 32 {
		log.Fatal("[core-pm] JWT_SECRET must be >= 32 bytes when DATABASE_URL is configured (GF-07)")
	}
	if secret == "" {
		return "dev-local-jwt-secret-change-in-prod-32bytes"
	}
	return secret
}

func initUserStore(dbURL string) (api.UserStore, func()) {
	if dbURL == "" {
		log.Println("[core-pm] DATABASE_URL not set; using in-memory UserStore")
		return api.NewMemoryUserStore(), func() {}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		log.Fatalf("[core-pm] pgxpool.New failed: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		log.Fatalf("[core-pm] postgres ping failed: %v", err)
	}
	adapter, err := storage.NewPgxAdapter(pool)
	if err != nil {
		pool.Close()
		log.Fatalf("[core-pm] pgx adapter failed: %v", err)
	}
	repo, err := storage.NewPostgresRepository(adapter)
	if err != nil {
		pool.Close()
		log.Fatalf("[core-pm] postgres repository failed: %v", err)
	}
	log.Println("[core-pm] connected to PostgreSQL 16 via pgxpool (full workspace persistence enabled, restricted runtime role expected)")
	return repo, pool.Close
}

func withSecurityAndCORS(next http.Handler, allowedOrigin string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", strictCSP)
		w.Header().Set("Access-Control-Allow-Origin", allowedOrigin)
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func serveWithGracefulShutdown(srv *http.Server, name string) {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	go func() {
		log.Printf("[%s] listening on %s", name, srv.Addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[%s] listen error: %v", name, err)
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	log.Printf("[%s] shutdown complete", name)
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
