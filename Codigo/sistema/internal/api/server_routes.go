package api

import "net/http"

type roleMiddleware func(http.Handler) http.Handler

func (s *Server) registerAuthRoutes(anyRole roleMiddleware) {
	s.mux.HandleFunc("POST /api/v1/auth/register", s.handleRegister)
	s.mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	s.mux.HandleFunc("GET /api/v1/auth/oauth/github/start", s.handleOAuthGitHubStart)
	s.mux.HandleFunc("POST /api/v1/auth/oauth/github/exchange", s.handleOAuthGitHubExchange)
	s.mux.HandleFunc("GET /api/v1/auth/oauth/google/start", s.handleOAuthGoogleStart)
	s.mux.HandleFunc("POST /api/v1/auth/oauth/google/exchange", s.handleOAuthGoogleExchange)
	s.mux.Handle("GET /api/v1/auth/me", anyRole(http.HandlerFunc(s.handleGetMe)))
	s.mux.Handle("PATCH /api/v1/users/me", anyRole(http.HandlerFunc(s.handleUpdateMe)))
	s.mux.Handle("POST /api/v1/users/me/sync-github-name", anyRole(http.HandlerFunc(s.handleSyncGitHubName)))
}

func (s *Server) registerWorkspaceRoutes(anyRole roleMiddleware) {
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
}

func (s *Server) registerGitHubRoutes(anyRole roleMiddleware) {
	s.mux.HandleFunc("POST /api/v1/webhooks/github/{projectID}", s.handleGitHubWebhook)
	s.mux.Handle("GET /api/v1/github/repositories", anyRole(http.HandlerFunc(s.handleListUserGitHubRepos)))
	s.mux.Handle("POST /api/v1/github/repositories/import", anyRole(http.HandlerFunc(s.handleImportGitHubRepo)))
	s.mux.Handle("PUT /api/v1/projects/{projectID}/github", anyRole(http.HandlerFunc(s.handleConfigureGitHub)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/github/sync", anyRole(http.HandlerFunc(s.handleSyncGitHub)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/github/sync-status", anyRole(http.HandlerFunc(s.handleGetSyncStatus)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/github/collaborators", anyRole(http.HandlerFunc(s.handleListGitHubCollaborators)))
}

func (s *Server) registerBoardRoutes(anyRole roleMiddleware) {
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
}

func (s *Server) registerAIGovernanceRoutes(anyRole roleMiddleware) {
	s.mux.Handle("GET /api/v1/projects/{projectID}/ai/models", anyRole(http.HandlerFunc(s.handleAIModels)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/ai/analyze", anyRole(http.HandlerFunc(s.handleAIAnalyze)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/proposals", anyRole(http.HandlerFunc(s.handleListProposals)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/proposals/{proposalID}/decide", anyRole(http.HandlerFunc(s.handleDecideProposal)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/draft-risks", anyRole(http.HandlerFunc(s.handleListDraftRisks)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/draft-risks/{draftID}/decide", anyRole(http.HandlerFunc(s.handleDecideDraftRisk)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/audit-logs", anyRole(http.HandlerFunc(s.handleListAuditLogs)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/audit-anchors", anyRole(http.HandlerFunc(s.handleListAuditAnchors)))
}

func (s *Server) registerEntityRoutes(anyRole roleMiddleware) {
	s.mux.Handle("GET /api/v1/projects/{projectID}/tasks", anyRole(http.HandlerFunc(s.handleListTasks)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/tasks", anyRole(http.HandlerFunc(s.handleCreateTask)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/dependencies", anyRole(http.HandlerFunc(s.handleListDependencies)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/dependencies", anyRole(http.HandlerFunc(s.handleAddDependency)))
	s.mux.Handle("POST /api/v1/projects/{projectID}/simulations", anyRole(http.HandlerFunc(s.handleRunSimulation)))
	s.mux.Handle("GET /api/v1/projects/{projectID}/simulations/jobs/{jobID}", anyRole(http.HandlerFunc(s.handleGetSimulationJob)))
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
}
