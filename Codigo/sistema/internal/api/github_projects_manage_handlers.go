package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/githubsync"
)

type boardItemGuard struct {
	bctx    boardWriteCtx
	repoRes githubsync.RepoProjectsResult
	board   githubsync.BoardSummary
	item    githubsync.BoardItem
}

type linkedBoardGuard struct {
	forceRefresh bool
	roles        []auth.Role
}

func findBoardItemByID(items []githubsync.BoardItem, itemID string) (githubsync.BoardItem, bool) {
	for _, it := range items {
		if it.ID == itemID {
			return it, true
		}
	}
	return githubsync.BoardItem{}, false
}

func (s *Server) requireLinkedBoardOnly(w http.ResponseWriter, r *http.Request, spec linkedBoardGuard) (boardWriteCtx, githubsync.RepoProjectsResult, githubsync.BoardSummary, bool) {
	boardID := r.PathValue("boardID")
	if !githubsync.ValidateGraphQLID(boardID) {
		writeErr(w, http.StatusBadRequest, "invalid boardID")
		return boardWriteCtx{}, githubsync.RepoProjectsResult{}, githubsync.BoardSummary{}, false
	}
	bctx, ok := s.requireBoardWriteContext(w, r, spec.roles...)
	if !ok {
		return boardWriteCtx{}, githubsync.RepoProjectsResult{}, githubsync.BoardSummary{}, false
	}
	repoRes, err := s.loadBoardsSnapshot(r.Context(), snapshotQuery{projectID: bctx.projectID, cfg: bctx.cfg, token: bctx.token, forceRefresh: spec.forceRefresh, scopeUserID: bctx.claims.Sub})
	if err != nil {
		writeProjectsError(w, err)
		return boardWriteCtx{}, githubsync.RepoProjectsResult{}, githubsync.BoardSummary{}, false
	}
	board, linked := findLinkedBoard(repoRes.Projects, boardID)
	if !linked {
		writeErr(w, http.StatusForbidden, "board is not linked to this project repository")
		return boardWriteCtx{}, githubsync.RepoProjectsResult{}, githubsync.BoardSummary{}, false
	}
	return bctx, repoRes, board, true
}

func (s *Server) requireLinkedBoardItem(w http.ResponseWriter, r *http.Request, roles ...auth.Role) (boardItemGuard, bool) {
	itemID := r.PathValue("itemID")
	if !githubsync.ValidateGraphQLID(itemID) {
		writeErr(w, http.StatusBadRequest, "invalid itemID")
		return boardItemGuard{}, false
	}
	bctx, repoRes, board, ok := s.requireLinkedBoardOnly(w, r, linkedBoardGuard{roles: roles})
	if !ok {
		return boardItemGuard{}, false
	}
	item, found := findBoardItemByID(board.Items, itemID)
	if !found {
		writeErr(w, http.StatusNotFound, "item not found on this board")
		return boardItemGuard{}, false
	}
	return boardItemGuard{bctx: bctx, repoRes: repoRes, board: board, item: item}, true
}

type cardTextUpdateInput struct {
	guard      boardItemGuard
	cleanTitle string
	body       *string
}

func parseCardUpdateReq(w http.ResponseWriter, r *http.Request) (string, *string, bool) {
	var req struct {
		Title string  `json:"title"`
		Body  *string `json:"body"`
	}
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid item update payload")
		return "", nil, false
	}
	cleanTitle := githubsync.SanitizeDraftText(req.Title, githubsync.MaxBoardTitleRunes)
	if cleanTitle == "" || (req.Body != nil && len([]rune(*req.Body)) > githubsync.MaxDraftBodyRunes) {
		writeErr(w, http.StatusBadRequest, "invalid title or body length")
		return "", nil, false
	}
	return cleanTitle, req.Body, true
}

func (s *Server) handleUpdateBoardItem(w http.ResponseWriter, r *http.Request) {
	guard, ok := s.requireLinkedBoardItem(w, r, auth.RoleManager, auth.RoleDeveloper)
	if !ok {
		return
	}
	cleanTitle, body, ok := parseCardUpdateReq(w, r)
	if !ok {
		return
	}
	updatedTitle, updatedBody, err := s.applyCardTextUpdate(r.Context(), cardTextUpdateInput{guard: guard, cleanTitle: cleanTitle, body: body})
	if err != nil {
		writeProjectsError(w, err)
		return
	}
	if s.boards != nil {
		s.boards.Invalidate(guard.bctx.projectID)
	}
	if err := s.auditBoardAction(boardAuditInput{ctx: r.Context(), projectID: guard.bctx.projectID, actorID: guard.bctx.claims.Sub, action: "GITHUB_BOARD_ITEM_UPDATED", meta: map[string]any{"board_id": guard.board.ID, "board_number": guard.board.Number, "item_id": guard.item.ID, "kind": strings.ToLower(guard.item.ContentType)}}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
	resp := map[string]any{"item_id": guard.item.ID, "title": updatedTitle}
	if updatedBody != nil {
		resp["body"] = *updatedBody
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) applyCardTextUpdate(ctx context.Context, in cardTextUpdateInput) (string, *string, error) {
	if in.guard.item.ContentType == "DraftIssue" && in.guard.item.ContentID != "" {
		return s.ghProjects.UpdateDraftIssue(ctx, githubsync.UpdateDraftParams{DraftIssueID: in.guard.item.ContentID, Title: in.cleanTitle, Body: in.body, Token: in.guard.bctx.token})
	}
	if in.guard.item.ContentType == "Issue" && in.guard.item.ContentID != "" {
		return s.ghProjects.UpdateIssue(ctx, githubsync.UpdateIssueParams{IssueNodeID: in.guard.item.ContentID, Title: in.cleanTitle, Body: in.body, Token: in.guard.bctx.token})
	}
	return "", nil, &githubsync.ProjectsError{Code: "UNSUPPORTED_ITEM_TYPE", Message: "only DraftIssue and Issue items can be edited", StatusCode: http.StatusBadRequest}
}

func (s *Server) handleDeleteBoardItem(w http.ResponseWriter, r *http.Request) {
	guard, ok := s.requireLinkedBoardItem(w, r, auth.RoleManager, auth.RoleDeveloper)
	if !ok {
		return
	}
	if err := s.ghProjects.DeleteItem(r.Context(), githubsync.ItemMutationParams{ProjectID: guard.board.ID, ItemID: guard.item.ID, Token: guard.bctx.token}); err != nil {
		writeProjectsError(w, err)
		return
	}
	if s.boards != nil {
		s.boards.Invalidate(guard.bctx.projectID)
	}
	if err := s.auditBoardAction(boardAuditInput{ctx: r.Context(), projectID: guard.bctx.projectID, actorID: guard.bctx.claims.Sub, action: "GITHUB_BOARD_ITEM_REMOVED", meta: map[string]any{"board_id": guard.board.ID, "board_number": guard.board.Number, "item_id": guard.item.ID, "kind": strings.ToLower(guard.item.ContentType)}}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "item_id": guard.item.ID})
}

func (s *Server) handleArchiveBoardItem(w http.ResponseWriter, r *http.Request) {
	guard, ok := s.requireLinkedBoardItem(w, r, auth.RoleManager, auth.RoleDeveloper)
	if !ok {
		return
	}
	if err := s.ghProjects.ArchiveItem(r.Context(), githubsync.ItemMutationParams{ProjectID: guard.board.ID, ItemID: guard.item.ID, Token: guard.bctx.token}); err != nil {
		writeProjectsError(w, err)
		return
	}
	if s.boards != nil {
		s.boards.Invalidate(guard.bctx.projectID)
	}
	if err := s.auditBoardAction(boardAuditInput{ctx: r.Context(), projectID: guard.bctx.projectID, actorID: guard.bctx.claims.Sub, action: "GITHUB_BOARD_ITEM_ARCHIVED", meta: map[string]any{"board_id": guard.board.ID, "board_number": guard.board.Number, "item_id": guard.item.ID, "kind": strings.ToLower(guard.item.ContentType)}}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"archived": true, "item_id": guard.item.ID})
}

func findExistingTask(rows []domain.Task, taskID, extKey string) (domain.Task, bool) {
	for _, t := range rows {
		if t.ID == taskID || strings.TrimSpace(t.ExternalKey) == extKey {
			return t, true
		}
	}
	return domain.Task{}, false
}

func (s *Server) ensureConvertedTask(ctx context.Context, projectID string, conv githubsync.ConvertedIssue) (domain.Task, error) {
	taskID := githubsync.TaskUUIDForIssue(projectID, conv.Number)
	task := domain.Task{
		ID: taskID, ProjectID: projectID, ExternalKey: fmt.Sprintf("#%d", conv.Number),
		TitleSanitized: domain.TruncateCodepoints(githubsync.SanitizeDraftText(conv.Title, 120), domain.MaxTitleCodepoints),
		TO: 1, TM: 2, TP: 4, ProgressC: 0, Status: domain.StatusTodo, NeedsEstimate: true, GitHubURL: conv.URL,
	}
	if s.pg != nil {
		rows, err := s.pg.ListTasks(ctx, projectID)
		if err != nil {
			return domain.Task{}, err
		}
		if prev, found := findExistingTask(rows, taskID, task.ExternalKey); found {
			return prev, nil
		}
		return task, s.pg.UpsertTask(ctx, task)
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	if prev, found := findExistingTask(s.store.tasks[projectID], taskID, task.ExternalKey); found {
		return prev, nil
	}
	s.store.tasks[projectID] = append(s.store.tasks[projectID], task)
	return task, nil
}

func buildConvertedBoardItem(prev githubsync.BoardItem, conv githubsync.ConvertedIssue, task domain.Task) enrichedBoardItem {
	return enrichBoardItem(githubsync.BoardItem{
		ID: prev.ID, Type: "ISSUE", ContentType: "Issue", ContentID: conv.IssueNodeID,
		ContentNumber: conv.Number, Title: githubsync.SanitizeDraftText(conv.Title, githubsync.MaxBoardTitleRunes),
		Body: githubsync.SanitizeDraftText(conv.Body, githubsync.MaxDraftBodyRunes), State: conv.State,
		HTMLURL: conv.URL, StatusOptionID: prev.StatusOptionID, StatusName: prev.StatusName,
	}, map[string]domain.Task{task.ExternalKey: task})
}

func (s *Server) handleConvertDraftBoardItem(w http.ResponseWriter, r *http.Request) {
	guard, ok := s.requireLinkedBoardItem(w, r, auth.RoleManager, auth.RoleDeveloper)
	if !ok {
		return
	}
	if guard.item.ContentType != "DraftIssue" {
		writeErr(w, http.StatusBadRequest, "only DraftIssue items can be converted to repository issues")
		return
	}
	conv, err := s.ghProjects.ConvertDraftToIssue(r.Context(), githubsync.ConvertDraftParams{ItemID: guard.item.ID, RepositoryID: guard.repoRes.RepositoryID, Token: guard.bctx.token})
	if err != nil {
		writeProjectsError(w, err)
		return
	}
	task, err := s.ensureConvertedTask(r.Context(), guard.bctx.projectID, conv)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to persist converted task")
		return
	}
	if s.boards != nil {
		s.boards.Invalidate(guard.bctx.projectID)
	}
	if err := s.auditBoardAction(boardAuditInput{ctx: r.Context(), projectID: guard.bctx.projectID, actorID: guard.bctx.claims.Sub, action: "GITHUB_BOARD_DRAFT_CONVERTED", meta: map[string]any{"board_id": guard.board.ID, "board_number": guard.board.Number, "item_id": guard.item.ID, "issue_number": conv.Number}}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"converted": true, "issue_number": conv.Number, "issue_url": conv.URL, "task_id": task.ID, "item": buildConvertedBoardItem(guard.item, conv, task)})
}
