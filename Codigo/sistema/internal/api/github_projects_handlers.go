package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/domain"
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

func (s *Server) collectOwnerCandidateProjects(ctx context.Context, userID, ghLogin string) map[string]struct{} {
	ids := make(map[string]struct{})
	s.store.mu.RLock()
	for pid, cfg := range s.store.github {
		if strings.EqualFold(cfg.RepoOwner, ghLogin) {
			ids[pid] = struct{}{}
		}
	}
	s.store.mu.RUnlock()
	if s.pg == nil {
		return ids
	}
	if list, err := s.pg.ListProjectsByUser(ctx, userID); err == nil {
		for _, p := range list {
			ids[p.ID] = struct{}{}
		}
	}
	return ids
}

func (s *Server) updateProjectFallbackToken(ctx context.Context, userID, pid, ghLogin, tokenEnc string) {
	role, err := s.users.GetMemberRole(ctx, pid, userID)
	if err != nil || role != auth.RoleManager {
		return
	}
	cfg, ok := s.projectGitHubConfig(ctx, pid)
	if !ok || !strings.EqualFold(cfg.RepoOwner, ghLogin) {
		return
	}
	if s.pg != nil {
		if err := s.pg.UpsertGitHubIntegration(ctx, storage.GitHubIntegrationRecord{
			ProjectID: pid, RepoOwner: cfg.RepoOwner, RepoName: cfg.RepoName,
			AccessTokenEnc: tokenEnc, WebhookSecretEnc: cfg.WebhookSecretEnc, SyncStatus: cfg.SyncStatus,
		}); err != nil {
			return
		}
	}
	cfg.AccessTokenEnc = tokenEnc
	s.store.mu.Lock()
	s.store.github[pid] = cfg
	s.store.mu.Unlock()
	if s.boards != nil {
		s.boards.Invalidate(pid)
	}
}

// refreshOwnerIntegrationTokens updates fallback tokens on active projects owned by ghLogin where userID is MANAGER.
func (s *Server) refreshOwnerIntegrationTokens(ctx context.Context, userID, ghLogin, tokenEnc string) {
	if s.boards != nil {
		s.boards.InvalidateUserScopes(userID)
	}
	if strings.TrimSpace(ghLogin) == "" || tokenEnc == "" {
		return
	}
	for pid := range s.collectOwnerCandidateProjects(ctx, userID, ghLogin) {
		s.updateProjectFallbackToken(ctx, userID, pid, ghLogin, tokenEnc)
	}
}

type enrichedBoardItem struct {
	githubsync.BoardItem
	TaskID        string  `json:"task_id,omitempty"`
	Progress      float64 `json:"progress,omitempty"`
	TO            float64 `json:"t_o,omitempty"`
	TM            float64 `json:"t_m,omitempty"`
	TP            float64 `json:"t_p,omitempty"`
	NeedsEstimate bool    `json:"needs_estimate,omitempty"`
	HasTask       bool    `json:"has_task"`
}

type enrichedBoard struct {
	githubsync.BoardSummary
	Items []enrichedBoardItem `json:"items"`
}

func (s *Server) taskIndexByNumber(ctx context.Context, projectID string) map[string]domain.Task {
	out := make(map[string]domain.Task)
	s.mergePGTasks(ctx, projectID, out)
	s.store.mu.RLock()
	for _, t := range s.store.tasks[projectID] {
		k := strings.TrimSpace(t.ExternalKey)
		if _, exists := out[k]; !exists {
			out[k] = t
		}
	}
	s.store.mu.RUnlock()
	return out
}

func (s *Server) mergePGTasks(ctx context.Context, projectID string, dst map[string]domain.Task) {
	if s.pg == nil {
		return
	}
	rows, err := s.pg.ListTasks(ctx, projectID)
	if err != nil {
		return
	}
	for _, t := range rows {
		dst[strings.TrimSpace(t.ExternalKey)] = t
	}
}

func enrichBoards(boards []githubsync.BoardSummary, tasksByKey map[string]domain.Task) []enrichedBoard {
	out := make([]enrichedBoard, 0, len(boards))
	for _, b := range boards {
		items := make([]enrichedBoardItem, 0, len(b.Items))
		for _, it := range b.Items {
			items = append(items, enrichBoardItem(it, tasksByKey))
		}
		out = append(out, enrichedBoard{BoardSummary: b, Items: items})
	}
	return out
}

func enrichBoardItem(it githubsync.BoardItem, tasksByKey map[string]domain.Task) enrichedBoardItem {
	ei := enrichedBoardItem{BoardItem: it}
	if it.ContentType != "Issue" || it.ContentNumber <= 0 {
		return ei
	}
	t, ok := tasksByKey[fmt.Sprintf("#%d", it.ContentNumber)]
	if !ok {
		return ei
	}
	ei.HasTask, ei.TaskID, ei.Progress = true, t.ID, t.ProgressC
	ei.TO, ei.TM, ei.TP, ei.NeedsEstimate = t.TO, t.TM, t.TP, t.NeedsEstimate
	return ei
}

func writeProjectsError(w http.ResponseWriter, err error) {
	var pe *githubsync.ProjectsError
	if !errors.As(err, &pe) {
		writeErr(w, http.StatusBadGateway, "failed to communicate with github projects")
		return
	}
	status := pe.StatusCode
	if status < 400 || status > 599 {
		status = http.StatusBadGateway
	}
	payload := map[string]any{"code": pe.Code, "error": pe.Message}
	if pe.BoardID != "" {
		payload["board_id"], payload["board_number"], payload["board_url"] = pe.BoardID, pe.BoardNumber, pe.BoardURL
	}
	writeJSON(w, status, payload)
}

type boardWriteCtx struct {
	projectID string
	claims    auth.Claims
	cfg       storedGitHubIntegration
	token     string
}

func (s *Server) requireBoardWriteContext(w http.ResponseWriter, r *http.Request, roles ...auth.Role) (boardWriteCtx, bool) {
	projectID := r.PathValue("projectID")
	claims, ok := s.requireProjectRole(w, r, projectID, roles...)
	if !ok {
		return boardWriteCtx{}, false
	}
	cfg, hasCfg := s.projectGitHubConfig(r.Context(), projectID)
	if !hasCfg {
		writeErr(w, http.StatusNotFound, "github integration not configured for this project")
		return boardWriteCtx{}, false
	}
	_, tok, err := s.userGitHubToken(r.Context(), claims.Sub)
	if err != nil || tok == "" {
		writeJSON(w, http.StatusConflict, map[string]any{"code": githubsync.ErrCodeNotConnected, "error": "conecte sua conta do GitHub com permissão de Projects para realizar esta ação"})
		return boardWriteCtx{}, false
	}
	return boardWriteCtx{projectID: projectID, claims: claims, cfg: cfg, token: tok}, true
}

type snapshotQuery struct {
	projectID, token, scopeUserID string
	cfg                           storedGitHubIntegration
	forceRefresh                  bool
	expectBoardID, expectItemID   string
}

func hasBoardItem(boards []githubsync.BoardSummary, itemID string) bool {
	for _, b := range boards {
		for _, it := range b.Items {
			if it.ID == itemID {
				return true
			}
		}
	}
	return false
}

func snapshotMatchesExpected(res githubsync.RepoProjectsResult, expectBoardID, expectItemID string) bool {
	if expectBoardID != "" {
		if _, found := findLinkedBoard(res.Projects, expectBoardID); !found {
			return false
		}
	}
	if expectItemID != "" {
		return hasBoardItem(res.Projects, expectItemID)
	}
	return true
}

func (s *Server) waitRetryDelay(ctx context.Context) bool {
	wait := s.boards.RetryDelay()
	if wait <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (s *Server) fetchSnapshotOnce(ctx context.Context, q snapshotQuery) (githubsync.RepoProjectsResult, error) {
	res, err := s.ghProjects.ListRepoProjects(ctx, githubsync.RepoRef{Owner: q.cfg.RepoOwner, Name: q.cfg.RepoName}, q.token)
	if res.HasScopesHeader && s.boards != nil && q.scopeUserID != "" {
		s.boards.SetScopes(q.scopeUserID, q.token, res.OAuthScopes)
	}
	return res, err
}

func (s *Server) loadBoardsSnapshot(ctx context.Context, q snapshotQuery) (githubsync.RepoProjectsResult, error) {
	hasExpectation := q.expectBoardID != "" || q.expectItemID != ""
	if !q.forceRefresh && !hasExpectation && s.boards != nil {
		if cached, ok := s.boards.Get(q.projectID); ok {
			return cached, nil
		}
	}
	attempts := 1
	if hasExpectation {
		attempts = maxBoardRetryAttempts
	}
	var res githubsync.RepoProjectsResult
	var err error
	for i := 0; i < attempts; i++ {
		res, err = s.fetchSnapshotOnce(ctx, q)
		if err != nil {
			return res, err
		}
		if snapshotMatchesExpected(res, q.expectBoardID, q.expectItemID) {
			if s.boards != nil {
				s.boards.Set(q.projectID, res)
			}
			return res, nil
		}
		if i+1 < attempts && !s.waitRetryDelay(ctx) {
			return res, ctx.Err()
		}
	}
	return res, nil
}

func shouldFallbackRead(err error) bool {
	var pe *githubsync.ProjectsError
	return errors.As(err, &pe) && (pe.Code == githubsync.ErrCodeInsufficientScopes || pe.Code == githubsync.ErrCodePermissionDenied)
}

func (s *Server) scopeFlags(userID, personalTok, tokenMode, scopeOwner, activeTok string) (bool, bool) {
	if s.boards == nil {
		return false, false
	}
	var needsScope, fallbackNeeds bool
	if personalTok != "" {
		if has, known := s.boards.GetHasProjectScope(userID, personalTok); known {
			needsScope = !has
		}
	}
	if tokenMode == "integration_readonly" {
		if has, known := s.boards.GetHasProjectScope(scopeOwner, activeTok); known {
			fallbackNeeds = !has
		}
	}
	return needsScope, fallbackNeeds
}

func (s *Server) handleListBoards(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	claims, ok := s.requireProjectRole(w, r, projectID, auth.RoleManager, auth.RoleDeveloper, auth.RoleAuditor)
	if !ok {
		return
	}
	cfg, hasCfg := s.projectGitHubConfig(r.Context(), projectID)
	if !hasCfg {
		writeErr(w, http.StatusNotFound, "github integration not configured for this project")
		return
	}
	_, personalTok, _ := s.userGitHubToken(r.Context(), claims.Sub)
	fallbackTok, _ := s.sealer.Decrypt(cfg.AccessTokenEnc)
	tokenMode, activeTok, scopeOwner := "personal", personalTok, claims.Sub
	if activeTok == "" {
		tokenMode, activeTok, scopeOwner = "integration_readonly", fallbackTok, "integration:"+projectID
	}
	if activeTok == "" {
		writeJSON(w, http.StatusConflict, map[string]any{"code": githubsync.ErrCodeNotConnected, "error": "nenhuma credencial GitHub disponível para este projeto"})
		return
	}
	forceRefresh := r.URL.Query().Get("refresh") == "1"
	expectBoardID := validOptionalGraphQLID(r.URL.Query().Get("expect_board_id"))
	expectItemID := validOptionalGraphQLID(r.URL.Query().Get("expect_item_id"))
	// BUG-03: avoid serving another user's cached snapshot when the caller's own token scope is not yet known.
	if !forceRefresh && personalTok != "" && s.boards != nil {
		if _, known := s.boards.GetHasProjectScope(claims.Sub, personalTok); !known {
			forceRefresh = true
		}
	}
	res, err := s.loadBoardsSnapshot(r.Context(), snapshotQuery{
		projectID: projectID, cfg: cfg, token: activeTok, scopeUserID: scopeOwner,
		forceRefresh: forceRefresh, expectBoardID: expectBoardID, expectItemID: expectItemID,
	})
	if err != nil && tokenMode == "personal" && fallbackTok != "" && fallbackTok != personalTok && shouldFallbackRead(err) {
		tokenMode, activeTok, scopeOwner = "integration_readonly", fallbackTok, "integration:"+projectID
		res, err = s.loadBoardsSnapshot(r.Context(), snapshotQuery{
			projectID: projectID, cfg: cfg, token: activeTok, scopeUserID: scopeOwner,
			forceRefresh: forceRefresh, expectBoardID: expectBoardID, expectItemID: expectItemID,
		})
	}
	if err != nil {
		writeProjectsError(w, err)
		return
	}
	needsScope, fallbackNeeds := s.scopeFlags(claims.Sub, personalTok, tokenMode, scopeOwner, activeTok)
	writeJSON(w, http.StatusOK, map[string]any{
		"repository_id": res.RepositoryID, "name_with_owner": res.NameWithOwner, "owner_type": res.OwnerType, "owner_login": res.OwnerLogin,
		"has_next_projects": res.HasNextProjects, "token_mode": tokenMode, "needs_project_scope": needsScope, "fallback_needs_project_scope": fallbackNeeds,
		"boards": enrichBoards(res.Projects, s.taskIndexByNumber(r.Context(), projectID)),
	})
}

func (s *Server) handleListAvailableBoards(w http.ResponseWriter, r *http.Request) {
	bctx, ok := s.requireBoardWriteContext(w, r, auth.RoleManager)
	if !ok {
		return
	}
	repoRes, err := s.loadBoardsSnapshot(r.Context(), snapshotQuery{projectID: bctx.projectID, cfg: bctx.cfg, token: bctx.token, scopeUserID: bctx.claims.Sub})
	if err != nil {
		writeProjectsError(w, err)
		return
	}
	// Never cache available boards per projectID (viewer.projectsV2 is user-scoped, GF-01a).
	availRes, err := s.ghProjects.ListAvailableProjects(r.Context(), githubsync.AvailableQueryParams{OwnerType: repoRes.OwnerType, OwnerLogin: repoRes.OwnerLogin, Token: bctx.token})
	if availRes.HasScopesHeader && s.boards != nil {
		s.boards.SetScopes(bctx.claims.Sub, bctx.token, availRes.OAuthScopes)
	}
	if err != nil {
		writeProjectsError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, filterUnlinkedBoards(availRes.Boards, repoRes.Projects))
}

func filterUnlinkedBoards(all []githubsync.AvailableBoard, linkedBoards []githubsync.BoardSummary) []githubsync.AvailableBoard {
	linked := make(map[string]struct{}, len(linkedBoards))
	for _, b := range linkedBoards {
		linked[b.ID] = struct{}{}
	}
	out := make([]githubsync.AvailableBoard, 0, len(all))
	for _, b := range all {
		if _, exists := linked[b.ID]; !exists && !b.Closed {
			out = append(out, b)
		}
	}
	return out
}

func (s *Server) auditBoardAction(projectID, actorID, action string, meta map[string]any) {
	payload, _ := json.Marshal(meta)
	s.appendAuditEvent(projectID, actorID, action, string(payload))
}

func (s *Server) handleCreateBoard(w http.ResponseWriter, r *http.Request) {
	bctx, ok := s.requireBoardWriteContext(w, r, auth.RoleManager)
	if !ok {
		return
	}
	var req struct{ Title string `json:"title"` }
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid board payload")
		return
	}
	title := githubsync.SanitizeDraftText(req.Title, githubsync.MaxBoardTitleRunes)
	if title == "" {
		writeErr(w, http.StatusBadRequest, "board title is required")
		return
	}
	repoRes, err := s.loadBoardsSnapshot(r.Context(), snapshotQuery{projectID: bctx.projectID, cfg: bctx.cfg, token: bctx.token, scopeUserID: bctx.claims.Sub})
	if err != nil {
		writeProjectsError(w, err)
		return
	}
	board, err := s.ghProjects.CreateAndLinkProject(r.Context(), githubsync.CreateProjectParams{OwnerID: repoRes.OwnerID, RepositoryID: repoRes.RepositoryID, Title: title, Token: bctx.token})
	if err != nil {
		var pe *githubsync.ProjectsError
		if errors.As(err, &pe) && pe.Code == githubsync.ErrCodePartialBoardCreated {
			s.auditBoardAction(bctx.projectID, bctx.claims.Sub, "GITHUB_BOARD_CREATED_UNLINKED", map[string]any{"board_id": pe.BoardID, "board_number": pe.BoardNumber, "kind": "create_unlinked"})
		}
		writeProjectsError(w, err)
		return
	}
	if s.boards != nil {
		s.boards.Invalidate(bctx.projectID)
	}
	s.auditBoardAction(bctx.projectID, bctx.claims.Sub, "GITHUB_BOARD_CREATED", map[string]any{"board_id": board.ID, "board_number": board.Number, "kind": "create"})
	writeJSON(w, http.StatusCreated, enrichedBoard{
		BoardSummary: githubsync.BoardSummary{
			ID: board.ID, Number: board.Number, Title: board.Title, URL: board.URL,
			Closed: board.Closed, Columns: []githubsync.StatusOption{}, Items: []githubsync.BoardItem{},
		},
		Items: []enrichedBoardItem{},
	})
}

func (s *Server) handleLinkBoard(w http.ResponseWriter, r *http.Request) {
	bctx, ok := s.requireBoardWriteContext(w, r, auth.RoleManager)
	if !ok {
		return
	}
	var req struct{ ProjectNodeID string `json:"project_node_id"` }
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil || !githubsync.ValidateGraphQLID(req.ProjectNodeID) {
		writeErr(w, http.StatusBadRequest, "invalid project_node_id")
		return
	}
	repoRes, err := s.loadBoardsSnapshot(r.Context(), snapshotQuery{projectID: bctx.projectID, cfg: bctx.cfg, token: bctx.token, scopeUserID: bctx.claims.Sub})
	if err != nil {
		writeProjectsError(w, err)
		return
	}
	if err := s.ghProjects.LinkProjectToRepo(r.Context(), githubsync.LinkProjectParams{ProjectID: req.ProjectNodeID, RepositoryID: repoRes.RepositoryID, Token: bctx.token}); err != nil {
		writeProjectsError(w, err)
		return
	}
	if s.boards != nil {
		s.boards.Invalidate(bctx.projectID)
	}
	s.auditBoardAction(bctx.projectID, bctx.claims.Sub, "GITHUB_BOARD_LINKED", map[string]any{"board_id": req.ProjectNodeID, "kind": "link"})
	writeJSON(w, http.StatusOK, map[string]any{"linked": true, "board_id": req.ProjectNodeID})
}

func findLinkedBoard(boards []githubsync.BoardSummary, boardID string) (githubsync.BoardSummary, bool) {
	for _, b := range boards {
		if b.ID == boardID {
			return b, true
		}
	}
	return githubsync.BoardSummary{}, false
}

type addBoardItemReq struct {
	Kind           string `json:"kind"`
	Number         int    `json:"number"`
	Title          string `json:"title"`
	Body           string `json:"body"`
	StatusFieldID  string `json:"status_field_id"`
	StatusOptionID string `json:"status_option_id"`
}

func (s *Server) insertBoardItem(ctx context.Context, bctx boardWriteCtx, boardID string, req addBoardItemReq) (string, string, error, int, string) {
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	repo := githubsync.RepoRef{Owner: bctx.cfg.RepoOwner, Name: bctx.cfg.RepoName}
	switch kind {
	case "issue", "pr":
		if req.Number <= 0 {
			return "", kind, nil, http.StatusBadRequest, "positive issue or pr number is required"
		}
		id, err := s.ghProjects.AddIssueOrPRItem(ctx, githubsync.AddIssueParams{Repo: repo, ProjectID: boardID, Number: req.Number, Token: bctx.token})
		return id, kind, err, 0, ""
	case "draft":
		cleanTitle := githubsync.SanitizeDraftText(req.Title, githubsync.MaxBoardTitleRunes)
		if cleanTitle == "" || len([]rune(req.Body)) > githubsync.MaxDraftBodyRunes {
			return "", kind, nil, http.StatusBadRequest, "invalid draft title or body length"
		}
		id, err := s.ghProjects.AddDraftItem(ctx, githubsync.AddDraftParams{ProjectID: boardID, Title: cleanTitle, Body: req.Body, Token: bctx.token})
		return id, kind, err, 0, ""
	default:
		return "", kind, nil, http.StatusBadRequest, "kind must be issue, pr, or draft"
	}
}

func validOptionalGraphQLID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed != "" && githubsync.ValidateGraphQLID(trimmed) {
		return trimmed
	}
	return ""
}

type createdItemInput struct {
	projectID, itemID, kind string
	req                     addBoardItemReq
	board                   githubsync.BoardSummary
	colApplied              bool
}

func resolveContentTypeAndText(kind string, req addBoardItemReq) (string, string, string) {
	title := githubsync.SanitizeDraftText(req.Title, githubsync.MaxBoardTitleRunes)
	if kind == "draft" {
		return "DraftIssue", title, githubsync.SanitizeDraftText(req.Body, githubsync.MaxDraftBodyRunes)
	}
	if kind == "pr" {
		return "PullRequest", title, ""
	}
	return "Issue", title, ""
}

func findColumnName(cols []githubsync.StatusOption, optID string) string {
	for _, c := range cols {
		if c.ID == optID {
			return c.Name
		}
	}
	return ""
}

func (s *Server) buildCreatedItemResponse(ctx context.Context, in createdItemInput) enrichedBoardItem {
	contentType, title, body := resolveContentTypeAndText(in.kind, in.req)
	var optID, optName string
	if in.colApplied {
		optID = in.req.StatusOptionID
		optName = findColumnName(in.board.Columns, optID)
	}
	base := githubsync.BoardItem{
		ID: in.itemID, Type: strings.ToUpper(in.kind), ContentType: contentType,
		ContentNumber: in.req.Number, Title: title, Body: body,
		StatusOptionID: optID, StatusName: optName,
	}
	return enrichBoardItem(base, s.taskIndexByNumber(ctx, in.projectID))
}

func (s *Server) handleAddBoardItem(w http.ResponseWriter, r *http.Request) {
	boardID := r.PathValue("boardID")
	if !githubsync.ValidateGraphQLID(boardID) {
		writeErr(w, http.StatusBadRequest, "invalid boardID")
		return
	}
	bctx, ok := s.requireBoardWriteContext(w, r, auth.RoleManager, auth.RoleDeveloper)
	if !ok {
		return
	}
	var req addBoardItemReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid item payload")
		return
	}
	repoRes, err := s.loadBoardsSnapshot(r.Context(), snapshotQuery{projectID: bctx.projectID, cfg: bctx.cfg, token: bctx.token, scopeUserID: bctx.claims.Sub})
	if err != nil {
		writeProjectsError(w, err)
		return
	}
	board, linked := findLinkedBoard(repoRes.Projects, boardID)
	if !linked {
		writeErr(w, http.StatusForbidden, "board is not linked to this project repository")
		return
	}
	itemID, kind, ghErr, errStatus, errMsg := s.insertBoardItem(r.Context(), bctx, boardID, req)
	if errStatus != 0 {
		writeErr(w, errStatus, errMsg)
		return
	}
	if ghErr != nil {
		writeProjectsError(w, ghErr)
		return
	}
	colApplied := s.applyInitialColumn(r.Context(), bctx.token, boardID, itemID, req)
	if s.boards != nil {
		s.boards.Invalidate(bctx.projectID)
	}
	s.auditBoardAction(bctx.projectID, bctx.claims.Sub, "GITHUB_BOARD_ITEM_ADDED", map[string]any{"board_id": boardID, "board_number": board.Number, "item_id": itemID, "kind": kind})
	createdItem := s.buildCreatedItemResponse(r.Context(), createdItemInput{projectID: bctx.projectID, itemID: itemID, kind: kind, req: req, board: board, colApplied: colApplied})
	writeJSON(w, http.StatusOK, map[string]any{"item_id": itemID, "board_id": boardID, "initial_column_applied": colApplied, "item": createdItem})
}

func (s *Server) applyInitialColumn(ctx context.Context, token, boardID, itemID string, req addBoardItemReq) bool {
	if !githubsync.ValidateGraphQLID(req.StatusFieldID) || !githubsync.ValidateGraphQLID(req.StatusOptionID) {
		return false
	}
	return s.ghProjects.UpdateItemStatus(ctx, githubsync.MoveItemParams{ProjectID: boardID, ItemID: itemID, FieldID: req.StatusFieldID, OptionID: req.StatusOptionID, Token: token}) == nil
}

func (s *Server) handleMoveBoardItem(w http.ResponseWriter, r *http.Request) {
	boardID, itemID := r.PathValue("boardID"), r.PathValue("itemID")
	if !githubsync.ValidateGraphQLID(boardID) || !githubsync.ValidateGraphQLID(itemID) {
		writeErr(w, http.StatusBadRequest, "invalid boardID or itemID")
		return
	}
	bctx, ok := s.requireBoardWriteContext(w, r, auth.RoleManager, auth.RoleDeveloper)
	if !ok {
		return
	}
	var req struct {
		FieldID  string `json:"field_id"`
		OptionID string `json:"option_id"`
	}
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil || !githubsync.ValidateGraphQLID(req.FieldID) || !githubsync.ValidateGraphQLID(req.OptionID) {
		writeErr(w, http.StatusBadRequest, "invalid field_id or option_id")
		return
	}
	repoRes, err := s.loadBoardsSnapshot(r.Context(), snapshotQuery{projectID: bctx.projectID, cfg: bctx.cfg, token: bctx.token, scopeUserID: bctx.claims.Sub})
	if err != nil {
		writeProjectsError(w, err)
		return
	}
	board, linked := findLinkedBoard(repoRes.Projects, boardID)
	if !linked {
		writeErr(w, http.StatusForbidden, "board is not linked to this project repository")
		return
	}
	if err := s.ghProjects.UpdateItemStatus(r.Context(), githubsync.MoveItemParams{ProjectID: boardID, ItemID: itemID, FieldID: req.FieldID, OptionID: req.OptionID, Token: bctx.token}); err != nil {
		writeProjectsError(w, err)
		return
	}
	if s.boards != nil {
		s.boards.Invalidate(bctx.projectID)
	}
	s.auditBoardAction(bctx.projectID, bctx.claims.Sub, "GITHUB_BOARD_ITEM_MOVED", map[string]any{"board_id": boardID, "board_number": board.Number, "item_id": itemID, "kind": "move"})
	writeJSON(w, http.StatusOK, map[string]any{"moved": true, "item_id": itemID, "option_id": req.OptionID})
}
