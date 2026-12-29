package api

import (
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/carlinn1/tcc-sistema/internal/audit"
	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/crypto"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/githubsync"
	"github.com/carlinn1/tcc-sistema/internal/llm"
	"github.com/carlinn1/tcc-sistema/internal/simulation"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

const (
	MaxRequestBodyBytes = 1 << 20
	MaxPageLimit        = 100
	DefaultPageLimit    = 20
)

// Store is an in-memory/repository contract for Core PM Service CRUD (RF01, RF02).
type Store struct {
	mu            sync.RWMutex
	projects      map[string]domain.Project
	tasks         map[string][]domain.Task
	deps          map[string][]domain.Dependency
	github        map[string]storedGitHubIntegration
	proposals     map[string][]AIProposalRecord
	draftRisks    map[string][]DraftRiskRecord
	auditLogs     map[string][]audit.LogEntry
	notifications []ProjectNotification
	pullRequests  map[string][]StoredPullRequest
	commits       map[string][]StoredCommit
	ciRuns        map[string][]githubsync.CIRunRecord
	simHistory    map[string][]SimulationHistoryEntry
	syncCursors   map[string]githubsync.RateLimitInfo
}

// NewStore initializes a thread-safe store.
func NewStore() *Store {
	return &Store{
		projects:     make(map[string]domain.Project),
		tasks:        make(map[string][]domain.Task),
		deps:         make(map[string][]domain.Dependency),
		github:       make(map[string]storedGitHubIntegration),
		proposals:    make(map[string][]AIProposalRecord),
		draftRisks:   make(map[string][]DraftRiskRecord),
		auditLogs:    make(map[string][]audit.LogEntry),
		pullRequests: make(map[string][]StoredPullRequest),
		commits:      make(map[string][]StoredCommit),
		ciRuns:       make(map[string][]githubsync.CIRunRecord),
		simHistory:   make(map[string][]SimulationHistoryEntry),
		syncCursors:  make(map[string]githubsync.RateLimitInfo),
	}
}

// Server exposes Core PM Service HTTP routes with JWT/RBAC and pagination (RF01, RF02, RNF01).
type Server struct {
	store             *Store
	users             UserStore
	pg                WorkspacePersister
	verifier          *auth.Verifier
	sealer            *crypto.Sealer
	ghSyncer          *githubsync.Client
	autoSync          *autoSyncScheduler
	llmClient         llm.Client
	llmCatalog        llm.Catalog
	aiLimiter         *llm.RateLimiter
	oauth             OAuthConfig
	oauthNonces       *oauthNonceTracker
	webhookDeliveries *webhookDeliveryTracker
	mux               *http.ServeMux
}

// NewServer wires all REST routes and RBAC guards (uses in-memory UserStore by default).
func NewServer(store *Store, verifier *auth.Verifier) *Server {
	return NewServerWithUsers(store, NewMemoryUserStore(), verifier)
}

// NewServerWithUsers wires all REST routes with an explicit UserStore (PG16 or Memory).
func NewServerWithUsers(store *Store, users UserStore, verifier *auth.Verifier) *Server {
	ghCli, _ := githubsync.NewClient("", 0)
	sealer := resolveSealer()
	s := &Server{
		store: store, users: users, verifier: verifier, sealer: sealer,
		ghSyncer: ghCli, autoSync: newAutoSyncScheduler(defaultAutoSyncConfig()),
		llmClient: resolveLLMClient(), llmCatalog: llm.NewCatalog(), aiLimiter: llm.NewRateLimiter(llm.MaxCallsPerMinute, nil),
		oauth: OAuthConfigFromEnv(), oauthNonces: newOAuthNonceTracker(),
		webhookDeliveries: newWebhookDeliveryTracker(),
		mux:               http.NewServeMux(),
	}
	if wp, ok := users.(WorkspacePersister); ok {
		s.pg = wp
	}
	anyRole := verifier.RequireRoles(auth.RoleManager, auth.RoleDeveloper, auth.RoleAuditor)

	s.mux.HandleFunc("POST /api/v1/auth/register", s.handleRegister)
	s.mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	s.mux.HandleFunc("GET /api/v1/auth/oauth/github/start", s.handleOAuthGitHubStart)
	s.mux.HandleFunc("POST /api/v1/auth/oauth/github/exchange", s.handleOAuthGitHubExchange)
	s.mux.HandleFunc("GET /api/v1/auth/oauth/google/start", s.handleOAuthGoogleStart)
	s.mux.HandleFunc("POST /api/v1/auth/oauth/google/exchange", s.handleOAuthGoogleExchange)
	s.mux.Handle("GET /api/v1/auth/me", anyRole(http.HandlerFunc(s.handleGetMe)))
	s.mux.Handle("PATCH /api/v1/users/me", anyRole(http.HandlerFunc(s.handleUpdateMe)))

	s.mux.HandleFunc("POST /api/v1/webhooks/github/{projectID}", s.handleGitHubWebhook)
	s.mux.Handle("GET /api/v1/github/repositories", anyRole(http.HandlerFunc(s.handleListUserGitHubRepos)))
	s.mux.Handle("POST /api/v1/github/repositories/import", anyRole(http.HandlerFunc(s.handleImportGitHubRepo)))
	s.mux.Handle("GET /api/v1/projects", anyRole(http.HandlerFunc(s.handleListProjects)))
	s.mux.Handle("POST /api/v1/projects", anyRole(http.HandlerFunc(s.handleCreateProject)))
	s.mux.Handle("DELETE /api/v1/projects/{projectID}", anyRole(http.HandlerFunc(s.handleDeleteProject)))
	s.mux.Handle("PATCH /api/v1/projects/{projectID}/icon", anyRole(http.HandlerFunc(s.handleUpdateProjectIcon)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/leave", anyRole(http.HandlerFunc(s.handleLeaveProject)))
	s.mux.Handle("GET /api/v1/notifications", anyRole(http.HandlerFunc(s.handleListNotifications)))
	s.mux.Handle("POST /api/v1/notifications/{notificationID}/respond", anyRole(http.HandlerFunc(s.handleRespondNotification)))
	s.mux.Handle("DELETE /api/v1/notifications/{notificationID}", anyRole(http.HandlerFunc(s.handleDeleteNotification)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/invites", anyRole(http.HandlerFunc(s.handleListProjectInvites)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/invites", anyRole(http.HandlerFunc(s.handleSendProjectInvite)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/members", anyRole(http.HandlerFunc(s.handleListMembers)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/members", anyRole(http.HandlerFunc(s.handleInviteMember)))
	s.mux.Handle("DELETE /api/v1/projects/{projectID}/members/{userID}", anyRole(http.HandlerFunc(s.handleRemoveMember)))
	s.mux.Handle("PUT /api/v1/projects/{projectID}/github", anyRole(http.HandlerFunc(s.handleConfigureGitHub)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/github/sync", anyRole(http.HandlerFunc(s.handleSyncGitHub)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/github/sync-status", anyRole(http.HandlerFunc(s.handleGetSyncStatus)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/github/collaborators", anyRole(http.HandlerFunc(s.handleListGitHubCollaborators)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/ai/models", anyRole(http.HandlerFunc(s.handleAIModels)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/ai/analyze", anyRole(http.HandlerFunc(s.handleAIAnalyze)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/proposals", anyRole(http.HandlerFunc(s.handleListProposals)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/proposals/{proposalID}/decide", anyRole(http.HandlerFunc(s.handleDecideProposal)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/draft-risks", anyRole(http.HandlerFunc(s.handleListDraftRisks)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/draft-risks/{draftID}/decide", anyRole(http.HandlerFunc(s.handleDecideDraftRisk)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/tasks", anyRole(http.HandlerFunc(s.handleListTasks)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/tasks", anyRole(http.HandlerFunc(s.handleCreateTask)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/dependencies", anyRole(http.HandlerFunc(s.handleListDependencies)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/dependencies", anyRole(http.HandlerFunc(s.handleAddDependency)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/simulations", anyRole(http.HandlerFunc(s.handleRunSimulation)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/simulations/history", anyRole(http.HandlerFunc(s.handleSimulationHistory)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/events", anyRole(http.HandlerFunc(s.handleListProjectEvents)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/activity", anyRole(http.HandlerFunc(s.handleListActivity)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/activity/detail", anyRole(http.HandlerFunc(s.handleGetActivityDetail)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/pull-requests", anyRole(http.HandlerFunc(s.handleListPullRequests)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/commits", anyRole(http.HandlerFunc(s.handleListCommits)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/ci-runs", anyRole(http.HandlerFunc(s.handleListCIRuns)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/unlinked", anyRole(http.HandlerFunc(s.handleListUnlinked)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/unlinked/link", anyRole(http.HandlerFunc(s.handleLinkUnlinked)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/tasks/{taskID}", anyRole(http.HandlerFunc(s.handleGetTaskDetail)))
	s.mux.Handle("PATCH /api/v1/projects/{projectID}/tasks/{taskID}/estimate", anyRole(http.HandlerFunc(s.handleUpdateTaskEstimate)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/tasks/bootstrap-from-github", anyRole(http.HandlerFunc(s.handleBootstrapTasksFromGitHub)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/milestones", anyRole(http.HandlerFunc(s.handleListMilestones)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/bottlenecks", anyRole(http.HandlerFunc(s.handleListBottlenecks)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/audit-logs", anyRole(http.HandlerFunc(s.handleListAuditLogs)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/audit-anchors", anyRole(http.HandlerFunc(s.handleListAuditAnchors)))
	return s
}

func resolveLLMClient() llm.Client {
	key := strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
	if key == "" {
		key = strings.TrimSpace(os.Getenv("GEMINI_API"))
	}
	if key != "" {
		baseURL := strings.TrimSpace(os.Getenv("GEMINI_BASE_URL"))
		if baseURL == "" {
			baseURL = "https://generativelanguage.googleapis.com"
		}
		if cli, err := llm.NewGeminiClient(llm.HTTPConfig{BaseURL: baseURL, APIKey: key, Model: "gemini-2.5-flash"}); err == nil {
			return cli
		}
	}
	return defaultStubLLM()
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBodyBytes)
	var p domain.Project
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if p.CRev == 0 {
		p.CRev = domain.DefaultCRev
	}
	if p.Lambda == 0 {
		p.Lambda = domain.DefaultLambda
	}
	if err := domain.ValidateProject(p); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	p.StateVersion = 1
	p.BaselineVersion = 1
	s.store.mu.Lock()
	s.store.projects[p.ID] = p
	s.store.mu.Unlock()
	if s.pg != nil {
		_ = s.pg.UpsertProject(r.Context(), p)
	}
	// GF-01: auto-register creator as MANAGER in project_members
	if claims, ok := auth.ClaimsFromContext(r.Context()); ok && s.users != nil {
		_ = s.users.UpsertProjectMember(r.Context(), storage.ProjectMember{
			ProjectID: p.ID, UserID: claims.Sub, Role: auth.RoleManager,
		}, claims.Sub)
	}
	writeJSON(w, http.StatusCreated, p)
}

func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBodyBytes)
	var t domain.Task
	if err := json.NewDecoder(r.Body).Decode(&t); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	// GF-03: enforce project_id from route to prevent cross-project IDOR
	if t.ProjectID != "" && t.ProjectID != projectID {
		http.Error(w, "cross-project task forbidden", http.StatusBadRequest)
		return
	}
	t.ProjectID = projectID
	t.TitleSanitized = domain.TruncateCodepoints(t.TitleSanitized, domain.MaxTitleCodepoints)
	if err := domain.ValidateTask(t); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.store.mu.Lock()
	s.store.tasks[projectID] = append(s.store.tasks[projectID], t)
	s.store.mu.Unlock()
	if s.pg != nil {
		_ = s.pg.UpsertTask(r.Context(), t)
	}
	writeJSON(w, http.StatusCreated, t)
}

func (s *Server) handleAddDependency(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	if memberRole, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub); err == nil {
		if memberRole != auth.RoleManager {
			writeErr(w, http.StatusForbidden, "manager role required on this project")
			return
		}
	} else if claims.Role != auth.RoleManager {
		writeErr(w, http.StatusForbidden, "manager role required")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBodyBytes)
	var dep domain.Dependency
	if err := json.NewDecoder(r.Body).Decode(&dep); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if dep.ProjectID != "" && dep.ProjectID != projectID {
		http.Error(w, "cross-project dependency forbidden", http.StatusBadRequest)
		return
	}
	dep.ProjectID = projectID

	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	candidate := append(append([]domain.Dependency(nil), s.store.deps[projectID]...), dep)
	if err := domain.ValidateDAG(projectID, s.store.tasks[projectID], candidate); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.store.deps[projectID] = candidate
	if s.pg != nil {
		_ = s.pg.AddDependency(r.Context(), dep)
	}
	writeJSON(w, http.StatusCreated, dep)
}

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	limit, offset, ok := parsePagination(r)
	if !ok {
		http.Error(w, "invalid pagination parameters", http.StatusBadRequest)
		return
	}
	if s.isProjectMember(r, projectID) {
		s.touchProjectSync(r, projectID)
	}
	var all []domain.Task
	if s.pg != nil {
		if rows, err := s.pg.ListTasks(r.Context(), projectID); err == nil {
			all = rows
		}
	}
	if all == nil {
		s.store.mu.RLock()
		all = s.store.tasks[projectID]
		s.store.mu.RUnlock()
	}

	if offset >= len(all) {
		writeJSON(w, http.StatusOK, []domain.Task{})
		return
	}
	end := offset + limit
	if end > len(all) {
		end = len(all)
	}
	writeJSON(w, http.StatusOK, all[offset:end])
}

func parsePagination(r *http.Request) (int, int, bool) {
	limit := DefaultPageLimit
	offset := 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 || v > MaxPageLimit {
			return 0, 0, false
		}
		limit = v
	}
	if raw := r.URL.Query().Get("offset"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			return 0, 0, false
		}
		offset = v
	}
	return limit, offset, true
}

func (s *Server) handleRunSimulation(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	s.store.mu.RLock()
	proj, ok := s.store.projects[projectID]
	tasks := append([]domain.Task(nil), s.store.tasks[projectID]...)
	deps := append([]domain.Dependency(nil), s.store.deps[projectID]...)
	s.store.mu.RUnlock()
	if s.pg != nil {
		if !ok {
			if list, err := s.pg.ListProjectsByUser(r.Context(), claims.Sub); err == nil {
				for _, p := range list {
					if p.ID == projectID {
						proj = p
						ok = true
						break
					}
				}
			}
		}
		if rows, err := s.pg.ListTasks(r.Context(), projectID); err == nil && len(rows) > 0 {
			tasks = rows
		}
		if len(deps) == 0 {
			if rows, err := s.pg.ListDependencies(r.Context(), projectID); err == nil {
				deps = rows
			}
		}
	}
	if !ok {
		http.Error(w, "project not found", http.StatusNotFound)
		return
	}
	allowPartial := r.URL.Query().Get("allow_partial") == "true"
	if r.Body != nil && r.ContentLength > 0 {
		var body struct {
			AllowPartial bool `json:"allow_partial"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxRequestBodyBytes)).Decode(&body); err == nil && body.AllowPartial {
			allowPartial = true
		}
	}
	unestimated := simulation.CountUnestimatedActive(tasks)
	if unestimated > 0 && !allowPartial {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":                  "existem tarefas ativas sem estimativa PERT",
			"message":                "Existem tarefas importadas do GitHub sem estimativa PERT. Preencha-as em Fluxo GitHub → Estimativas para simular.",
			"incomplete_forecast":    true,
			"unestimated_task_count": unestimated,
			"is_partial":             false,
		})
		return
	}
	res, err := simulation.Run(simulation.Config{
		ProjectID: projectID, Tasks: tasks, Deps: deps, Lambda: proj.Lambda, Seed: 42, Iterations: 2000, Workers: 4,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	isPartial := unestimated > 0
	if !isPartial {
		s.recordSimulationHistory(projectID, proj, res)
	}
	alerts := simulation.EvaluateAlerts(res, simulation.AlertPolicy{TargetDays: proj.TargetDays, CritThreshold: 0.70})
	writeJSON(w, http.StatusOK, map[string]any{
		"t_cpm": res.TCPM, "mean_f": res.MeanF, "mcse_mean": res.MCSEMean,
		"p50": res.P50, "p85": res.P85, "p95": res.P95,
		"crit_indices": res.CritIndices, "distribution": computeHistogramBins(res.Samples, 12),
		"is_stale": false, "is_partial": isPartial,
		"incomplete_forecast":    unestimated > 0,
		"unestimated_task_count": unestimated,
		"alerts":                 alerts,
	})
}

func computeHistogramBins(samples []float64, bins int) []int {
	out := make([]int, bins)
	if len(samples) == 0 || bins <= 0 {
		return out
	}
	minV, maxV := samples[0], samples[0]
	for _, v := range samples[1:] {
		if v < minV {
			minV = v
		}
		if v > maxV {
			maxV = v
		}
	}
	span := maxV - minV
	if span <= 0 {
		out[bins/2] = 100
		return out
	}
	maxCount := 0
	for _, v := range samples {
		idx := int(((v - minV) / span) * float64(bins))
		if idx >= bins {
			idx = bins - 1
		}
		out[idx]++
		if out[idx] > maxCount {
			maxCount = out[idx]
		}
	}
	if maxCount > 0 {
		for i := range out {
			out[i] = (out[i] * 100) / maxCount
		}
	}
	return out
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
