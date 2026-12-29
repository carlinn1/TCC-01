package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

var reGitHubSegment = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,100}$`)

// GitHubRepoSummary is returned by GET /api/v1/github/repositories.
type GitHubRepoSummary struct {
	ID          int64     `json:"id"`
	Owner       string    `json:"owner"`
	Name        string    `json:"name"`
	FullName    string    `json:"full_name"`
	Description string    `json:"description"`
	Private     bool      `json:"private"`
	DerivedRole auth.Role `json:"derived_role"`
}

// GitHubCollaboratorSummary is returned by GET /api/v1/projects/{projectID}/github/collaborators.
type GitHubCollaboratorSummary struct {
	Login       string    `json:"login"`
	AvatarURL   string    `json:"avatar_url"`
	DerivedRole auth.Role `json:"derived_role"`
}

type githubRepoAPIItem struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	FullName    string `json:"full_name"`
	Description string `json:"description"`
	Private     bool   `json:"private"`
	Owner       struct{ Login string `json:"login"` } `json:"owner"`
	Permissions struct {
		Admin    bool `json:"admin"`
		Maintain bool `json:"maintain"`
		Push     bool `json:"push"`
		Pull     bool `json:"pull"`
	} `json:"permissions"`
}

type githubCollaboratorAPIItem struct {
	Login       string `json:"login"`
	AvatarURL   string `json:"avatar_url"`
	Permissions struct {
		Admin    bool `json:"admin"`
		Maintain bool `json:"maintain"`
		Push     bool `json:"push"`
	} `json:"permissions"`
}

type ghGetReq struct {
	token string
	path  string
	dst   any
}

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

func deriveGitHubRole(admin, maintain, push bool) auth.Role {
	if admin || maintain {
		return auth.RoleManager
	}
	if push {
		return auth.RoleDeveloper
	}
	return auth.RoleAuditor
}

func validGitHubSegment(seg string) bool {
	return seg != "" && seg != "." && seg != ".." && reGitHubSegment.MatchString(seg)
}

func (s *Server) userGitHubToken(ctx context.Context, userID string) (storage.UserRecord, string, error) {
	u, err := s.users.GetUserByID(ctx, userID)
	if err != nil {
		return storage.UserRecord{}, "", err
	}
	if u.GitHubTokenEnc == "" {
		return u, "", fmt.Errorf("github account not connected")
	}
	tok, err := s.sealer.Decrypt(u.GitHubTokenEnc)
	if err != nil || tok == "" {
		return u, "", fmt.Errorf("failed to decrypt github token")
	}
	return u, tok, nil
}

func (s *Server) githubAPIGet(ctx context.Context, r ghGetReq) (int, error) {
	base := strings.TrimRight(s.oauth.GitHubAPIBaseURL, "/")
	if base == "" {
		base = "https://api.github.com"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+r.path, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+r.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "gdg-tcc2-core-pm")
	resp, err := s.oauthHTTPClient().Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, fmt.Errorf("github api status %d", resp.StatusCode)
	}
	return resp.StatusCode, json.NewDecoder(io.LimitReader(resp.Body, maxOAuthRespBytes)).Decode(r.dst)
}

func (s *Server) handleListUserGitHubRepos(w http.ResponseWriter, r *http.Request) {
	claims, _ := auth.ClaimsFromContext(r.Context())
	_, tok, err := s.userGitHubToken(r.Context(), claims.Sub)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "connect your github account in profile first")
		return
	}
	var raw []githubRepoAPIItem
	if _, err := s.githubAPIGet(r.Context(), ghGetReq{token: tok, path: "/user/repos?per_page=100&sort=updated&affiliation=owner,collaborator,organization_member", dst: &raw}); err != nil {
		writeErr(w, http.StatusBadGateway, "failed to list github repositories")
		return
	}
	out := make([]GitHubRepoSummary, 0, len(raw))
	for _, item := range raw {
		out = append(out, GitHubRepoSummary{
			ID: item.ID, Owner: item.Owner.Login, Name: item.Name, FullName: item.FullName,
			Description: item.Description, Private: item.Private,
			DerivedRole: deriveGitHubRole(item.Permissions.Admin, item.Permissions.Maintain, item.Permissions.Push),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

type importGitHubRepoReq struct {
	RepoOwner  string  `json:"repo_owner"`
	RepoName   string  `json:"repo_name"`
	TargetDays float64 `json:"target_days"`
}

func (s *Server) upsertImportedMember(ctx context.Context, projectID string, user storage.UserRecord, role auth.Role) {
	_ = s.users.UpsertProjectMember(ctx, storage.ProjectMember{
		ProjectID: projectID, UserID: user.ID, Name: user.Name, Email: user.Email,
		Role: role, AvatarDataURL: user.AvatarDataURL, GitHubUsername: user.GitHubUsername,
	}, user.ID)
}

func (s *Server) handleImportGitHubRepo(w http.ResponseWriter, r *http.Request) {
	claims, _ := auth.ClaimsFromContext(r.Context())
	user, tok, err := s.userGitHubToken(r.Context(), claims.Sub)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "connect your github account in profile first")
		return
	}
	var req importGitHubRepoReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil || !validGitHubSegment(req.RepoOwner) || !validGitHubSegment(req.RepoName) {
		writeErr(w, http.StatusBadRequest, "invalid import payload")
		return
	}
	var repo githubRepoAPIItem
	if _, err := s.githubAPIGet(r.Context(), ghGetReq{token: tok, path: "/repos/" + req.RepoOwner + "/" + req.RepoName, dst: &repo}); err != nil {
		writeErr(w, http.StatusBadGateway, "failed to verify repository permissions on github")
		return
	}
	derivedRole := deriveGitHubRole(repo.Permissions.Admin, repo.Permissions.Maintain, repo.Permissions.Push)
	if existing, found := s.findActiveProjectByRepo(r.Context(), req.RepoOwner, req.RepoName); found {
		s.upsertImportedMember(r.Context(), existing.ID, user, derivedRole)
		notified := s.notifyMatchingGitHubCollaborators(r.Context(), collabNotifyParams{token: tok, projectID: existing.ID, projectName: existing.Name, owner: req.RepoOwner, repo: req.RepoName, inviter: user})
		writeJSON(w, http.StatusOK, map[string]any{"project": existing, "derived_role": derivedRole, "repository": repo.FullName, "imported_tasks": 0, "already_imported": true, "notified_collaborators": notified})
		return
	}
	s.createAndSyncImportedRepo(r.Context(), w, repo, req, user, tok, derivedRole)
}

func (s *Server) createAndSyncImportedRepo(ctx context.Context, w http.ResponseWriter, repo githubRepoAPIItem, req importGitHubRepoReq, user storage.UserRecord, tok string, derivedRole auth.Role) {
	targetDays := req.TargetDays
	if targetDays <= 0 {
		targetDays = 30
	}
	projectID := newUUIDv4()
	project := domain.Project{ID: projectID, Name: repo.FullName, TargetDays: targetDays, StateVersion: 1, BaselineVersion: 1, CRev: 0.80, Lambda: 4.0}
	ghCfg := storedGitHubIntegration{RepoOwner: req.RepoOwner, RepoName: req.RepoName, AccessTokenEnc: user.GitHubTokenEnc, SyncStatus: "SYNCED"}
	s.store.mu.Lock()
	s.store.projects[projectID], s.store.github[projectID] = project, ghCfg
	s.store.mu.Unlock()
	if s.pg != nil {
		_ = s.pg.UpsertProject(ctx, project)
		_ = s.pg.UpsertGitHubIntegration(ctx, storage.GitHubIntegrationRecord{ProjectID: projectID, RepoOwner: req.RepoOwner, RepoName: req.RepoName, AccessTokenEnc: user.GitHubTokenEnc})
	}
	s.upsertImportedMember(ctx, projectID, user, derivedRole)
	sum, syncErr := s.syncGitHubAll(ctx, syncProjectCtx{projectID: projectID, cfg: ghCfg, actorID: user.ID})
	imported := sum.SyncedTasks
	if syncErr != nil {
		imported = s.importFallbackIssues(ctx, ghGetReq{token: tok, path: "/repos/" + req.RepoOwner + "/" + req.RepoName + "/issues?state=all&per_page=50"}, projectID)
	}
	notified := s.notifyMatchingGitHubCollaborators(ctx, collabNotifyParams{token: tok, projectID: projectID, projectName: project.Name, owner: req.RepoOwner, repo: req.RepoName, inviter: user})
	meta := fmt.Sprintf(`{"repository":"%s","imported_tasks":%d,"notified_collaborators":%d}`, repo.FullName, imported, notified)
	s.appendAuditEvent(projectID, user.ID, "GITHUB_REPO_IMPORTED", meta)
	if s.pg != nil {
		_ = s.pg.InsertProjectEvent(ctx, storage.ProjectEventRecord{ID: newUUIDv4(), ProjectID: projectID, DeliveryID: "import-" + projectID, EventType: "GITHUB_REPO_IMPORTED", PayloadMeta: meta, ObservedAt: time.Now().UTC()})
	}
	writeJSON(w, http.StatusCreated, map[string]any{"project": project, "derived_role": derivedRole, "repository": repo.FullName, "imported_tasks": imported, "notified_collaborators": notified})
}

func (s *Server) importFallbackIssues(ctx context.Context, r ghGetReq, projectID string) int {
	var issues []struct {
		Number      int            `json:"number"`
		Title       string         `json:"title"`
		State       string         `json:"state"`
		PullRequest map[string]any `json:"pull_request"`
	}
	r.dst = &issues
	if _, err := s.githubAPIGet(ctx, r); err != nil {
		return 0
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	count := 0
	for _, iss := range issues {
		if iss.PullRequest != nil {
			continue
		}
		st, prog := domain.StatusTodo, 0.0
		if strings.EqualFold(iss.State, "closed") {
			st, prog = domain.StatusDone, 1.0
		}
		t := domain.Task{ID: newUUIDv4(), ProjectID: projectID, ExternalKey: fmt.Sprintf("#%d", iss.Number), TitleSanitized: domain.TruncateCodepoints(strings.TrimSpace(iss.Title), domain.MaxTitleCodepoints), TO: 1, TM: 2, TP: 4, ProgressC: prog, Status: st, NeedsEstimate: true}
		s.store.tasks[projectID] = append(s.store.tasks[projectID], t)
		if s.pg != nil {
			_ = s.pg.UpsertTask(ctx, t)
		}
		count++
	}
	return count
}

type activeRepoFinder interface {
	FindActiveProjectByRepo(ctx context.Context, owner, name string) (domain.Project, error)
}

func (s *Server) findMemoryProjectByRepo(owner, name string) (domain.Project, bool) {
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	for id, gh := range s.store.github {
		if strings.EqualFold(gh.RepoOwner, owner) && strings.EqualFold(gh.RepoName, name) {
			if p, ok := s.store.projects[id]; ok {
				return p, true
			}
		}
	}
	return domain.Project{}, false
}

func (s *Server) findActiveProjectByRepo(ctx context.Context, owner, name string) (domain.Project, bool) {
	if p, ok := s.findMemoryProjectByRepo(owner, name); ok {
		return p, true
	}
	if f, ok := s.pg.(activeRepoFinder); ok {
		if p, err := f.FindActiveProjectByRepo(ctx, owner, name); err == nil {
			return p, true
		}
	}
	return domain.Project{}, false
}

func (s *Server) projectGitHubConfig(ctx context.Context, projectID string) (storedGitHubIntegration, bool) {
	s.store.mu.RLock()
	cfg, ok := s.store.github[projectID]
	s.store.mu.RUnlock()
	if ok || s.pg == nil {
		return cfg, ok
	}
	pgCfg, err := s.pg.GetGitHubIntegration(ctx, projectID)
	if err != nil || pgCfg.RepoOwner == "" || pgCfg.RepoName == "" {
		return storedGitHubIntegration{}, false
	}
	return storedGitHubIntegration{RepoOwner: pgCfg.RepoOwner, RepoName: pgCfg.RepoName, AccessTokenEnc: pgCfg.AccessTokenEnc, WebhookSecretEnc: pgCfg.WebhookSecretEnc, SyncStatus: pgCfg.SyncStatus}, true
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
		login := strings.ToLower(strings.TrimSpace(m.GitHubUsername))
		if _, ok := active[login]; login == "" || ok || (m.Role == auth.RoleManager && mgrCount <= 1) {
			continue
		}
		if s.removeMemberInternal(ctx, r.projectID, m.UserID) == nil {
			if m.Role == auth.RoleManager {
				mgrCount--
			}
			removed++
			s.appendAuditEvent(r.projectID, r.actorID, "MEMBER_REMOVED_FROM_GITHUB", fmt.Sprintf(`{"github_username":"%s","user_id":"%s"}`, m.GitHubUsername, m.UserID))
		}
	}
	return removed
}

func (s *Server) verifyGitHubCollaboratorForInvite(ctx context.Context, v ghInviteVerify) error {
	cfg, ok := s.projectGitHubConfig(ctx, v.projectID)
	if !ok {
		return nil
	}
	_, tok, err := s.userGitHubToken(ctx, v.inviterID)
	if err != nil && cfg.AccessTokenEnc != "" {
		tok, err = s.sealer.Decrypt(cfg.AccessTokenEnc)
	}
	if err != nil || tok == "" {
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
