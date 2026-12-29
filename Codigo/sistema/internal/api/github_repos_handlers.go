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
	Owner       struct {
		Login string `json:"login"`
	} `json:"owner"`
	Permissions struct {
		Admin    bool `json:"admin"`
		Maintain bool `json:"maintain"`
		Push     bool `json:"push"`
		Pull     bool `json:"pull"`
	} `json:"permissions"`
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

func (s *Server) githubAPIGet(ctx context.Context, token, path string, dst any) (int, error) {
	base := strings.TrimRight(s.oauth.GitHubAPIBaseURL, "/")
	if base == "" {
		base = "https://api.github.com"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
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
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxOAuthRespBytes)).Decode(dst); err != nil {
		return resp.StatusCode, err
	}
	return resp.StatusCode, nil
}

func (s *Server) handleListUserGitHubRepos(w http.ResponseWriter, r *http.Request) {
	claims, _ := auth.ClaimsFromContext(r.Context())
	_, tok, err := s.userGitHubToken(r.Context(), claims.Sub)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "connect your github account in profile first")
		return
	}
	var raw []githubRepoAPIItem
	if _, err := s.githubAPIGet(r.Context(), tok, "/user/repos?per_page=100&sort=updated&affiliation=owner,collaborator,organization_member", &raw); err != nil {
		writeErr(w, http.StatusBadGateway, "failed to list github repositories")
		return
	}
	out := make([]GitHubRepoSummary, 0, len(raw))
	for _, item := range raw {
		out = append(out, GitHubRepoSummary{
			ID:          item.ID,
			Owner:       item.Owner.Login,
			Name:        item.Name,
			FullName:    item.FullName,
			Description: item.Description,
			Private:     item.Private,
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

func (s *Server) handleImportGitHubRepo(w http.ResponseWriter, r *http.Request) {
	claims, _ := auth.ClaimsFromContext(r.Context())
	user, tok, err := s.userGitHubToken(r.Context(), claims.Sub)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "connect your github account in profile first")
		return
	}
	var req importGitHubRepoReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid import payload")
		return
	}
	if !validGitHubSegment(req.RepoOwner) || !validGitHubSegment(req.RepoName) {
		writeErr(w, http.StatusBadRequest, "invalid repository owner or name")
		return
	}
	targetDays := req.TargetDays
	if targetDays <= 0 {
		targetDays = 30
	}

	var repo githubRepoAPIItem
	if _, err := s.githubAPIGet(r.Context(), tok, "/repos/"+req.RepoOwner+"/"+req.RepoName, &repo); err != nil {
		writeErr(w, http.StatusBadGateway, "failed to verify repository permissions on github")
		return
	}
	// GF-01: derive project role strictly from GitHub server-side permissions
	derivedRole := deriveGitHubRole(repo.Permissions.Admin, repo.Permissions.Maintain, repo.Permissions.Push)

	projectID := newUUIDv4()
	project := domain.Project{
		ID:              projectID,
		Name:            repo.FullName,
		TargetDays:      targetDays,
		StateVersion:    1,
		BaselineVersion: 1,
		CRev:            0.80,
		Lambda:          4.0,
	}
	s.store.mu.Lock()
	s.store.projects[projectID] = project
	s.store.github[projectID] = storedGitHubIntegration{
		RepoOwner:      req.RepoOwner,
		RepoName:       req.RepoName,
		AccessTokenEnc: user.GitHubTokenEnc,
		SyncStatus:     "SYNCED",
	}
	s.store.mu.Unlock()
	if s.pg != nil {
		_ = s.pg.UpsertProject(r.Context(), project)
		_ = s.pg.UpsertGitHubIntegration(r.Context(), storage.GitHubIntegrationRecord{
			ProjectID:      projectID,
			RepoOwner:      req.RepoOwner,
			RepoName:       req.RepoName,
			AccessTokenEnc: user.GitHubTokenEnc,
		})
	}

	_ = s.users.UpsertProjectMember(r.Context(), storage.ProjectMember{
		ProjectID:      projectID,
		UserID:         user.ID,
		Name:           user.Name,
		Email:          user.Email,
		Role:           derivedRole,
		AvatarDataURL:  user.AvatarDataURL,
		GitHubUsername: user.GitHubUsername,
	}, user.ID)

	importedTasks := s.importInitialGitHubIssues(r.Context(), tok, projectID, req.RepoOwner, req.RepoName)
	notifiedCount := s.notifyMatchingGitHubCollaborators(r.Context(), tok, projectID, project.Name, req.RepoOwner, req.RepoName, user)
	s.appendAuditEvent(projectID, user.ID, "GITHUB_REPO_IMPORTED", fmt.Sprintf(`{"repository":"%s","imported_tasks":%d,"notified_collaborators":%d}`, repo.FullName, importedTasks, notifiedCount))
	if s.pg != nil {
		_ = s.pg.InsertProjectEvent(r.Context(), storage.ProjectEventRecord{
			ID:          newUUIDv4(),
			ProjectID:   projectID,
			DeliveryID:  "import-" + projectID,
			EventType:   "PR_READY_FOR_REVIEW",
			PayloadMeta: fmt.Sprintf(`{"repository":"%s","imported_tasks":%d}`, repo.FullName, importedTasks),
			ObservedAt:  time.Now().UTC(),
		})
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"project":                project,
		"derived_role":           derivedRole,
		"repository":             repo.FullName,
		"imported_tasks":         importedTasks,
		"notified_collaborators": notifiedCount,
	})
}

func (s *Server) importInitialGitHubIssues(ctx context.Context, tok, projectID, owner, repo string) int {
	var issues []struct {
		Number      int    `json:"number"`
		Title       string `json:"title"`
		State       string `json:"state"`
		PullRequest *struct {
			URL string `json:"url"`
		} `json:"pull_request"`
	}
	if _, err := s.githubAPIGet(ctx, tok, "/repos/"+owner+"/"+repo+"/issues?state=all&per_page=50", &issues); err != nil {
		return 0
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	count := 0
	for _, iss := range issues {
		if iss.PullRequest != nil {
			continue
		}
		status := domain.StatusTodo
		progress := 0.0
		if strings.EqualFold(iss.State, "closed") {
			status = domain.StatusDone
			progress = 1.0
		}
		title := strings.TrimSpace(iss.Title)
		if len([]rune(title)) > 120 {
			title = string([]rune(title)[:120])
		}
		task := domain.Task{
			ID:             newUUIDv4(),
			ProjectID:      projectID,
			ExternalKey:    fmt.Sprintf("#%d", iss.Number),
			TitleSanitized: title,
			TO:             1,
			TM:             2,
			TP:             4,
			ProgressC:      progress,
			Status:         status,
		}
		s.store.tasks[projectID] = append(s.store.tasks[projectID], task)
		if s.pg != nil {
			_ = s.pg.UpsertTask(ctx, task)
		}
		count++
	}
	return count
}

func (s *Server) handleListGitHubCollaborators(w http.ResponseWriter, r *http.Request) {
	claims, _ := auth.ClaimsFromContext(r.Context())
	projectID := r.PathValue("projectID")
	role, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub)
	if err != nil || role != auth.RoleManager {
		writeErr(w, http.StatusForbidden, "manager role on this project is required")
		return
	}
	s.store.mu.RLock()
	cfg, ok := s.store.github[projectID]
	s.store.mu.RUnlock()
	if !ok && s.pg != nil {
		if pgCfg, err := s.pg.GetGitHubIntegration(r.Context(), projectID); err == nil && pgCfg.RepoOwner != "" && pgCfg.RepoName != "" {
			cfg = storedGitHubIntegration{RepoOwner: pgCfg.RepoOwner, RepoName: pgCfg.RepoName, AccessTokenEnc: pgCfg.AccessTokenEnc, SyncStatus: pgCfg.SyncStatus}
			ok = true
		}
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "github integration not configured for this project")
		return
	}
	_, tok, err := s.userGitHubToken(r.Context(), claims.Sub)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "connect your github account in profile first")
		return
	}
	var raw []struct {
		Login       string `json:"login"`
		AvatarURL   string `json:"avatar_url"`
		Permissions struct {
			Admin    bool `json:"admin"`
			Maintain bool `json:"maintain"`
			Push     bool `json:"push"`
		} `json:"permissions"`
	}
	if _, err := s.githubAPIGet(r.Context(), tok, "/repos/"+cfg.RepoOwner+"/"+cfg.RepoName+"/collaborators?per_page=100", &raw); err != nil {
		writeErr(w, http.StatusBadGateway, "failed to list repository collaborators")
		return
	}
	out := make([]GitHubCollaboratorSummary, 0, len(raw))
	for _, c := range raw {
		out = append(out, GitHubCollaboratorSummary{
			Login:       c.Login,
			AvatarURL:   c.AvatarURL,
			DerivedRole: deriveGitHubRole(c.Permissions.Admin, c.Permissions.Maintain, c.Permissions.Push),
		})
	}
	writeJSON(w, http.StatusOK, out)
}
