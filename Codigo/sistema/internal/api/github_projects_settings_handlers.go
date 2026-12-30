package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/githubsync"
)

type updateBoardReq struct {
	Title            *string `json:"title"`
	ShortDescription *string `json:"short_description"`
	Closed           *bool   `json:"closed"`
}

func validateUpdateBoardReq(req updateBoardReq) string {
	if req.Title == nil && req.ShortDescription == nil && req.Closed == nil {
		return "at least one field must be provided"
	}
	if req.Title != nil && githubsync.SanitizeDraftText(*req.Title, githubsync.MaxBoardTitleRunes) == "" {
		return "board title cannot be empty"
	}
	return ""
}

func (s *Server) handleUpdateBoard(w http.ResponseWriter, r *http.Request) {
	bctx, _, board, ok := s.requireLinkedBoardOnly(w, r, linkedBoardGuard{roles: []auth.Role{auth.RoleManager}})
	if !ok {
		return
	}
	var req updateBoardReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid board update payload")
		return
	}
	if msg := validateUpdateBoardReq(req); msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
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
	if err := s.auditBoardAction(boardAuditInput{ctx: r.Context(), projectID: bctx.projectID, actorID: bctx.claims.Sub, action: action, meta: map[string]any{"board_id": board.ID, "board_number": board.Number}}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
	writeJSON(w, http.StatusOK, upd)
}

func (s *Server) handleUnlinkBoard(w http.ResponseWriter, r *http.Request) {
	bctx, repoRes, board, ok := s.requireLinkedBoardOnly(w, r, linkedBoardGuard{roles: []auth.Role{auth.RoleManager}})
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
	if err := s.auditBoardAction(boardAuditInput{ctx: r.Context(), projectID: bctx.projectID, actorID: bctx.claims.Sub, action: "GITHUB_BOARD_UNLINKED", meta: map[string]any{"board_id": board.ID, "board_number": board.Number}}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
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
	mapExplicitColumns(inputs, oldByLowerName, targetByOldID)
	mapSameNameColumns(inputs, oldByLowerName, targetByOldID)
	return targetByOldID
}

func mapExplicitColumns(inputs []columnUpdateInput, oldByLowerName, targetByOldID map[string]string) {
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
}

func mapSameNameColumns(inputs []columnUpdateInput, oldByLowerName, targetByOldID map[string]string) {
	for _, in := range inputs {
		cleanName := githubsync.SanitizeDraftText(in.Name, 50)
		if cleanName == "" || in.PreviousID != "" || strings.TrimSpace(in.PreviousName) != "" {
			continue
		}
		same, ok := oldByLowerName[strings.ToLower(cleanName)]
		if _, alreadyMapped := targetByOldID[same]; ok && !alreadyMapped {
			targetByOldID[same] = cleanName
		}
	}
}

type reapplyColumnsInput struct {
	token         string
	board         githubsync.BoardSummary
	targetByOldID map[string]string
	newCols       []githubsync.StatusOption
}

func (s *Server) reapplyColumnAssignments(ctx context.Context, in reapplyColumnsInput) (int, int) {
	newIDByLowerName := make(map[string]string, len(in.newCols))
	for _, c := range in.newCols {
		newIDByLowerName[strings.ToLower(strings.TrimSpace(c.Name))] = c.ID
	}
	restored, failed := 0, 0
	for _, it := range in.board.Items {
		targetName, mapped := in.targetByOldID[it.StatusOptionID]
		if !mapped {
			continue
		}
		newOptID, exists := newIDByLowerName[strings.ToLower(targetName)]
		if !exists || newOptID == it.StatusOptionID {
			continue
		}
		if err := s.ghProjects.UpdateItemStatus(ctx, githubsync.MoveItemParams{
			ProjectID: in.board.ID, ItemID: it.ID, FieldID: in.board.StatusFieldID, OptionID: newOptID, Token: in.token,
		}); err != nil {
			failed++
		} else {
			restored++
		}
	}
	return restored, failed
}

func validateColumnInputs(cols []columnUpdateInput) ([]githubsync.StatusOptionInput, string) {
	opts := make([]githubsync.StatusOptionInput, 0, len(cols))
	seen := make(map[string]struct{}, len(cols))
	for _, col := range cols {
		cleanName := githubsync.SanitizeDraftText(col.Name, 50)
		if cleanName == "" {
			return nil, "column name cannot be empty"
		}
		lower := strings.ToLower(cleanName)
		if _, dup := seen[lower]; dup {
			return nil, "duplicate column names are not allowed"
		}
		seen[lower] = struct{}{}
		opts = append(opts, githubsync.StatusOptionInput{Name: cleanName, Color: col.Color, Description: col.Description})
	}
	return opts, ""
}

type boardColumnsApplyInput struct {
	bctx  boardWriteCtx
	board githubsync.BoardSummary
	cols  []columnUpdateInput
	opts  []githubsync.StatusOptionInput
}

func (s *Server) handleUpdateBoardColumns(w http.ResponseWriter, r *http.Request) {
	// Always force a fresh snapshot before updateProjectV2Field regenerates optionIds.
	bctx, _, board, ok := s.requireLinkedBoardOnly(w, r, linkedBoardGuard{forceRefresh: true, roles: []auth.Role{auth.RoleManager}})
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
	opts, errMsg := validateColumnInputs(req.Columns)
	if errMsg != "" {
		writeErr(w, http.StatusBadRequest, errMsg)
		return
	}
	s.applyAndRespondBoardColumns(w, r.Context(), boardColumnsApplyInput{bctx: bctx, board: board, cols: req.Columns, opts: opts})
}

func (s *Server) applyAndRespondBoardColumns(w http.ResponseWriter, ctx context.Context, in boardColumnsApplyInput) {
	targetByOldID := buildColumnMigrationMap(in.cols, in.board.Columns)
	newCols, err := s.ghProjects.UpdateStatusColumns(ctx, githubsync.UpdateColumnsParams{
		FieldID: in.board.StatusFieldID, FieldName: in.board.StatusFieldName, Token: in.bctx.token, Options: in.opts,
	})
	if err != nil {
		writeProjectsError(w, err)
		return
	}
	restored, restoreErrs := s.reapplyColumnAssignments(ctx, reapplyColumnsInput{token: in.bctx.token, board: in.board, targetByOldID: targetByOldID, newCols: newCols})
	if s.boards != nil {
		s.boards.Invalidate(in.bctx.projectID)
	}
	if err := s.auditBoardAction(boardAuditInput{ctx: ctx, projectID: in.bctx.projectID, actorID: in.bctx.claims.Sub, action: "GITHUB_BOARD_COLUMNS_UPDATED", meta: map[string]any{"board_id": in.board.ID, "board_number": in.board.Number, "columns_count": len(newCols), "restored_items": restored}}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"field_id": in.board.StatusFieldID, "columns": newCols, "restored_items": restored, "restore_errors": restoreErrs})
}
