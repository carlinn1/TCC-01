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

	"github.com/carlinn1/tcc-sistema/internal/api"
	"github.com/carlinn1/tcc-sistema/internal/auth"
)

const strictCSP = "default-src 'self'; script-src 'self'; object-src 'none'"

type loginReq struct {
	Email string    `json:"email"`
	Role  auth.Role `json:"role"`
}

func main() {
	port := envOrDefault("PORT", "8080")
	jwtSecret := envOrDefault("JWT_SECRET", "dev-local-jwt-secret-change-in-prod")
	allowedOrigin := envOrDefault("CORS_ORIGIN", "http://localhost:3000")

	verifier, err := auth.NewVerifier(jwtSecret)
	if err != nil {
		log.Fatalf("init jwt verifier: %v", err)
	}
	apiSrv := api.NewServer(api.NewStore(), verifier)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","service":"core-pm"}`))
	})
	mux.HandleFunc("POST /api/v1/auth/login", handleLogin(verifier))
	mux.Handle("/", apiSrv)

	srv := &http.Server{
		Addr:              "0.0.0.0:" + port,
		Handler:           withSecurityAndCORS(mux, allowedOrigin),
		ReadHeaderTimeout: 10 * time.Second,
	}
	serveWithGracefulShutdown(srv, "core-pm")
}

func handleLogin(verifier *auth.Verifier) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, api.MaxRequestBodyBytes)
		var req loginReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Email) == "" {
			http.Error(w, `{"message":"invalid login payload"}`, http.StatusBadRequest)
			return
		}
		if req.Role == "" {
			req.Role = auth.RoleManager
		}
		token, err := verifier.SignHS256(auth.Claims{
			Sub:  strings.TrimSpace(req.Email),
			Role: req.Role,
			Exp:  time.Now().Add(12 * time.Hour).Unix(),
		})
		if err != nil {
			http.Error(w, `{"message":"invalid role"}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token": token,
			"user":  map[string]any{"sub": req.Email, "role": req.Role},
		})
	}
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
