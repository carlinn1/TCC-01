package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/carlinn1/tcc-sistema/internal/llm"
)

const internalTokenHeader = "X-Internal-Token"

type agentErrorBody struct {
	ErrorCode      string `json:"error_code"`
	UpstreamStatus int    `json:"upstream_status,omitempty"`
}

type proposeRequest struct {
	ProjectID    string `json:"project_id"`
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	SystemPrompt string `json:"system_prompt"`
	UserPrompt   string `json:"user_prompt"`
}

func hashInternalToken(token string) [32]byte {
	return sha256.Sum256([]byte(token))
}

func writeAgentJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *agentState) routes() http.Handler {
	mux := http.NewServeMux()
	// /healthz is explicitly exempt from X-Internal-Token (GF-05).
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeAgentJSON(w, http.StatusOK, map[string]string{"status": "ok", "service": "ai-agent"})
	})
	mux.Handle("GET /internal/v1/models", s.requireInternalToken(http.HandlerFunc(s.handleModels)))
	mux.Handle("POST /internal/v1/propose", s.requireInternalToken(http.HandlerFunc(s.handlePropose)))
	return mux
}

func (s *agentState) requireInternalToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		provided := strings.TrimSpace(r.Header.Get(internalTokenHeader))
		if provided == "" {
			writeAgentJSON(w, http.StatusUnauthorized, agentErrorBody{ErrorCode: "INTERNAL_AUTH"})
			return
		}
		got := hashInternalToken(provided)
		if subtle.ConstantTimeCompare(got[:], s.tokenHash[:]) != 1 {
			writeAgentJSON(w, http.StatusUnauthorized, agentErrorBody{ErrorCode: "INTERNAL_AUTH"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *agentState) handleModels(w http.ResponseWriter, _ *http.Request) {
	writeAgentJSON(w, http.StatusOK, map[string]any{
		"default_label": s.defaultLabel,
		"mode":          s.defaultMode,
		"providers":     s.catalog.Options(),
	})
}

func (s *agentState) resolveRequestClient(req proposeRequest) (llm.Client, int, string) {
	if req.Provider == "" && req.Model == "" {
		return s.defaultClient, 0, ""
	}
	cli, err := s.catalog.Client(req.Provider, req.Model)
	if err == nil {
		return cli, 0, ""
	}
	if errors.Is(err, llm.ErrMissingProviderKey) {
		return nil, http.StatusServiceUnavailable, "MISSING_PROVIDER_KEY"
	}
	if errors.Is(err, llm.ErrUnavailableModel) {
		return nil, http.StatusServiceUnavailable, "UNAVAILABLE_MODEL"
	}
	return nil, http.StatusBadRequest, "UNKNOWN_MODEL"
}

func (s *agentState) handlePropose(w http.ResponseWriter, r *http.Request) {
	var req proposeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeAgentJSON(w, http.StatusBadRequest, agentErrorBody{ErrorCode: "INVALID_REQUEST"})
		return
	}
	if strings.TrimSpace(req.ProjectID) == "" {
		writeAgentJSON(w, http.StatusBadRequest, agentErrorBody{ErrorCode: "MISSING_PROJECT_ID"})
		return
	}
	if !s.limiter.Allow(req.ProjectID) {
		writeAgentJSON(w, http.StatusTooManyRequests, agentErrorBody{ErrorCode: "RATE_LIMITED"})
		return
	}
	cli, errStatus, errCode := s.resolveRequestClient(req)
	if errStatus != 0 {
		writeAgentJSON(w, errStatus, agentErrorBody{ErrorCode: errCode})
		return
	}
	s.executePropose(proposeExecInput{w: w, r: r, cli: cli, req: req})
}

type proposeExecInput struct {
	w   http.ResponseWriter
	r   *http.Request
	cli llm.Client
	req proposeRequest
}

func (s *agentState) executePropose(in proposeExecInput) {
	out, err := in.cli.GenerateJSON(in.r.Context(), in.req.SystemPrompt, in.req.UserPrompt)
	if err != nil {
		status := http.StatusBadGateway
		var up *llm.UpstreamError
		var upStatus int
		if errors.As(err, &up) {
			upStatus = up.Status
			status = mapUpstreamHTTPStatus(up.Status)
		}
		writeAgentJSON(in.w, status, agentErrorBody{ErrorCode: "UPSTREAM_ERROR", UpstreamStatus: upStatus})
		return
	}
	in.w.Header().Set("Content-Type", "application/json")
	in.w.WriteHeader(http.StatusOK)
	_, _ = in.w.Write([]byte(out))
}

func mapUpstreamHTTPStatus(code int) int {
	switch code {
	case http.StatusTooManyRequests:
		return http.StatusTooManyRequests
	case http.StatusServiceUnavailable, http.StatusNotFound:
		return http.StatusServiceUnavailable
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return http.StatusGatewayTimeout
	default:
		return http.StatusBadGateway
	}
}
