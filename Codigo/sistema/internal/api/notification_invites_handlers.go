package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

func (s *Server) projectDisplayMeta(ctx context.Context, projectID string) (string, string) {
	if s.pg != nil {
		return s.projectDisplayMetaPG(ctx, projectID)
	}
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	projName := projectID
	if p, ok := s.store.projects[projectID]; ok && p.Name != "" {
		projName = p.Name
	}
	repo := projName
	if gh, ok := s.store.github[projectID]; ok && gh.RepoOwner != "" && gh.RepoName != "" {
		repo = gh.RepoOwner + "/" + gh.RepoName
	}
	return projName, repo
}

func (s *Server) projectDisplayMetaPG(ctx context.Context, projectID string) (string, string) {
	projName := projectID
	if pg, ok := s.pg.(projectByIDPersister); ok {
		if p, err := pg.GetProject(ctx, projectID); err == nil && p.Name != "" {
			projName = p.Name
		}
	}
	repo := projName
	if gh, err := s.pg.GetGitHubIntegration(ctx, projectID); err == nil && gh.RepoOwner != "" && gh.RepoName != "" {
		repo = gh.RepoOwner + "/" + gh.RepoName
	}
	return projName, repo
}

func (s *Server) parseSendInviteReq(w http.ResponseWriter, r *http.Request) (string, string, auth.Role, bool) {
	var req sendProjectInviteReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid invite payload")
		return "", "", "", false
	}
	if !isValidRole(req.Role) {
		writeErr(w, http.StatusBadRequest, "invalid role")
		return "", "", "", false
	}
	emailRaw := strings.TrimSpace(req.Email)
	loginRaw := strings.TrimPrefix(strings.TrimSpace(req.GitHubUsername), "@")
	if emailRaw != "" {
		email, err := auth.NormalizeEmail(emailRaw)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return "", "", "", false
		}
		return "", email, req.Role, true
	}
	login, err := auth.ValidateGitHubUsername(loginRaw)
	if err != nil || login == "" {
		writeErr(w, http.StatusBadRequest, "invalid github_username or email")
		return "", "", "", false
	}
	return login, "", req.Role, true
}

func (s *Server) findInviteTarget(ctx context.Context, login, email string) (storage.UserRecord, bool) {
	if email != "" {
		if u, err := s.users.GetUserByEmail(ctx, email); err == nil {
			return u, true
		}
		return storage.UserRecord{}, false
	}
	return s.findUserByGitHubUsername(ctx, login)
}

type nonAuditorInviteInput struct {
	projectID string
	inviterID string
	login     string
	target    storage.UserRecord
}

func (s *Server) verifyNonAuditorInvite(ctx context.Context, in nonAuditorInviteInput) error {
	checkLogin := in.login
	if checkLogin == "" {
		checkLogin = in.target.GitHubUsername
	}
	return s.verifyGitHubCollaboratorForInvite(ctx, ghInviteVerify{projectID: in.projectID, inviterID: in.inviterID, targetLogin: checkLogin})
}

func (s *Server) handleSendProjectInvite(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	if role, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub); err != nil || role != auth.RoleManager {
		writeErr(w, http.StatusForbidden, "only project MANAGER can invite collaborators")
		return
	}
	login, email, reqRole, ok := s.parseSendInviteReq(w, r)
	if !ok {
		return
	}
	target, found := s.findInviteTarget(r.Context(), login, email)
	if !found {
		writeErr(w, http.StatusNotFound, "user not found on Tática yet; ask them to log in first")
		return
	}
	if reqRole != auth.RoleAuditor {
		if err := s.verifyNonAuditorInvite(r.Context(), nonAuditorInviteInput{projectID: projectID, inviterID: claims.Sub, login: login, target: target}); err != nil {
			writeErr(w, http.StatusForbidden, err.Error())
			return
		}
	}
	inviter, err := s.users.GetUserByID(r.Context(), claims.Sub)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "inviter not found")
		return
	}
	s.issueAndAuditInvite(r.Context(), w, inviteRequest{projectID: projectID, recipient: target, inviter: inviter, role: reqRole})
}

func (s *Server) issueAndAuditInvite(ctx context.Context, w http.ResponseWriter, req inviteRequest) {
	req.projectName, req.repository = s.projectDisplayMeta(ctx, req.projectID)
	notif, err := s.createOrRefreshInvite(ctx, req)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to persist invite notification")
		return
	}
	identifier := req.recipient.GitHubUsername
	if identifier == "" {
		identifier = req.recipient.Email
	}
	auditMeta, _ := json.Marshal(map[string]any{"notification_id": notif.ID, "target": identifier, "role": req.role})
	if _, err := s.appendAuditEvent(ctx, auditEventInput{projectID: req.projectID, actorID: req.inviter.ID, actionType: "INVITE_SENT", payloadCanonical: string(auditMeta)}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
	writeJSON(w, http.StatusCreated, notif)
}

func (s *Server) loadProjectInvitesSnapshot(ctx context.Context, projectID string) ([]ProjectNotification, error) {
	if s.pg != nil {
		p, ok := s.notifStore()
		if !ok {
			return nil, errors.New("notification persistence unavailable")
		}
		rows, err := p.ListNotificationsByProject(ctx, projectID)
		if err != nil {
			return nil, err
		}
		out := make([]ProjectNotification, 0, len(rows))
		for _, row := range rows {
			out = append(out, toAPINotification(row))
		}
		return out, nil
	}
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	var out []ProjectNotification
	for i := len(s.store.notifications) - 1; i >= 0; i-- {
		if s.store.notifications[i].ProjectID == projectID {
			out = append(out, s.store.notifications[i])
		}
	}
	return out, nil
}

func (s *Server) handleListProjectInvites(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	if role, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub); err != nil || role != auth.RoleManager {
		writeErr(w, http.StatusForbidden, "only project MANAGER can view project invites")
		return
	}
	snapshot, err := s.loadProjectInvitesSnapshot(r.Context(), projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load project invites")
		return
	}
	out := make([]map[string]any, 0, len(snapshot))
	for _, n := range snapshot {
		ghLogin := ""
		if u, err := s.users.GetUserByID(r.Context(), n.RecipientID); err == nil {
			ghLogin = u.GitHubUsername
		}
		out = append(out, map[string]any{"id": n.ID, "github_username": ghLogin, "role": n.Role, "status": n.Status, "created_at": n.CreatedAt})
	}
	writeJSON(w, http.StatusOK, out)
}

type sendProjectInviteReq struct {
	GitHubUsername string    `json:"github_username"`
	Email          string    `json:"email"`
	Role           auth.Role `json:"role"`
}

func isValidRole(role auth.Role) bool {
	return role == auth.RoleManager || role == auth.RoleDeveloper || role == auth.RoleAuditor
}

func (s *Server) listMemoryNotificationsForUser(userID string) []ProjectNotification {
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	items := make([]ProjectNotification, 0)
	for i := len(s.store.notifications) - 1; i >= 0; i-- {
		if s.store.notifications[i].RecipientID == userID {
			items = append(items, s.store.notifications[i])
		}
	}
	return items
}

func (s *Server) upsertInMemoryInvite(req inviteRequest, now time.Time) ProjectNotification {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	for i := range s.store.notifications {
		n := &s.store.notifications[i]
		if n.ProjectID == req.projectID && n.RecipientID == req.recipient.ID && n.Status == "PENDING" {
			n.Role, n.InvitedByID, n.InvitedByName, n.CreatedAt = req.role, req.inviter.ID, req.inviter.Name, now
			return *n
		}
	}
	notif := ProjectNotification{
		ID: newUUIDv4(), ProjectID: req.projectID, ProjectName: req.projectName, Repository: req.repository,
		RecipientID: req.recipient.ID, InvitedByID: req.inviter.ID, InvitedByName: req.inviter.Name,
		Role: req.role, Status: "PENDING", CreatedAt: now,
	}
	s.store.notifications = append(s.store.notifications, notif)
	return notif
}

type notificationDeleter interface {
	DeleteNotification(ctx context.Context, id, recipientID string) error
}

func (s *Server) deleteMemoryNotification(notifID, recipientID string) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	for i := range s.store.notifications {
		if s.store.notifications[i].ID == notifID && s.store.notifications[i].RecipientID == recipientID {
			s.store.notifications = append(s.store.notifications[:i], s.store.notifications[i+1:]...)
			return
		}
	}
}

func (s *Server) handleDeleteNotification(w http.ResponseWriter, r *http.Request) {
	claims, _ := auth.ClaimsFromContext(r.Context())
	notifID := r.PathValue("notificationID")
	n, found, err := s.findNotificationByID(r.Context(), claims.Sub, notifID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load notification")
		return
	}
	if !found {
		writeErr(w, http.StatusNotFound, "notification not found")
		return
	}
	if n.RecipientID != claims.Sub {
		writeErr(w, http.StatusForbidden, "cannot delete another user's notification")
		return
	}
	if s.pg != nil {
		del, ok := s.users.(notificationDeleter)
		if !ok {
			writeErr(w, http.StatusInternalServerError, "notification delete persistence unavailable")
			return
		}
		if err := del.DeleteNotification(r.Context(), notifID, claims.Sub); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to delete notification")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": notifID})
		return
	}
	s.deleteMemoryNotification(notifID, claims.Sub)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": notifID})
}
