package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/githubsync"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

const (
	boardsCacheTTL        = 45 * time.Second
	boardsCacheMaxItems   = 128
	scopesCacheTTL        = 10 * time.Minute
	scopesCacheMaxItems   = 512
	defaultBoardRetryWait = 400 * time.Millisecond
	maxBoardRetryAttempts = 3
)

type boardsCacheEntry struct {
	data      githubsync.RepoProjectsResult
	expiresAt time.Time
}

type scopeCacheEntry struct {
	hasProject bool
	expiresAt  time.Time
}

type boardsCache struct {
	mu         sync.Mutex
	entries    map[string]boardsCacheEntry
	order      []string
	scopes     map[string]scopeCacheEntry
	retryDelay time.Duration
}

func newBoardsCache() *boardsCache {
	return &boardsCache{
		entries:    make(map[string]boardsCacheEntry),
		scopes:     make(map[string]scopeCacheEntry),
		retryDelay: defaultBoardRetryWait,
	}
}

func (c *boardsCache) RetryDelay() time.Duration {
	if c == nil || c.retryDelay < 0 {
		return defaultBoardRetryWait
	}
	return c.retryDelay
}

func scopeCacheKey(userID, token string) string {
	sum := sha256.Sum256([]byte(token))
	return userID + ":" + hex.EncodeToString(sum[:8])
}

func (c *boardsCache) Get(projectID string) (githubsync.RepoProjectsResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ent, ok := c.entries[projectID]
	if !ok || time.Now().After(ent.expiresAt) {
		delete(c.entries, projectID)
		c.removeOrderLocked(projectID)
		return githubsync.RepoProjectsResult{}, false
	}
	c.touchOrderLocked(projectID)
	return ent.data, true
}

func (c *boardsCache) Set(projectID string, data githubsync.RepoProjectsResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[projectID]; !exists && len(c.order) >= boardsCacheMaxItems {
		oldest := c.order[0]
		c.order = c.order[1:]
		delete(c.entries, oldest)
	}
	c.entries[projectID] = boardsCacheEntry{data: data, expiresAt: time.Now().Add(boardsCacheTTL)}
	c.touchOrderLocked(projectID)
}

func (c *boardsCache) Invalidate(projectID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, projectID)
	c.removeOrderLocked(projectID)
}

func (c *boardsCache) touchOrderLocked(key string) {
	c.removeOrderLocked(key)
	c.order = append(c.order, key)
}

func (c *boardsCache) removeOrderLocked(key string) {
	for i, k := range c.order {
		if k == key {
			c.order = append(c.order[:i], c.order[i+1:]...)
			return
		}
	}
}

func (c *boardsCache) GetHasProjectScope(userID, token string) (bool, bool) {
	if token == "" {
		return false, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	k := scopeCacheKey(userID, token)
	ent, ok := c.scopes[k]
	if !ok || time.Now().After(ent.expiresAt) {
		delete(c.scopes, k)
		return false, false
	}
	return ent.hasProject, true
}

func (c *boardsCache) SetScopes(userID, token string, scopes []string) {
	if token == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneScopesLocked()
	c.scopes[scopeCacheKey(userID, token)] = scopeCacheEntry{
		hasProject: githubsync.HasScope(scopes, "project"),
		expiresAt:  time.Now().Add(scopesCacheTTL),
	}
}

func (c *boardsCache) pruneScopesLocked() {
	if len(c.scopes) < scopesCacheMaxItems {
		return
	}
	now := time.Now()
	for k, v := range c.scopes {
		if now.After(v.expiresAt) {
			delete(c.scopes, k)
		}
	}
	if len(c.scopes) >= scopesCacheMaxItems {
		clear(c.scopes)
	}
}

func (c *boardsCache) InvalidateUserScopes(userID string) {
	prefix := userID + ":"
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.scopes {
		if strings.HasPrefix(k, prefix) {
			delete(c.scopes, k)
		}
	}
}

type ownerTokenRefresh struct {
	userID   string
	ghLogin  string
	tokenEnc string
}

func (s *Server) collectOwnerCandidateProjectsPG(ctx context.Context, userID string) map[string]struct{} {
	ids := make(map[string]struct{})
	list, err := s.pg.ListProjectsByUser(ctx, userID)
	if err != nil {
		return ids
	}
	for _, p := range list {
		ids[p.ID] = struct{}{}
	}
	return ids
}

func (s *Server) collectOwnerCandidateProjects(ctx context.Context, userID, ghLogin string) map[string]struct{} {
	if s.pg != nil {
		return s.collectOwnerCandidateProjectsPG(ctx, userID)
	}
	ids := make(map[string]struct{})
	s.store.mu.RLock()
	for pid, cfg := range s.store.github {
		if strings.EqualFold(cfg.RepoOwner, ghLogin) {
			ids[pid] = struct{}{}
		}
	}
	s.store.mu.RUnlock()
	return ids
}

func (s *Server) updateProjectFallbackToken(ctx context.Context, pid string, ref ownerTokenRefresh) {
	role, err := s.users.GetMemberRole(ctx, pid, ref.userID)
	if err != nil || role != auth.RoleManager {
		return
	}
	cfg, ok := s.projectGitHubConfig(ctx, pid)
	if !ok || !strings.EqualFold(cfg.RepoOwner, ref.ghLogin) {
		return
	}
	if s.pg != nil {
		if err := s.pg.UpsertGitHubIntegration(ctx, storage.GitHubIntegrationRecord{
			ProjectID: pid, RepoOwner: cfg.RepoOwner, RepoName: cfg.RepoName,
			AccessTokenEnc: ref.tokenEnc, WebhookSecretEnc: cfg.WebhookSecretEnc, SyncStatus: cfg.SyncStatus,
		}); err != nil {
			return
		}
	} else {
		cfg.AccessTokenEnc = ref.tokenEnc
		s.store.mu.Lock()
		s.store.github[pid] = cfg
		s.store.mu.Unlock()
	}
	if s.boards != nil {
		s.boards.Invalidate(pid)
	}
	if s.autoSync != nil {
		s.autoSync.ResetForConfigChange(pid)
	}
}

// refreshOwnerIntegrationTokens updates fallback tokens on active projects owned by ghLogin where userID is MANAGER.
func (s *Server) refreshOwnerIntegrationTokens(ctx context.Context, ref ownerTokenRefresh) {
	if s.boards != nil {
		s.boards.InvalidateUserScopes(ref.userID)
	}
	if strings.TrimSpace(ref.ghLogin) == "" || ref.tokenEnc == "" {
		return
	}
	for pid := range s.collectOwnerCandidateProjects(ctx, ref.userID, ref.ghLogin) {
		s.updateProjectFallbackToken(ctx, pid, ref)
	}
}
