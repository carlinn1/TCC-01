package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

type ghInviteVerify struct {
	projectID   string
	inviterID   string
	targetLogin string
}

type ghReconcileReq struct {
	projectID string
	actorID   string
	raw       []githubCollaboratorAPIItem
}

type activeRepoFinder interface {
	FindActiveProjectByRepo(ctx context.Context, owner, name string) (domain.Project, error)
}

func (s *Server) findMemoryProjectByRepo(owner, name string) (domain.Project, bool) {
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	for id, gh := range s.store.github {
		if !strings.EqualFold(gh.RepoOwner, owner) || !strings.EqualFold(gh.RepoName, name) {
			continue
		}
		if p, ok := s.store.projects[id]; ok {
			return p, true
		}
	}
	return domain.Project{}, false
}

func (s *Server) findActiveProjectByRepo(ctx context.Context, owner, name string) (domain.Project, bool) {
	if s.pg == nil {
		return s.findMemoryProjectByRepo(owner, name)
	}
	f, ok := s.pg.(activeRepoFinder)
	if !ok {
		return domain.Project{}, false
	}
	p, err := f.FindActiveProjectByRepo(ctx, owner, name)
	return p, err == nil
}

func (s *Server) projectGitHubConfig(ctx context.Context, projectID string) (storedGitHubIntegration, bool) {
	if s.pg != nil {
		pgCfg, err := s.pg.GetGitHubIntegration(ctx, projectID)
		if err != nil || pgCfg.RepoOwner == "" || pgCfg.RepoName == "" {
			return storedGitHubIntegration{}, false
		}
		return storedGitHubIntegration{RepoOwner: pgCfg.RepoOwner, RepoName: pgCfg.RepoName, AccessTokenEnc: pgCfg.AccessTokenEnc, WebhookSecretEnc: pgCfg.WebhookSecretEnc, SyncStatus: pgCfg.SyncStatus}, true
	}
	s.store.mu.RLock()
	cfg, ok := s.store.github[projectID]
	s.store.mu.RUnlock()
	return cfg, ok
}

func (s *Server) removeMemberInternal(ctx context.Context, projectID, userID string) error {
	if rem, ok := s.users.(memberRemover); ok {
		return rem.RemoveProjectMember(ctx, projectID, userID)
	}
	if mem, ok := s.users.(*MemoryUserStore); ok {
		mem.mu.Lock()
		if projMembers, exists := mem.members[projectID]; exists {
			delete(projMembers, userID)
		}
		mem.mu.Unlock()
		return nil
	}
	return fmt.Errorf("member removal not supported")
}

func buildActiveLoginSet(raw []githubCollaboratorAPIItem) map[string]struct{} {
	set := make(map[string]struct{}, len(raw))
	for _, c := range raw {
		if login := strings.ToLower(strings.TrimSpace(c.Login)); login != "" {
			set[login] = struct{}{}
		}
	}
	return set
}

func shouldSkipReconcileMember(m storage.ProjectMember, active map[string]struct{}, mgrCount int) bool {
	login := strings.ToLower(strings.TrimSpace(m.GitHubUsername))
	if login == "" {
		return true
	}
	if _, ok := active[login]; ok {
		return true
	}
	return m.Role == auth.RoleManager && mgrCount <= 1
}

func (s *Server) reconcileGitHubCollaborators(ctx context.Context, r ghReconcileReq) int {
	active := buildActiveLoginSet(r.raw)
	if len(active) == 0 {
		return 0
	}
	members, err := s.users.ListProjectMembers(ctx, r.projectID)
	if err != nil {
		return 0
	}
	mgrCount, _ := s.countProjectManagers(ctx, r.projectID)
	removed := 0
	for _, m := range members {
		if shouldSkipReconcileMember(m, active, mgrCount) {
			continue
		}
		if s.removeMemberInternal(ctx, r.projectID, m.UserID) != nil {
			continue
		}
		if m.Role == auth.RoleManager {
			mgrCount--
		}
		removed++
		if _, err := s.appendAuditEvent(ctx, auditEventInput{projectID: r.projectID, actorID: r.actorID, actionType: "MEMBER_REMOVED_FROM_GITHUB", payloadCanonical: marshalCanonicalMeta(map[string]string{"github_username": m.GitHubUsername, "user_id": m.UserID})}); err != nil {
			break
		}
	}
	return removed
}

func (s *Server) resolveVerifyToken(ctx context.Context, inviterID string, cfg storedGitHubIntegration) string {
	_, tok, err := s.userGitHubToken(ctx, inviterID)
	if err == nil && tok != "" {
		return tok
	}
	if cfg.AccessTokenEnc == "" {
		return ""
	}
	dec, decErr := s.sealer.Decrypt(cfg.AccessTokenEnc)
	if decErr != nil {
		return ""
	}
	return dec
}

func (s *Server) verifyGitHubCollaboratorForInvite(ctx context.Context, v ghInviteVerify) error {
	cfg, ok := s.projectGitHubConfig(ctx, v.projectID)
	if !ok {
		return nil
	}
	tok := s.resolveVerifyToken(ctx, v.inviterID, cfg)
	if tok == "" {
		return nil
	}
	var raw []githubCollaboratorAPIItem
	path := "/repos/" + cfg.RepoOwner + "/" + cfg.RepoName + "/collaborators?per_page=100"
	if status, apiErr := s.githubAPIGet(ctx, ghGetReq{token: tok, path: path, dst: &raw}); apiErr != nil || status != http.StatusOK || len(raw) == 0 {
		return nil
	}
	if _, found := buildActiveLoginSet(raw)[strings.ToLower(strings.TrimSpace(v.targetLogin))]; found {
		return nil
	}
	return fmt.Errorf("Convide este usuário primeiro no repositório do GitHub para poder adicioná-lo ao Tática.")
}

func (s *Server) handleListGitHubCollaborators(w http.ResponseWriter, r *http.Request) {
	claims, _ := auth.ClaimsFromContext(r.Context())
	projectID := r.PathValue("projectID")
	if role, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub); err != nil || role != auth.RoleManager {
		writeErr(w, http.StatusForbidden, "manager role on this project is required")
		return
	}
	cfg, ok := s.projectGitHubConfig(r.Context(), projectID)
	if !ok {
		writeErr(w, http.StatusNotFound, "github integration not configured for this project")
		return
	}
	_, tok, err := s.userGitHubToken(r.Context(), claims.Sub)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "connect your github account in profile first")
		return
	}
	var raw []githubCollaboratorAPIItem
	if _, err := s.githubAPIGet(r.Context(), ghGetReq{token: tok, path: "/repos/" + cfg.RepoOwner + "/" + cfg.RepoName + "/collaborators?per_page=100", dst: &raw}); err != nil {
		writeErr(w, http.StatusBadGateway, "failed to list repository collaborators")
		return
	}
	s.reconcileGitHubCollaborators(r.Context(), ghReconcileReq{projectID: projectID, actorID: claims.Sub, raw: raw})
	out := make([]GitHubCollaboratorSummary, 0, len(raw))
	for _, c := range raw {
		out = append(out, GitHubCollaboratorSummary{Login: c.Login, AvatarURL: c.AvatarURL, DerivedRole: deriveGitHubRole(c.Permissions.Admin, c.Permissions.Maintain, c.Permissions.Push)})
	}
	writeJSON(w, http.StatusOK, out)
}

type fallbackIssueItem struct {
	Number      int            `json:"number"`
	Title       string         `json:"title"`
	State       string         `json:"state"`
	PullRequest map[string]any `json:"pull_request"`
}

func (s *Server) importFallbackIssues(ctx context.Context, r ghGetReq, projectID string) (int, error) {
	var issues []fallbackIssueItem
	r.dst = &issues
	if _, err := s.githubAPIGet(ctx, r); err != nil {
		return 0, nil
	}
	return s.persistFallbackTasks(ctx, projectID, buildTasksFromFallbackIssues(projectID, issues))
}

func buildTasksFromFallbackIssues(projectID string, issues []fallbackIssueItem) []domain.Task {
	tasks := make([]domain.Task, 0, len(issues))
	for _, iss := range issues {
		if iss.PullRequest != nil {
			continue
		}
		st, prog := domain.StatusTodo, 0.0
		if strings.EqualFold(iss.State, "closed") {
			st, prog = domain.StatusDone, 1.0
		}
		tasks = append(tasks, domain.Task{
			ID: newUUIDv4(), ProjectID: projectID, ExternalKey: fmt.Sprintf("#%d", iss.Number),
			TitleSanitized: domain.TruncateCodepoints(strings.TrimSpace(iss.Title), domain.MaxTitleCodepoints),
			TO: 1, TM: 2, TP: 4, ProgressC: prog, Status: st, NeedsEstimate: true,
		})
	}
	return tasks
}

func (s *Server) persistFallbackTasks(ctx context.Context, projectID string, tasks []domain.Task) (int, error) {
	if s.pg == nil {
		s.store.mu.Lock()
		s.store.tasks[projectID] = append(s.store.tasks[projectID], tasks...)
		s.store.mu.Unlock()
		return len(tasks), nil
	}
	saved := 0
	for _, t := range tasks {
		if err := s.pg.UpsertTask(ctx, t); err != nil {
			return saved, err
		}
		saved++
	}
	return saved, nil
}
