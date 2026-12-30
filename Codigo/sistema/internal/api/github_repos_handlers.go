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

type importGitHubRepoReq struct {
	RepoOwner  string  `json:"repo_owner"`
	RepoName   string  `json:"repo_name"`
	TargetDays float64 `json:"target_days"`
}

type importedRepoInput struct {
	repo        githubRepoAPIItem
	req         importGitHubRepoReq
	user        storage.UserRecord
	tok         string
	derivedRole auth.Role
}

type importedMemberInput struct {
	projectID string
	user      storage.UserRecord
	role      auth.Role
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

func (s *Server) upsertImportedMember(ctx context.Context, in importedMemberInput) error {
	return s.users.UpsertProjectMember(ctx, storage.ProjectMember{
		ProjectID: in.projectID, UserID: in.user.ID, Name: in.user.Name, Email: in.user.Email,
		Role: in.role, AvatarDataURL: in.user.AvatarDataURL, GitHubUsername: in.user.GitHubUsername,
	}, in.user.ID)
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
		if err := s.upsertImportedMember(r.Context(), importedMemberInput{projectID: existing.ID, user: user, role: derivedRole}); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to register repository member")
			return
		}
		notified := s.notifyMatchingGitHubCollaborators(r.Context(), collabNotifyParams{token: tok, projectID: existing.ID, projectName: existing.Name, owner: req.RepoOwner, repo: req.RepoName, inviter: user})
		writeJSON(w, http.StatusOK, map[string]any{"project": existing, "derived_role": derivedRole, "repository": repo.FullName, "imported_tasks": 0, "already_imported": true, "notified_collaborators": notified})
		return
	}
	s.createAndSyncImportedRepo(r.Context(), w, importedRepoInput{repo: repo, req: req, user: user, tok: tok, derivedRole: derivedRole})
}

func (s *Server) persistImportedProjectPG(ctx context.Context, project domain.Project, in importedRepoInput) error {
	if pgRepo, ok := s.pg.(*storage.PostgresRepository); ok {
		return pgRepo.WithTx(ctx, func(tx *storage.PostgresRepository) error {
			if err := tx.InsertProject(ctx, project); err != nil {
				return err
			}
			if err := tx.UpsertProjectMember(ctx, storage.ProjectMember{ProjectID: project.ID, UserID: in.user.ID, Role: in.derivedRole}, in.user.ID); err != nil {
				return err
			}
			return tx.UpsertGitHubIntegration(ctx, storage.GitHubIntegrationRecord{
				ProjectID: project.ID, RepoOwner: in.req.RepoOwner, RepoName: in.req.RepoName,
				AccessTokenEnc: in.user.GitHubTokenEnc, SyncStatus: "PENDING",
			})
		})
	}
	return s.persistImportedProjectPGNonTx(ctx, project, in)
}

func (s *Server) persistImportedProjectPGNonTx(ctx context.Context, project domain.Project, in importedRepoInput) error {
	if err := s.pg.UpsertProject(ctx, project); err != nil {
		return err
	}
	member := storage.ProjectMember{
		ProjectID: project.ID, UserID: in.user.ID, Name: in.user.Name, Email: in.user.Email,
		Role: in.derivedRole, AvatarDataURL: in.user.AvatarDataURL, GitHubUsername: in.user.GitHubUsername,
	}
	if err := s.users.UpsertProjectMember(ctx, member, in.user.ID); err != nil {
		_ = s.pg.ArchiveProject(ctx, project.ID)
		return err
	}
	if err := s.pg.UpsertGitHubIntegration(ctx, storage.GitHubIntegrationRecord{
		ProjectID: project.ID, RepoOwner: in.req.RepoOwner, RepoName: in.req.RepoName,
		AccessTokenEnc: in.user.GitHubTokenEnc, SyncStatus: "PENDING",
	}); err != nil {
		_ = s.pg.ArchiveProject(ctx, project.ID)
		return err
	}
	return nil
}

func (s *Server) createAndSyncImportedRepo(ctx context.Context, w http.ResponseWriter, in importedRepoInput) {
	targetDays := in.req.TargetDays
	if targetDays <= 0 {
		targetDays = 30
	}
	project := domain.Project{ID: newUUIDv4(), Name: in.repo.FullName, TargetDays: targetDays, StateVersion: 1, BaselineVersion: 1, CRev: 0.80, Lambda: 4.0}
	ghCfg := storedGitHubIntegration{RepoOwner: in.req.RepoOwner, RepoName: in.req.RepoName, AccessTokenEnc: in.user.GitHubTokenEnc, SyncStatus: "PENDING"}
	if s.pg != nil {
		if err := s.persistImportedProjectPG(ctx, project, in); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to persist imported project")
			return
		}
	} else {
		s.store.mu.Lock()
		s.store.projects[project.ID], s.store.github[project.ID] = project, ghCfg
		s.store.mu.Unlock()
		if err := s.upsertImportedMember(ctx, importedMemberInput{projectID: project.ID, user: in.user, role: in.derivedRole}); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to register repository member")
			return
		}
	}
	s.finalizeImportedRepo(ctx, w, importedFinalizeInput{project: project, ghCfg: ghCfg, in: in})
}

type importedFinalizeInput struct {
	project domain.Project
	ghCfg   storedGitHubIntegration
	in      importedRepoInput
}

func (s *Server) finalizeImportedRepo(ctx context.Context, w http.ResponseWriter, fi importedFinalizeInput) {
	sum, syncErr := s.syncGitHubAll(ctx, syncProjectCtx{projectID: fi.project.ID, cfg: fi.ghCfg, actorID: fi.in.user.ID})
	imported := sum.SyncedTasks
	if syncErr != nil {
		var fbErr error
		imported, fbErr = s.importFallbackIssues(ctx, ghGetReq{token: fi.in.tok, path: "/repos/" + fi.in.req.RepoOwner + "/" + fi.in.req.RepoName + "/issues?state=all&per_page=50"}, fi.project.ID)
		if fbErr != nil {
			writeErr(w, http.StatusInternalServerError, "failed to persist fallback issues")
			return
		}
	}
	notified := s.notifyMatchingGitHubCollaborators(ctx, collabNotifyParams{token: fi.in.tok, projectID: fi.project.ID, projectName: fi.project.Name, owner: fi.in.req.RepoOwner, repo: fi.in.req.RepoName, inviter: fi.in.user})
	meta := marshalCanonicalMeta(map[string]any{"repository": fi.in.repo.FullName, "imported_tasks": imported, "notified_collaborators": notified})
	if _, err := s.appendAuditEvent(ctx, auditEventInput{projectID: fi.project.ID, actorID: fi.in.user.ID, actionType: "GITHUB_REPO_IMPORTED", payloadCanonical: meta}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
	if s.pg != nil {
		if err := s.pg.InsertProjectEvent(ctx, storage.ProjectEventRecord{ID: newUUIDv4(), ProjectID: fi.project.ID, DeliveryID: "import-" + fi.project.ID, EventType: "GITHUB_REPO_IMPORTED", PayloadMeta: meta, ObservedAt: time.Now().UTC()}); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to persist import event")
			return
		}
	}
	writeJSON(w, http.StatusCreated, map[string]any{"project": fi.project, "derived_role": fi.in.derivedRole, "repository": fi.in.repo.FullName, "imported_tasks": imported, "notified_collaborators": notified})
}
