package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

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

func (s *Server) persistProjectIcon(ctx context.Context, projectID, icon string) error {
	if s.pg != nil {
		p, ok := s.pg.(projectIconPersister)
		if !ok {
			return errors.New("project icon persistence unavailable")
		}
		return p.UpdateProjectIcon(ctx, projectID, icon)
	}
	s.store.mu.Lock()
	if proj, ok := s.store.projects[projectID]; ok {
		proj.IconDataURL = icon
		s.store.projects[projectID] = proj
	}
	s.store.mu.Unlock()
	return nil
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
	if err := s.persistProjectIcon(r.Context(), projectID, icon); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to persist project icon")
		return
	}
	if _, err := s.appendAuditEvent(r.Context(), auditEventInput{projectID: projectID, actorID: claims.Sub, actionType: "PROJECT_ICON_UPDATED", payloadCanonical: marshalCanonicalMeta(map[string]bool{"has_icon": icon != ""})}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"project_id": projectID, "icon_data_url": icon})
}

type projectListItem struct {
	domain.Project
	Role       auth.Role `json:"role"`
	Repository string    `json:"repository,omitempty"`
}

func (s *Server) listProjectsPG(ctx context.Context, userID string) ([]projectListItem, error) {
	projects, err := s.pg.ListProjectsByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]projectListItem, 0, len(projects))
	for _, p := range projects {
		role, _ := s.users.GetMemberRole(ctx, p.ID, userID)
		repoName := ""
		if gh, err := s.pg.GetGitHubIntegration(ctx, p.ID); err == nil && gh.RepoOwner != "" && gh.RepoName != "" {
			repoName = gh.RepoOwner + "/" + gh.RepoName
		}
		out = append(out, projectListItem{Project: p, Role: role, Repository: repoName})
	}
	return out, nil
}

func (s *Server) listProjectsMemory(ctx context.Context, userID string) []projectListItem {
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	out := make([]projectListItem, 0)
	for _, p := range s.store.projects {
		role, err := s.users.GetMemberRole(ctx, p.ID, userID)
		if err != nil {
			continue
		}
		repoName := ""
		if gh, ok := s.store.github[p.ID]; ok && gh.RepoOwner != "" && gh.RepoName != "" {
			repoName = gh.RepoOwner + "/" + gh.RepoName
		}
		out = append(out, projectListItem{Project: p, Role: role, Repository: repoName})
	}
	return out
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	claims, _ := auth.ClaimsFromContext(r.Context())
	if s.pg == nil {
		writeJSON(w, http.StatusOK, s.listProjectsMemory(r.Context(), claims.Sub))
		return
	}
	out, err := s.listProjectsPG(r.Context(), claims.Sub)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load projects")
		return
	}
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
		if err := s.pg.InsertAuditLog(r.Context(), storage.AuditLogInput{ProjectID: projectID, ActorID: claims.Sub, ActionType: "ARCHIVE_PROJECT", PayloadCanonical: `{"archived":true}`}); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to append audit log")
			return
		}
	}
	s.clearMemoryProject(projectID)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "project_id": projectID})
}

func (s *Server) clearMemoryProject(projectID string) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	delete(s.store.projects, projectID)
	delete(s.store.tasks, projectID)
	delete(s.store.deps, projectID)
	delete(s.store.github, projectID)
	delete(s.store.proposals, projectID)
	delete(s.store.draftRisks, projectID)
	delete(s.store.auditLogs, projectID)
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

func (s *Server) leaveProjectLocked(ctx context.Context, projectID, userID string) (int, string) {
	role, err := s.users.GetMemberRole(ctx, projectID, userID)
	if err != nil {
		return http.StatusForbidden, "not a member of this project"
	}
	if code, msg := s.checkNotLastManager(ctx, projectID, role); code != 0 {
		return code, msg
	}
	if err := s.removeMemberInternal(ctx, projectID, userID); err != nil {
		return http.StatusInternalServerError, "failed to leave project"
	}
	return 0, ""
}

func (s *Server) handleLeaveProject(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	if s.pg == nil {
		s.store.mu.Lock()
	}
	code, msg := s.leaveProjectLocked(r.Context(), projectID, claims.Sub)
	if s.pg == nil {
		s.store.mu.Unlock()
	}
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	if _, err := s.appendAuditEvent(r.Context(), auditEventInput{projectID: projectID, actorID: claims.Sub, actionType: "MEMBER_LEFT_PROJECT", payloadCanonical: `{"scope":"tatica_only"}`}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"left": true, "project_id": projectID})
}

type memberRemovalInput struct {
	projectID     string
	callerID      string
	targetID      string
	targetIsOwner bool
}

func (s *Server) executeMemberRemoval(ctx context.Context, in memberRemovalInput) (int, string) {
	if s.pg == nil {
		s.store.mu.Lock()
		defer s.store.mu.Unlock()
	}
	callerRole, err := s.users.GetMemberRole(ctx, in.projectID, in.callerID)
	if err != nil || callerRole != auth.RoleManager {
		return http.StatusForbidden, "only project MANAGER can remove members"
	}
	targetRole, tErr := s.users.GetMemberRole(ctx, in.projectID, in.targetID)
	if tErr != nil {
		return http.StatusNotFound, "member not found in this project"
	}
	if in.targetIsOwner && in.callerID != in.targetID {
		return http.StatusForbidden, "cannot remove the GitHub repository owner; ownership can only be transferred on GitHub"
	}
	if code, msg := s.checkNotLastManager(ctx, in.projectID, targetRole); code != 0 {
		return code, msg
	}
	if err := s.removeMemberInternal(ctx, in.projectID, in.targetID); err != nil {
		return http.StatusInternalServerError, "failed to remove member"
	}
	return 0, ""
}

func (s *Server) handleRemoveMember(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	targetUserID := r.PathValue("userID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	targetIsOwner := s.isRepoOwner(r.Context(), projectID, targetUserID)
	if code, msg := s.executeMemberRemoval(r.Context(), memberRemovalInput{projectID: projectID, callerID: claims.Sub, targetID: targetUserID, targetIsOwner: targetIsOwner}); code != 0 {
		writeErr(w, code, msg)
		return
	}
	if _, err := s.appendAuditEvent(r.Context(), auditEventInput{projectID: projectID, actorID: claims.Sub, actionType: "MEMBER_REMOVED_BY_MANAGER", payloadCanonical: marshalCanonicalMeta(map[string]string{"removed_user_id": targetUserID, "scope": "tatica_only"})}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"removed": true, "project_id": projectID, "user_id": targetUserID})
}
