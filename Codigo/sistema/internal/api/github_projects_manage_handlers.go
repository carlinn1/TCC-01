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

func findBoardItemByID(items []githubsync.BoardItem, itemID string) (githubsync.BoardItem, bool) {
	for _, it := range items {
		if it.ID == itemID {
			return it, true
		}
	}
	return githubsync.BoardItem{}, false
}

func (s *Server) requireLinkedBoardOnly(w http.ResponseWriter, r *http.Request, forceRefresh bool, roles ...auth.Role) (boardWriteCtx, githubsync.RepoProjectsResult, githubsync.BoardSummary, bool) {
	boardID := r.PathValue("boardID")
	if !githubsync.ValidateGraphQLID(boardID) {
		writeErr(w, http.StatusBadRequest, "invalid boardID")
		return boardWriteCtx{}, githubsync.RepoProjectsResult{}, githubsync.BoardSummary{}, false
	}
	bctx, ok := s.requireBoardWriteContext(w, r, roles...)
	if !ok {
		return boardWriteCtx{}, githubsync.RepoProjectsResult{}, githubsync.BoardSummary{}, false
	}
	repoRes, err := s.loadBoardsSnapshot(r.Context(), snapshotQuery{projectID: bctx.projectID, cfg: bctx.cfg, token: bctx.token, forceRefresh: forceRefresh, scopeUserID: bctx.claims.Sub})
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
	bctx, repoRes, board, ok := s.requireLinkedBoardOnly(w, r, false, roles...)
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

func (s *Server) handleUpdateBoardItem(w http.ResponseWriter, r *http.Request) {
	guard, ok := s.requireLinkedBoardItem(w, r, auth.RoleManager, auth.RoleDeveloper)
	if !ok {
		return
	}
	var req struct {
		Title string  `json:"title"`
		Body  *string `json:"body"`
	}
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid item update payload")
		return
	}
	cleanTitle := githubsync.SanitizeDraftText(req.Title, githubsync.MaxBoardTitleRunes)
	if cleanTitle == "" || (req.Body != nil && len([]rune(*req.Body)) > githubsync.MaxDraftBodyRunes) {
		writeErr(w, http.StatusBadRequest, "invalid title or body length")
		return
	}
	updatedTitle, updatedBody, err := s.applyCardTextUpdate(r.Context(), guard, cleanTitle, req.Body)
	if err != nil {
		writeProjectsError(w, err)
		return
	}
	if s.boards != nil {
		s.boards.Invalidate(guard.bctx.projectID)
	}
	s.auditBoardAction(guard.bctx.projectID, guard.bctx.claims.Sub, "GITHUB_BOARD_ITEM_UPDATED", map[string]any{"board_id": guard.board.ID, "board_number": guard.board.Number, "item_id": guard.item.ID, "kind": strings.ToLower(guard.item.ContentType)})
	resp := map[string]any{"item_id": guard.item.ID, "title": updatedTitle}
	if updatedBody != nil {
		resp["body"] = *updatedBody
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) applyCardTextUpdate(ctx context.Context, guard boardItemGuard, cleanTitle string, body *string) (string, *string, error) {
	if guard.item.ContentType == "DraftIssue" && guard.item.ContentID != "" {
		return s.ghProjects.UpdateDraftIssue(ctx, githubsync.UpdateDraftParams{DraftIssueID: guard.item.ContentID, Title: cleanTitle, Body: body, Token: guard.bctx.token})
	}
	if guard.item.ContentType == "Issue" && guard.item.ContentID != "" {
		return s.ghProjects.UpdateIssue(ctx, githubsync.UpdateIssueParams{IssueNodeID: guard.item.ContentID, Title: cleanTitle, Body: body, Token: guard.bctx.token})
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
	s.auditBoardAction(guard.bctx.projectID, guard.bctx.claims.Sub, "GITHUB_BOARD_ITEM_REMOVED", map[string]any{"board_id": guard.board.ID, "board_number": guard.board.Number, "item_id": guard.item.ID, "kind": strings.ToLower(guard.item.ContentType)})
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
	s.auditBoardAction(guard.bctx.projectID, guard.bctx.claims.Sub, "GITHUB_BOARD_ITEM_ARCHIVED", map[string]any{"board_id": guard.board.ID, "board_number": guard.board.Number, "item_id": guard.item.ID, "kind": strings.ToLower(guard.item.ContentType)})
	writeJSON(w, http.StatusOK, map[string]any{"archived": true, "item_id": guard.item.ID})
}

func (s *Server) ensureConvertedTask(ctx context.Context, projectID string, conv githubsync.ConvertedIssue) domain.Task {
	taskID := githubsync.TaskUUIDForIssue(projectID, conv.Number)
	task := domain.Task{
		ID: taskID, ProjectID: projectID, ExternalKey: fmt.Sprintf("#%d", conv.Number),
		TitleSanitized: domain.TruncateCodepoints(githubsync.SanitizeDraftText(conv.Title, 120), domain.MaxTitleCodepoints),
		TO: 1, TM: 2, TP: 4, ProgressC: 0, Status: domain.StatusTodo, NeedsEstimate: true, GitHubURL: conv.URL,
	}
	s.store.mu.Lock()
	existing := s.store.tasks[projectID]
	found := false
	for _, t := range existing {
		if t.ID == taskID || strings.TrimSpace(t.ExternalKey) == task.ExternalKey {
			task = t
			found = true
			break
		}
	}
	if !found {
		s.store.tasks[projectID] = append(existing, task)
	}
	s.store.mu.Unlock()
	if !found && s.pg != nil {
		_ = s.pg.UpsertTask(ctx, task)
	}
	return task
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
	task := s.ensureConvertedTask(r.Context(), guard.bctx.projectID, conv)
	if s.boards != nil {
		s.boards.Invalidate(guard.bctx.projectID)
	}
	s.auditBoardAction(guard.bctx.projectID, guard.bctx.claims.Sub, "GITHUB_BOARD_DRAFT_CONVERTED", map[string]any{"board_id": guard.board.ID, "board_number": guard.board.Number, "item_id": guard.item.ID, "issue_number": conv.Number})
	cleanTitle := githubsync.SanitizeDraftText(conv.Title, githubsync.MaxBoardTitleRunes)
	cleanBody := githubsync.SanitizeDraftText(conv.Body, githubsync.MaxDraftBodyRunes)
	item := enrichBoardItem(githubsync.BoardItem{
		ID: guard.item.ID, Type: "ISSUE", ContentType: "Issue", ContentID: conv.IssueNodeID,
		ContentNumber: conv.Number, Title: cleanTitle, Body: cleanBody, State: conv.State,
		HTMLURL: conv.URL, StatusOptionID: guard.item.StatusOptionID, StatusName: guard.item.StatusName,
	}, map[string]domain.Task{task.ExternalKey: task})
	writeJSON(w, http.StatusOK, map[string]any{"converted": true, "issue_number": conv.Number, "issue_url": conv.URL, "task_id": task.ID, "item": item})
}

func (s *Server) handleUpdateBoard(w http.ResponseWriter, r *http.Request) {
	bctx, _, board, ok := s.requireLinkedBoardOnly(w, r, false, auth.RoleManager)
	if !ok {
		return
	}
	var req struct {
		Title            *string `json:"title"`
		ShortDescription *string `json:"short_description"`
		Closed           *bool   `json:"closed"`
	}
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid board update payload")
		return
	}
	if req.Title == nil && req.ShortDescription == nil && req.Closed == nil {
		writeErr(w, http.StatusBadRequest, "at least one field must be provided")
		return
	}
	if req.Title != nil && githubsync.SanitizeDraftText(*req.Title, githubsync.MaxBoardTitleRunes) == "" {
		writeErr(w, http.StatusBadRequest, "board title cannot be empty")
		return
	}
	upd, err := s.ghProjects.UpdateBoard(r.Context(), githubsync.UpdateBoardParams{
		ProjectID: board.ID, Token: bctx.token, Title: req.Title, ShortDescription: req.ShortDescription, Closed: req.Closed,
	})
	if err != nil {
		writeProjectsError(w, err)
		return
	}
	if s.boards != nil {
		s.boards.Invalidate(bctx.projectID)
	}
	action := "GITHUB_BOARD_UPDATED"
	if req.Closed != nil && *req.Closed {
		action = "GITHUB_BOARD_CLOSED"
	}
	s.auditBoardAction(bctx.projectID, bctx.claims.Sub, action, map[string]any{"board_id": board.ID, "board_number": board.Number})
	writeJSON(w, http.StatusOK, upd)
}

func (s *Server) handleUnlinkBoard(w http.ResponseWriter, r *http.Request) {
	bctx, repoRes, board, ok := s.requireLinkedBoardOnly(w, r, false, auth.RoleManager)
	if !ok {
		return
	}
	if err := s.ghProjects.UnlinkBoard(r.Context(), githubsync.LinkProjectParams{ProjectID: board.ID, RepositoryID: repoRes.RepositoryID, Token: bctx.token}); err != nil {
		writeProjectsError(w, err)
		return
	}
	if s.boards != nil {
		s.boards.Invalidate(bctx.projectID)
	}
	s.auditBoardAction(bctx.projectID, bctx.claims.Sub, "GITHUB_BOARD_UNLINKED", map[string]any{"board_id": board.ID, "board_number": board.Number})
	writeJSON(w, http.StatusOK, map[string]any{"unlinked": true, "board_id": board.ID})
}

type columnUpdateInput struct {
	PreviousID   string `json:"previous_id"`
	PreviousName string `json:"previous_name"`
	Name         string `json:"name"`
	Color        string `json:"color"`
	Description  string `json:"description"`
}

func buildColumnMigrationMap(inputs []columnUpdateInput, oldCols []githubsync.StatusOption) map[string]string {
	targetByOldID := make(map[string]string)
	oldByLowerName := make(map[string]string, len(oldCols))
	for _, c := range oldCols {
		oldByLowerName[strings.ToLower(strings.TrimSpace(c.Name))] = c.ID
	}
	// Pass 1: explicit previous_id / previous_name mappings always take precedence.
	for _, in := range inputs {
		cleanName := githubsync.SanitizeDraftText(in.Name, 50)
		if cleanName == "" {
			continue
		}
		if in.PreviousID != "" {
			targetByOldID[in.PreviousID] = cleanName
		} else if prev, ok := oldByLowerName[strings.ToLower(strings.TrimSpace(in.PreviousName))]; ok {
			targetByOldID[prev] = cleanName
		}
	}
	// Pass 2: match by identical name only for old columns not already explicitly remapped.
	for _, in := range inputs {
		cleanName := githubsync.SanitizeDraftText(in.Name, 50)
		if cleanName == "" || in.PreviousID != "" || strings.TrimSpace(in.PreviousName) != "" {
			continue
		}
		if same, ok := oldByLowerName[strings.ToLower(cleanName)]; ok {
			if _, alreadyMapped := targetByOldID[same]; !alreadyMapped {
				targetByOldID[same] = cleanName
			}
		}
	}
	return targetByOldID
}

func (s *Server) reapplyColumnAssignments(ctx context.Context, token string, board githubsync.BoardSummary, targetByOldID map[string]string, newCols []githubsync.StatusOption) (int, int) {
	newIDByLowerName := make(map[string]string, len(newCols))
	for _, c := range newCols {
		newIDByLowerName[strings.ToLower(strings.TrimSpace(c.Name))] = c.ID
	}
	restored, failed := 0, 0
	for _, it := range board.Items {
		targetName, mapped := targetByOldID[it.StatusOptionID]
		if !mapped {
			continue
		}
		newOptID, exists := newIDByLowerName[strings.ToLower(targetName)]
		if !exists || newOptID == it.StatusOptionID {
			continue
		}
		if err := s.ghProjects.UpdateItemStatus(ctx, githubsync.MoveItemParams{
			ProjectID: board.ID, ItemID: it.ID, FieldID: board.StatusFieldID, OptionID: newOptID, Token: token,
		}); err != nil {
			failed++
		} else {
			restored++
		}
	}
	return restored, failed
}

func (s *Server) handleUpdateBoardColumns(w http.ResponseWriter, r *http.Request) {
	// Always force a fresh snapshot before updateProjectV2Field regenerates optionIds,
	// avoiding stale HasNextItems checks or dropped/reverted card assignments.
	bctx, _, board, ok := s.requireLinkedBoardOnly(w, r, true, auth.RoleManager)
	if !ok {
		return
	}
	if board.StatusFieldID == "" {
		writeErr(w, http.StatusConflict, "board has no Status single-select field to update")
		return
	}
	if board.HasNextItems {
		writeErr(w, http.StatusConflict, "quadro possui mais de 100 itens; edite as colunas diretamente no GitHub para preservar todos os cartões")
		return
	}
	var req struct {
		Columns []columnUpdateInput `json:"columns"`
	}
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil || len(req.Columns) == 0 {
		writeErr(w, http.StatusBadRequest, "at least one status column is required")
		return
	}
	opts := make([]githubsync.StatusOptionInput, 0, len(req.Columns))
	seenNames := make(map[string]struct{}, len(req.Columns))
	for _, col := range req.Columns {
		cleanName := githubsync.SanitizeDraftText(col.Name, 50)
		if cleanName == "" {
			writeErr(w, http.StatusBadRequest, "column name cannot be empty")
			return
		}
		lower := strings.ToLower(cleanName)
		if _, dup := seenNames[lower]; dup {
			writeErr(w, http.StatusBadRequest, "duplicate column names are not allowed")
			return
		}
		seenNames[lower] = struct{}{}
		opts = append(opts, githubsync.StatusOptionInput{Name: cleanName, Color: col.Color, Description: col.Description})
	}
	targetByOldID := buildColumnMigrationMap(req.Columns, board.Columns)
	newCols, err := s.ghProjects.UpdateStatusColumns(r.Context(), githubsync.UpdateColumnsParams{
		FieldID: board.StatusFieldID, FieldName: board.StatusFieldName, Token: bctx.token, Options: opts,
	})
	if err != nil {
		writeProjectsError(w, err)
		return
	}
	restored, restoreErrs := s.reapplyColumnAssignments(r.Context(), bctx.token, board, targetByOldID, newCols)
	if s.boards != nil {
		s.boards.Invalidate(bctx.projectID)
	}
	s.auditBoardAction(bctx.projectID, bctx.claims.Sub, "GITHUB_BOARD_COLUMNS_UPDATED", map[string]any{"board_id": board.ID, "board_number": board.Number, "columns_count": len(newCols), "restored_items": restored})
	writeJSON(w, http.StatusOK, map[string]any{"field_id": board.StatusFieldID, "columns": newCols, "restored_items": restored, "restore_errors": restoreErrs})
}
