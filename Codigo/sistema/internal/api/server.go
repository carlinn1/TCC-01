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
	"github.com/carlinn1/tcc-sistema/internal/storage"
	"github.com/carlinn1/tcc-sistema/internal/webhook"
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
	risks         map[string][]domain.Risk
	github        map[string]storedGitHubIntegration
	proposals     map[string][]AIProposalRecord
	draftRisks    map[string][]DraftRiskRecord
	auditLogs     map[string][]audit.LogEntry
	projectEvents map[string][]storage.ProjectEventRecord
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
		risks:        make(map[string][]domain.Risk),
		github:       make(map[string]storedGitHubIntegration),
		proposals:    make(map[string][]AIProposalRecord),
		draftRisks:   make(map[string][]DraftRiskRecord),
		auditLogs:     make(map[string][]audit.LogEntry),
		projectEvents: make(map[string][]storage.ProjectEventRecord),
		pullRequests:  make(map[string][]StoredPullRequest),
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
	aiClient          AIAgentClient
	aiLimiter         *aiRateLimiter
	oauth             OAuthConfig
	oauthNonces       *oauthNonceTracker
	syncNameMu        sync.Mutex
	syncNameLast      map[string]time.Time
	webhookDeliveries *webhookDeliveryTracker
	webhookDebouncer  *webhook.Debouncer
	ciAITrigger       *ciAITrigger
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
	s := &Server{
		store: store, users: users, verifier: verifier, sealer: resolveSealer(),
		ghSyncer: ghCli, ghProjects: ghProjCli, boards: newBoardsCache(),
		autoSync:  newAutoSyncScheduler(defaultAutoSyncConfig()),
		aiClient:  resolveAIAgentClient(),
		aiLimiter: newAIRateLimiter(aiMaxCallsPerMinute),
		oauth:     OAuthConfigFromEnv(), oauthNonces: newOAuthNonceTracker(),
		syncNameLast: make(map[string]time.Time), webhookDeliveries: newWebhookDeliveryTracker(),
		ciAITrigger: newCIAITrigger(os.Getenv("AI_AGENT_URL") != ""),
		mux: http.NewServeMux(),
	}
	s.initWebhookDebouncer(context.Background(), webhook.DefaultDebounceWindow)
	if wp, ok := users.(WorkspacePersister); ok {
		s.pg = wp
	}
	anyRole := verifier.RequireRoles(auth.RoleManager, auth.RoleDeveloper, auth.RoleAuditor)
	s.registerAuthRoutes(anyRole)
	s.registerWorkspaceRoutes(anyRole)
	s.registerGitHubRoutes(anyRole)
	s.registerBoardRoutes(anyRole)
	s.registerAIGovernanceRoutes(anyRole)
	s.registerEntityRoutes(anyRole)
	return s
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

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
