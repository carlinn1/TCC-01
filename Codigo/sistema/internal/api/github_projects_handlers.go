package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/githubsync"
)

type boardWriteCtx struct {
	projectID string
	claims    auth.Claims
	cfg       storedGitHubIntegration
	token     string
}

func (s *Server) requireBoardWriteContext(w http.ResponseWriter, r *http.Request, roles ...auth.Role) (boardWriteCtx, bool) {
	projectID := r.PathValue("projectID")
	claims, ok := s.requireProjectRole(w, r, projectRoleCheck{projectID: projectID, allowed: roles})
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

func boardSliceHasItem(items []githubsync.BoardItem, itemID string) bool {
	for _, it := range items {
		if it.ID == itemID {
			return true
		}
	}
	return false
}

func hasBoardItem(boards []githubsync.BoardSummary, itemID string) bool {
	for _, b := range boards {
		if boardSliceHasItem(b.Items, itemID) {
			return true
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

func (s *Server) tryCachedSnapshot(q snapshotQuery) (githubsync.RepoProjectsResult, bool) {
	hasExpectation := q.expectBoardID != "" || q.expectItemID != ""
	if q.forceRefresh || hasExpectation || s.boards == nil {
		return githubsync.RepoProjectsResult{}, false
	}
	return s.boards.Get(q.projectID)
}

func (s *Server) loadBoardsSnapshot(ctx context.Context, q snapshotQuery) (githubsync.RepoProjectsResult, error) {
	if cached, ok := s.tryCachedSnapshot(q); ok {
		return cached, nil
	}
	attempts := 1
	if q.expectBoardID != "" || q.expectItemID != "" {
		attempts = maxBoardRetryAttempts
	}
	return s.fetchSnapshotWithRetry(ctx, q, attempts)
}

func (s *Server) storeSnapshotIfMatch(q snapshotQuery, res githubsync.RepoProjectsResult) bool {
	if !snapshotMatchesExpected(res, q.expectBoardID, q.expectItemID) {
		return false
	}
	if s.boards != nil {
		s.boards.Set(q.projectID, res)
	}
	return true
}

func (s *Server) fetchSnapshotWithRetry(ctx context.Context, q snapshotQuery, attempts int) (githubsync.RepoProjectsResult, error) {
	var res githubsync.RepoProjectsResult
	var err error
	for i := 0; i < attempts; i++ {
		res, err = s.fetchSnapshotOnce(ctx, q)
		if err != nil {
			return res, err
		}
		if s.storeSnapshotIfMatch(q, res) {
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

type scopeFlagQuery struct {
	userID, personalTok, tokenMode, scopeOwner, activeTok string
}

func (s *Server) scopeFlags(q scopeFlagQuery) (bool, bool) {
	if s.boards == nil {
		return false, false
	}
	var needsScope, fallbackNeeds bool
	if q.personalTok != "" {
		if has, known := s.boards.GetHasProjectScope(q.userID, q.personalTok); known {
			needsScope = !has
		}
	}
	if q.tokenMode == "integration_readonly" {
		if has, known := s.boards.GetHasProjectScope(q.scopeOwner, q.activeTok); known {
			fallbackNeeds = !has
		}
	}
	return needsScope, fallbackNeeds
}

type boardListCreds struct {
	projectID   string
	userID      string
	cfg         storedGitHubIntegration
	personalTok string
	fallbackTok string
	tokenMode   string
	activeTok   string
	scopeOwner  string
}

type resolveCredsInput struct {
	projectID string
	userID    string
	cfg       storedGitHubIntegration
}

func (s *Server) resolveBoardListCreds(ctx context.Context, in resolveCredsInput) (boardListCreds, bool) {
	_, personalTok, _ := s.userGitHubToken(ctx, in.userID)
	fallbackTok := ""
	if strings.TrimSpace(in.cfg.AccessTokenEnc) != "" {
		if dec, decErr := s.sealer.Decrypt(in.cfg.AccessTokenEnc); decErr == nil {
			fallbackTok = dec
		}
	}
	c := boardListCreds{
		projectID: in.projectID, userID: in.userID, cfg: in.cfg,
		personalTok: personalTok, fallbackTok: fallbackTok,
		tokenMode: "personal", activeTok: personalTok, scopeOwner: in.userID,
	}
	if c.activeTok == "" {
		c.tokenMode, c.activeTok, c.scopeOwner = "integration_readonly", fallbackTok, "integration:"+in.projectID
	}
	return c, c.activeTok != ""
}

func (s *Server) shouldForceScopeRefresh(userID, personalTok string, force bool) bool {
	if force || personalTok == "" || s.boards == nil {
		return force
	}
	_, known := s.boards.GetHasProjectScope(userID, personalTok)
	return !known
}

func (s *Server) fetchBoardsWithFallback(r *http.Request, c *boardListCreds) (githubsync.RepoProjectsResult, error) {
	force := s.shouldForceScopeRefresh(c.userID, c.personalTok, r.URL.Query().Get("refresh") == "1")
	q := snapshotQuery{
		projectID: c.projectID, cfg: c.cfg, token: c.activeTok, scopeUserID: c.scopeOwner,
		forceRefresh:  force,
		expectBoardID: validOptionalGraphQLID(r.URL.Query().Get("expect_board_id")),
		expectItemID:  validOptionalGraphQLID(r.URL.Query().Get("expect_item_id")),
	}
	res, err := s.loadBoardsSnapshot(r.Context(), q)
	if err == nil || c.tokenMode != "personal" || c.fallbackTok == "" || c.fallbackTok == c.personalTok || !shouldFallbackRead(err) {
		return res, err
	}
	c.tokenMode, c.activeTok, c.scopeOwner = "integration_readonly", c.fallbackTok, "integration:"+c.projectID
	q.token, q.scopeUserID = c.activeTok, c.scopeOwner
	return s.loadBoardsSnapshot(r.Context(), q)
}

func (s *Server) handleListBoards(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	claims, ok := s.requireProjectRole(w, r, projectRoleCheck{projectID: projectID, allowed: []auth.Role{auth.RoleManager, auth.RoleDeveloper, auth.RoleAuditor}})
	if !ok {
		return
	}
	cfg, hasCfg := s.projectGitHubConfig(r.Context(), projectID)
	if !hasCfg {
		writeErr(w, http.StatusNotFound, "github integration not configured for this project")
		return
	}
	creds, hasTok := s.resolveBoardListCreds(r.Context(), resolveCredsInput{projectID: projectID, userID: claims.Sub, cfg: cfg})
	if !hasTok {
		writeJSON(w, http.StatusConflict, map[string]any{"code": githubsync.ErrCodeNotConnected, "error": "nenhuma credencial GitHub disponível para este projeto"})
		return
	}
	res, err := s.fetchBoardsWithFallback(r, &creds)
	if err != nil {
		writeProjectsError(w, err)
		return
	}
	tasksByKey, err := s.taskIndexByNumber(r.Context(), projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load project tasks")
		return
	}
	needsScope, fallbackNeeds := s.scopeFlags(scopeFlagQuery{userID: claims.Sub, personalTok: creds.personalTok, tokenMode: creds.tokenMode, scopeOwner: creds.scopeOwner, activeTok: creds.activeTok})
	writeJSON(w, http.StatusOK, map[string]any{
		"repository_id": res.RepositoryID, "name_with_owner": res.NameWithOwner, "owner_type": res.OwnerType, "owner_login": res.OwnerLogin,
		"has_next_projects": res.HasNextProjects, "token_mode": creds.tokenMode, "needs_project_scope": needsScope, "fallback_needs_project_scope": fallbackNeeds,
		"boards": enrichBoards(res.Projects, tasksByKey),
	})
}

type boardAuditInput struct {
	ctx       context.Context
	projectID string
	actorID   string
	action    string
	meta      map[string]any
}

func (s *Server) auditBoardAction(in boardAuditInput) error {
	payload, _ := json.Marshal(in.meta)
	_, err := s.appendAuditEvent(in.ctx, auditEventInput{projectID: in.projectID, actorID: in.actorID, actionType: in.action, payloadCanonical: string(payload)})
	return err
}
