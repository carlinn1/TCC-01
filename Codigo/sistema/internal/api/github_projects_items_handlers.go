package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/githubsync"
)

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

type createBoardReq struct {
	bctx  boardWriteCtx
	title string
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
	s.createAndRespondBoard(w, r.Context(), createBoardReq{bctx: bctx, title: title})
}

func (s *Server) createAndRespondBoard(w http.ResponseWriter, ctx context.Context, in createBoardReq) {
	repoRes, err := s.loadBoardsSnapshot(ctx, snapshotQuery{projectID: in.bctx.projectID, cfg: in.bctx.cfg, token: in.bctx.token, scopeUserID: in.bctx.claims.Sub})
	if err != nil {
		writeProjectsError(w, err)
		return
	}
	board, err := s.ghProjects.CreateAndLinkProject(ctx, githubsync.CreateProjectParams{OwnerID: repoRes.OwnerID, RepositoryID: repoRes.RepositoryID, Title: in.title, Token: in.bctx.token})
	if err != nil {
		var pe *githubsync.ProjectsError
		if errors.As(err, &pe) && pe.Code == githubsync.ErrCodePartialBoardCreated {
			_ = s.auditBoardAction(boardAuditInput{ctx: ctx, projectID: in.bctx.projectID, actorID: in.bctx.claims.Sub, action: "GITHUB_BOARD_CREATED_UNLINKED", meta: map[string]any{"board_id": pe.BoardID, "board_number": pe.BoardNumber, "kind": "create_unlinked"}})
		}
		writeProjectsError(w, err)
		return
	}
	if s.boards != nil {
		s.boards.Invalidate(in.bctx.projectID)
	}
	if err := s.auditBoardAction(boardAuditInput{ctx: ctx, projectID: in.bctx.projectID, actorID: in.bctx.claims.Sub, action: "GITHUB_BOARD_CREATED", meta: map[string]any{"board_id": board.ID, "board_number": board.Number, "kind": "create"}}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
	writeJSON(w, http.StatusCreated, enrichedBoard{
		BoardSummary: githubsync.BoardSummary{ID: board.ID, Number: board.Number, Title: board.Title, URL: board.URL, Closed: board.Closed, Columns: []githubsync.StatusOption{}, Items: []githubsync.BoardItem{}},
		Items:        []enrichedBoardItem{},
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
	if err := s.auditBoardAction(boardAuditInput{ctx: r.Context(), projectID: bctx.projectID, actorID: bctx.claims.Sub, action: "GITHUB_BOARD_LINKED", meta: map[string]any{"board_id": req.ProjectNodeID, "kind": "link"}}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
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

type insertBoardItemInput struct {
	bctx    boardWriteCtx
	boardID string
	req     addBoardItemReq
}

func (s *Server) insertBoardItem(ctx context.Context, in insertBoardItemInput) (string, string, error, int, string) {
	kind := strings.ToLower(strings.TrimSpace(in.req.Kind))
	repo := githubsync.RepoRef{Owner: in.bctx.cfg.RepoOwner, Name: in.bctx.cfg.RepoName}
	switch kind {
	case "issue", "pr":
		if in.req.Number <= 0 {
			return "", kind, nil, http.StatusBadRequest, "positive issue or pr number is required"
		}
		id, err := s.ghProjects.AddIssueOrPRItem(ctx, githubsync.AddIssueParams{Repo: repo, ProjectID: in.boardID, Number: in.req.Number, Token: in.bctx.token})
		return id, kind, err, 0, ""
	case "draft":
		cleanTitle := githubsync.SanitizeDraftText(in.req.Title, githubsync.MaxBoardTitleRunes)
		if cleanTitle == "" || len([]rune(in.req.Body)) > githubsync.MaxDraftBodyRunes {
			return "", kind, nil, http.StatusBadRequest, "invalid draft title or body length"
		}
		id, err := s.ghProjects.AddDraftItem(ctx, githubsync.AddDraftParams{ProjectID: in.boardID, Title: cleanTitle, Body: in.req.Body, Token: in.bctx.token})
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
	tasksByKey, _ := s.taskIndexByNumber(ctx, in.projectID)
	return enrichBoardItem(base, tasksByKey)
}

type addBoardRespondInput struct {
	bctx  boardWriteCtx
	board githubsync.BoardSummary
	req   addBoardItemReq
}

func (s *Server) handleAddBoardItem(w http.ResponseWriter, r *http.Request) {
	bctx, _, board, ok := s.requireLinkedBoardOnly(w, r, linkedBoardGuard{forceRefresh: false, roles: []auth.Role{auth.RoleManager, auth.RoleDeveloper}})
	if !ok {
		return
	}
	var req addBoardItemReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid item payload")
		return
	}
	s.insertAndRespondBoardItem(w, r.Context(), addBoardRespondInput{bctx: bctx, board: board, req: req})
}

func (s *Server) insertAndRespondBoardItem(w http.ResponseWriter, ctx context.Context, in addBoardRespondInput) {
	itemID, kind, ghErr, errStatus, errMsg := s.insertBoardItem(ctx, insertBoardItemInput{bctx: in.bctx, boardID: in.board.ID, req: in.req})
	if errStatus != 0 {
		writeErr(w, errStatus, errMsg)
		return
	}
	if ghErr != nil {
		writeProjectsError(w, ghErr)
		return
	}
	colApplied := s.applyInitialColumn(ctx, initialColInput{token: in.bctx.token, boardID: in.board.ID, itemID: itemID, req: in.req})
	if s.boards != nil {
		s.boards.Invalidate(in.bctx.projectID)
	}
	if err := s.auditBoardAction(boardAuditInput{ctx: ctx, projectID: in.bctx.projectID, actorID: in.bctx.claims.Sub, action: "GITHUB_BOARD_ITEM_ADDED", meta: map[string]any{"board_id": in.board.ID, "board_number": in.board.Number, "item_id": itemID, "kind": kind}}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
	createdItem := s.buildCreatedItemResponse(ctx, createdItemInput{projectID: in.bctx.projectID, itemID: itemID, kind: kind, req: in.req, board: in.board, colApplied: colApplied})
	writeJSON(w, http.StatusOK, map[string]any{"item_id": itemID, "board_id": in.board.ID, "initial_column_applied": colApplied, "item": createdItem})
}

type initialColInput struct {
	token   string
	boardID string
	itemID  string
	req     addBoardItemReq
}

func (s *Server) applyInitialColumn(ctx context.Context, in initialColInput) bool {
	if !githubsync.ValidateGraphQLID(in.req.StatusFieldID) || !githubsync.ValidateGraphQLID(in.req.StatusOptionID) {
		return false
	}
	return s.ghProjects.UpdateItemStatus(ctx, githubsync.MoveItemParams{ProjectID: in.boardID, ItemID: in.itemID, FieldID: in.req.StatusFieldID, OptionID: in.req.StatusOptionID, Token: in.token}) == nil
}

func (s *Server) handleMoveBoardItem(w http.ResponseWriter, r *http.Request) {
	guard, ok := s.requireLinkedBoardItem(w, r, auth.RoleManager, auth.RoleDeveloper)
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
	if err := s.ghProjects.UpdateItemStatus(r.Context(), githubsync.MoveItemParams{ProjectID: guard.board.ID, ItemID: guard.item.ID, FieldID: req.FieldID, OptionID: req.OptionID, Token: guard.bctx.token}); err != nil {
		writeProjectsError(w, err)
		return
	}
	if s.boards != nil {
		s.boards.Invalidate(guard.bctx.projectID)
	}
	if err := s.auditBoardAction(boardAuditInput{ctx: r.Context(), projectID: guard.bctx.projectID, actorID: guard.bctx.claims.Sub, action: "GITHUB_BOARD_ITEM_MOVED", meta: map[string]any{"board_id": guard.board.ID, "board_number": guard.board.Number, "item_id": guard.item.ID, "kind": "move"}}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"moved": true, "item_id": guard.item.ID, "option_id": req.OptionID})
}
