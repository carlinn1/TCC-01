package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/carlinn1/tcc-sistema/internal/audit"
	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

type projectIconPersister interface {
	UpdateProjectIcon(ctx context.Context, projectID, iconDataURL string) error
}

const maxProjectIconBodyBytes = 2 << 20 // 2 MiB to accommodate 1 MiB binary base64 data URL (GF-07)

func (s *Server) isRepoOwner(ctx context.Context, projectID, userID string) bool {
	cfg, ok := s.projectGitHubConfig(ctx, projectID)
	if !ok || strings.TrimSpace(cfg.RepoOwner) == "" {
		return false
	}
	u, err := s.users.GetUserByID(ctx, userID)
	if err != nil || strings.TrimSpace(u.GitHubUsername) == "" {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(u.GitHubUsername), strings.TrimSpace(cfg.RepoOwner))
}

func (s *Server) handleUpdateProjectIcon(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	if role, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub); err != nil || role != auth.RoleManager {
		writeErr(w, http.StatusForbidden, "only project MANAGER can update project icon")
		return
	}
	var req struct {
		IconDataURL string `json:"icon_data_url"`
	}
	if err := decodeStrictJSON(w, r, maxProjectIconBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid project icon payload")
		return
	}
	icon := strings.TrimSpace(req.IconDataURL)
	if icon != "" {
		if err := auth.ValidateAvatarDataURL(icon); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if p, ok := s.pg.(projectIconPersister); ok {
		if err := p.UpdateProjectIcon(r.Context(), projectID, icon); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to persist project icon")
			return
		}
	}
	s.store.mu.Lock()
	if proj, ok := s.store.projects[projectID]; ok {
		proj.IconDataURL = icon
		s.store.projects[projectID] = proj
	}
	s.store.mu.Unlock()
	s.appendAuditEvent(projectID, claims.Sub, "PROJECT_ICON_UPDATED", `{"has_icon":`+map[bool]string{true: "true", false: "false"}[icon != ""]+`}`)
	writeJSON(w, http.StatusOK, map[string]any{"project_id": projectID, "icon_data_url": icon})
}

type projectListItem struct {
	domain.Project
	Role       auth.Role `json:"role"`
	Repository string    `json:"repository,omitempty"`
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	claims, _ := auth.ClaimsFromContext(r.Context())
	if s.pg != nil {
		projects, err := s.pg.ListProjectsByUser(r.Context(), claims.Sub)
		if err == nil {
			out := make([]projectListItem, 0, len(projects))
			for _, p := range projects {
				role, _ := s.users.GetMemberRole(r.Context(), p.ID, claims.Sub)
				repoName := ""
				if gh, err := s.pg.GetGitHubIntegration(r.Context(), p.ID); err == nil && gh.RepoOwner != "" && gh.RepoName != "" {
					repoName = gh.RepoOwner + "/" + gh.RepoName
				}
				out = append(out, projectListItem{Project: p, Role: role, Repository: repoName})
			}
			writeJSON(w, http.StatusOK, out)
			return
		}
	}
	s.store.mu.RLock()
	out := make([]projectListItem, 0)
	for _, p := range s.store.projects {
		if role, err := s.users.GetMemberRole(r.Context(), p.ID, claims.Sub); err == nil {
			repoName := ""
			if gh, ok := s.store.github[p.ID]; ok && gh.RepoOwner != "" && gh.RepoName != "" {
				repoName = gh.RepoOwner + "/" + gh.RepoName
			}
			out = append(out, projectListItem{Project: p, Role: role, Repository: repoName})
		}
	}
	s.store.mu.RUnlock()
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	role, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub)
	if err != nil || role != auth.RoleManager {
		writeErr(w, http.StatusForbidden, "only project MANAGER can delete this project")
		return
	}
	if s.pg != nil {
		if err := s.pg.ArchiveProject(r.Context(), projectID); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to archive project")
			return
		}
		_ = s.pg.InsertAuditLog(r.Context(), projectID, claims.Sub, "ARCHIVE_PROJECT", `{"archived":true}`)
	}
	s.store.mu.Lock()
	delete(s.store.projects, projectID)
	delete(s.store.tasks, projectID)
	delete(s.store.deps, projectID)
	delete(s.store.github, projectID)
	delete(s.store.proposals, projectID)
	delete(s.store.draftRisks, projectID)
	delete(s.store.auditLogs, projectID)
	s.store.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "project_id": projectID})
}

type memberRemover interface {
	RemoveProjectMember(ctx context.Context, projectID, userID string) error
}

func (s *Server) countProjectManagers(ctx context.Context, projectID string) (int, error) {
	members, err := s.users.ListProjectMembers(ctx, projectID)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, m := range members {
		if m.Role == auth.RoleManager {
			count++
		}
	}
	return count, nil
}

func (s *Server) checkNotLastManager(ctx context.Context, projectID string, role auth.Role) (int, string) {
	if role != auth.RoleManager {
		return 0, ""
	}
	mgrCount, err := s.countProjectManagers(ctx, projectID)
	if err != nil {
		return http.StatusInternalServerError, "failed to verify project managers"
	}
	if mgrCount <= 1 {
		return http.StatusBadRequest, "cannot remove or leave as the last project MANAGER"
	}
	return 0, ""
}

func (s *Server) handleLeaveProject(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	s.store.mu.Lock()
	role, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub)
	if err != nil {
		s.store.mu.Unlock()
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	if code, msg := s.checkNotLastManager(r.Context(), projectID, role); code != 0 {
		s.store.mu.Unlock()
		writeErr(w, code, msg)
		return
	}
	if err := s.removeMemberInternal(r.Context(), projectID, claims.Sub); err != nil {
		s.store.mu.Unlock()
		writeErr(w, http.StatusInternalServerError, "failed to leave project")
		return
	}
	s.store.mu.Unlock()
	s.appendAuditEvent(projectID, claims.Sub, "MEMBER_LEFT_PROJECT", `{"scope":"tatica_only"}`)
	writeJSON(w, http.StatusOK, map[string]any{"left": true, "project_id": projectID})
}

func (s *Server) handleRemoveMember(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	targetUserID := r.PathValue("userID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	// Check repo ownership BEFORE acquiring s.store.mu.Lock() to avoid RLock-under-Lock deadlock.
	targetIsOwner := s.isRepoOwner(r.Context(), projectID, targetUserID)
	s.store.mu.Lock()
	callerRole, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub)
	if err != nil || callerRole != auth.RoleManager {
		s.store.mu.Unlock()
		writeErr(w, http.StatusForbidden, "only project MANAGER can remove members")
		return
	}
	targetRole, tErr := s.users.GetMemberRole(r.Context(), projectID, targetUserID)
	if tErr != nil {
		s.store.mu.Unlock()
		writeErr(w, http.StatusNotFound, "member not found in this project")
		return
	}
	if targetIsOwner && claims.Sub != targetUserID {
		s.store.mu.Unlock()
		writeErr(w, http.StatusForbidden, "cannot remove the GitHub repository owner; ownership can only be transferred on GitHub")
		return
	}
	if code, msg := s.checkNotLastManager(r.Context(), projectID, targetRole); code != 0 {
		s.store.mu.Unlock()
		writeErr(w, code, msg)
		return
	}
	if err := s.removeMemberInternal(r.Context(), projectID, targetUserID); err != nil {
		s.store.mu.Unlock()
		writeErr(w, http.StatusInternalServerError, "failed to remove member")
		return
	}
	s.store.mu.Unlock()
	s.appendAuditEvent(projectID, claims.Sub, "MEMBER_REMOVED_BY_MANAGER", `{"removed_user_id":"`+targetUserID+`","scope":"tatica_only"}`)
	writeJSON(w, http.StatusOK, map[string]any{"removed": true, "project_id": projectID, "user_id": targetUserID})
}

func (s *Server) handleListDependencies(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	if s.pg != nil {
		if deps, err := s.pg.ListDependencies(r.Context(), projectID); err == nil {
			writeJSON(w, http.StatusOK, deps)
			return
		}
	}
	s.store.mu.RLock()
	deps := append([]domain.Dependency(nil), s.store.deps[projectID]...)
	s.store.mu.RUnlock()
	if deps == nil {
		deps = []domain.Dependency{}
	}
	writeJSON(w, http.StatusOK, deps)
}

func (s *Server) handleListAuditLogs(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	if s.pg != nil {
		if logs, err := s.pg.ListAuditLogs(r.Context(), projectID, 50, 0); err == nil && len(logs) > 0 {
			writeJSON(w, http.StatusOK, logs)
			return
		}
	}
	s.store.mu.RLock()
	logs := append([]audit.LogEntry(nil), s.store.auditLogs[projectID]...)
	s.store.mu.RUnlock()
	if logs == nil {
		logs = []audit.LogEntry{}
	}
	writeJSON(w, http.StatusOK, logs)
}

func (s *Server) handleListProjectEvents(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	if s.pg != nil {
		if events, err := s.pg.ListProjectEvents(r.Context(), projectID); err == nil {
			writeJSON(w, http.StatusOK, events)
			return
		}
	}
	writeJSON(w, http.StatusOK, []storage.ProjectEventRecord{})
}

func (s *Server) handleListAuditAnchors(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	if s.pg != nil {
		if anchors, err := s.pg.ListAuditAnchors(r.Context(), projectID); err == nil {
			writeJSON(w, http.StatusOK, anchors)
			return
		}
	}
	writeJSON(w, http.StatusOK, []storage.AnchorRecord{})
}

func (s *Server) isProjectMember(r *http.Request, projectID string) bool {
	claims, ok := auth.ClaimsFromContext(r.Context())
	if !ok {
		return false
	}
	_, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub)
	return err == nil
}
