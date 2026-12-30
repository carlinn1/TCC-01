package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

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
	ghProjects        *githubsync.ProjectsClient
	boards            *boardsCache
	autoSync          *autoSyncScheduler
	llmClient         llm.Client
	llmCatalog        llm.Catalog
	aiLimiter         *llm.RateLimiter
	oauth             OAuthConfig
	oauthNonces       *oauthNonceTracker
	syncNameMu        sync.Mutex
	syncNameLast      map[string]time.Time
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
	ghProjCli, _ := githubsync.NewProjectsClient("", 0)
	sealer := resolveSealer()
	s := &Server{
		store: store, users: users, verifier: verifier, sealer: sealer,
		ghSyncer: ghCli, ghProjects: ghProjCli, boards: newBoardsCache(), autoSync: newAutoSyncScheduler(defaultAutoSyncConfig()),
		llmClient: resolveLLMClient(), llmCatalog: llm.NewCatalog(), aiLimiter: llm.NewRateLimiter(llm.MaxCallsPerMinute, nil),
		oauth: OAuthConfigFromEnv(), oauthNonces: newOAuthNonceTracker(),
		syncNameLast:      make(map[string]time.Time),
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
	s.mux.Handle("POST /api/v1/users/me/sync-github-name", anyRole(http.HandlerFunc(s.handleSyncGitHubName)))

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
	s.mux.Handle("GET /api/v1/projects/{projectID}/github/boards", anyRole(http.HandlerFunc(s.handleListBoards)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/github/boards/available", anyRole(http.HandlerFunc(s.handleListAvailableBoards)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/github/boards", anyRole(http.HandlerFunc(s.handleCreateBoard)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/github/boards/link", anyRole(http.HandlerFunc(s.handleLinkBoard)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/github/boards/{boardID}/items", anyRole(http.HandlerFunc(s.handleAddBoardItem)))
	s.mux.Handle("PATCH /api/v1/projects/{projectID}/github/boards/{boardID}/items/{itemID}/status", anyRole(http.HandlerFunc(s.handleMoveBoardItem)))
	s.mux.Handle("PATCH /api/v1/projects/{projectID}/github/boards/{boardID}/items/{itemID}", anyRole(http.HandlerFunc(s.handleUpdateBoardItem)))
	s.mux.Handle("DELETE /api/v1/projects/{projectID}/github/boards/{boardID}/items/{itemID}", anyRole(http.HandlerFunc(s.handleDeleteBoardItem)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/github/boards/{boardID}/items/{itemID}/convert", anyRole(http.HandlerFunc(s.handleConvertDraftBoardItem)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/github/boards/{boardID}/items/{itemID}/archive", anyRole(http.HandlerFunc(s.handleArchiveBoardItem)))
	s.mux.Handle("PATCH /api/v1/projects/{projectID}/github/boards/{boardID}", anyRole(http.HandlerFunc(s.handleUpdateBoard)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/github/boards/{boardID}/unlink", anyRole(http.HandlerFunc(s.handleUnlinkBoard)))
	s.mux.Handle("PATCH /api/v1/projects/{projectID}/github/boards/{boardID}/columns", anyRole(http.HandlerFunc(s.handleUpdateBoardColumns)))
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

type projectCreator interface {
	InsertProject(ctx context.Context, p domain.Project) error
}

func isDuplicateKeyErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, storage.ErrConflict) {
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "23505") || strings.Contains(msg, "duplicate key")
}

// requireProjectRole enforces strict project-scoped membership and role (no global fallback, fail-closed).
func (s *Server) requireProjectRole(w http.ResponseWriter, r *http.Request, projectID string, allowed ...auth.Role) (auth.Claims, bool) {
	claims, ok := auth.ClaimsFromContext(r.Context())
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return auth.Claims{}, false
	}
	memberRole, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub)
	if err != nil {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return auth.Claims{}, false
	}
	if len(allowed) > 0 {
		for _, role := range allowed {
			if memberRole == role {
				return claims, true
			}
		}
		writeErr(w, http.StatusForbidden, "insufficient role on this project")
		return auth.Claims{}, false
	}
	return claims, true
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBodyBytes)
	var p domain.Project
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(p.ID) == "" {
		p.ID = newUUIDv4()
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

	// Atomic existence guard in memory (prevents project takeover, GF-01).
	s.store.mu.Lock()
	if _, exists := s.store.projects[p.ID]; exists {
		s.store.mu.Unlock()
		writeErr(w, http.StatusConflict, "project id already exists")
		return
	}
	// Reserve slot only after PG insert succeeds (or immediately when in-memory).
	s.store.mu.Unlock()

	if s.pg != nil {
		pc, ok := s.pg.(projectCreator)
		if !ok {
			writeErr(w, http.StatusInternalServerError, "project store does not support atomic insert")
			return
		}
		if err := pc.InsertProject(r.Context(), p); err != nil {
			if isDuplicateKeyErr(err) {
				writeErr(w, http.StatusConflict, "project id already exists")
				return
			}
			writeErr(w, http.StatusInternalServerError, "failed to persist project")
			return
		}
	}

	s.store.mu.Lock()
	if _, exists := s.store.projects[p.ID]; exists {
		s.store.mu.Unlock()
		writeErr(w, http.StatusConflict, "project id already exists")
		return
	}
	s.store.projects[p.ID] = p
	s.store.mu.Unlock()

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
	if _, ok := s.requireProjectRole(w, r, projectID, auth.RoleManager, auth.RoleDeveloper); !ok {
		return
	}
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
	if _, ok := s.requireProjectRole(w, r, projectID, auth.RoleManager); !ok {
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

	// Fetch PG16 tasks outside s.store.mu so network I/O never holds the global store lock.
	var pgTasks []domain.Task
	if s.pg != nil {
		if rows, err := s.pg.ListTasks(r.Context(), projectID); err == nil {
			pgTasks = rows
		}
	}

	s.store.mu.Lock()
	taskByID := make(map[string]domain.Task, len(s.store.tasks[projectID])+len(pgTasks))
	for _, t := range s.store.tasks[projectID] {
		taskByID[t.ID] = t
	}
	for _, t := range pgTasks {
		taskByID[t.ID] = t
	}
	tasks := make([]domain.Task, 0, len(taskByID))
	for _, t := range taskByID {
		tasks = append(tasks, t)
	}
	pred, hasPred := taskByID[dep.PredID]
	succ, hasSucc := taskByID[dep.SuccID]
	if !hasPred || pred.ProjectID != projectID || !hasSucc || succ.ProjectID != projectID {
		s.store.mu.Unlock()
		writeErr(w, http.StatusNotFound, "predecessor or successor task not found in this project")
		return
	}
	candidate := append(append([]domain.Dependency(nil), s.store.deps[projectID]...), dep)
	if err := domain.ValidateDAG(projectID, tasks, candidate); err != nil {
		s.store.mu.Unlock()
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.store.deps[projectID] = candidate
	s.store.mu.Unlock()

	if s.pg != nil {
		_ = s.pg.AddDependency(r.Context(), dep)
	}
	writeJSON(w, http.StatusCreated, dep)
}

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if _, ok := s.requireProjectRole(w, r, projectID); !ok {
		return
	}
	limit, offset, ok := parsePagination(r)
	if !ok {
		http.Error(w, "invalid pagination parameters", http.StatusBadRequest)
		return
	}
	s.touchProjectSync(r, projectID)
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
	claims, ok := s.requireProjectRole(w, r, projectID, auth.RoleManager, auth.RoleDeveloper)
	if !ok {
		return
	}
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
