package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

// ProjectNotification represents an in-app invitation sent to a Tática user for a GitHub project.
type ProjectNotification struct {
	ID            string     `json:"id"`
	ProjectID     string     `json:"project_id"`
	ProjectName   string     `json:"project_name"`
	Repository    string     `json:"repository"`
	RecipientID   string     `json:"recipient_id"`
	InvitedByID   string     `json:"invited_by_id"`
	InvitedByName string     `json:"invited_by_name"`
	Role          auth.Role  `json:"role"`
	Status        string     `json:"status"`
	CreatedAt     time.Time  `json:"created_at"`
	RespondedAt   *time.Time `json:"responded_at,omitempty"`
}

type githubUserLookup interface {
	GetUserByGitHubUsername(ctx context.Context, username string) (storage.UserRecord, error)
}

type notificationPersister interface {
	UpsertNotification(ctx context.Context, n storage.NotificationRecord) error
	ListNotificationsByRecipient(ctx context.Context, recipientID string) ([]storage.NotificationRecord, error)
	ListNotificationsByProject(ctx context.Context, projectID string) ([]storage.NotificationRecord, error)
	UpdateNotificationStatus(ctx context.Context, id, status string, respondedAt time.Time) error
}

type inviteRequest struct {
	projectID   string
	projectName string
	repository  string
	recipient   storage.UserRecord
	inviter     storage.UserRecord
	role        auth.Role
}

type collabNotifyParams struct {
	token       string
	projectID   string
	projectName string
	owner       string
	repo        string
	inviter     storage.UserRecord
}

func (s *Server) notifStore() (notificationPersister, bool) {
	p, ok := s.users.(notificationPersister)
	return p, ok
}

func toAPINotification(r storage.NotificationRecord) ProjectNotification {
	return ProjectNotification{
		ID: r.ID, ProjectID: r.ProjectID, ProjectName: r.ProjectName, Repository: r.Repository,
		RecipientID: r.RecipientID, InvitedByID: r.InvitedByID, InvitedByName: r.InvitedByName,
		Role: r.Role, Status: r.Status, CreatedAt: r.CreatedAt, RespondedAt: r.RespondedAt,
	}
}

func (s *Server) findUserByGitHubUsername(ctx context.Context, login string) (storage.UserRecord, bool) {
	if l, ok := s.users.(githubUserLookup); ok {
		if u, err := l.GetUserByGitHubUsername(ctx, login); err == nil {
			return u, true
		}
	}
	return storage.UserRecord{}, false
}

func (s *Server) createOrRefreshInvite(ctx context.Context, req inviteRequest) ProjectNotification {
	now := time.Now().UTC()
	notif := s.upsertInMemoryInvite(req, now)
	if p, ok := s.notifStore(); ok {
		_ = p.UpsertNotification(ctx, storage.NotificationRecord{
			ID: notif.ID, ProjectID: notif.ProjectID, ProjectName: notif.ProjectName, Repository: notif.Repository,
			RecipientID: notif.RecipientID, InvitedByID: notif.InvitedByID, InvitedByName: notif.InvitedByName,
			Role: notif.Role, Status: notif.Status, CreatedAt: notif.CreatedAt,
		})
	}
	return notif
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

func (s *Server) notifyMatchingGitHubCollaborators(ctx context.Context, p collabNotifyParams) int {
	var raw []githubCollaboratorAPIItem
	path := "/repos/" + p.owner + "/" + p.repo + "/collaborators?per_page=100"
	if _, err := s.githubAPIGet(ctx, ghGetReq{token: p.token, path: path, dst: &raw}); err != nil {
		return 0
	}
	count := 0
	fullName := p.owner + "/" + p.repo
	for _, c := range raw {
		if strings.EqualFold(c.Login, p.inviter.GitHubUsername) {
			continue
		}
		target, ok := s.findUserByGitHubUsername(ctx, c.Login)
		if !ok || target.ID == p.inviter.ID {
			continue
		}
		role := deriveGitHubRole(c.Permissions.Admin, c.Permissions.Maintain, c.Permissions.Push)
		s.createOrRefreshInvite(ctx, inviteRequest{projectID: p.projectID, projectName: p.projectName, repository: fullName, recipient: target, inviter: p.inviter, role: role})
		count++
	}
	return count
}

func countPendingNotifications(items []ProjectNotification) int {
	pending := 0
	for _, n := range items {
		if n.Status == "PENDING" {
			pending++
		}
	}
	return pending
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

func (s *Server) handleListNotifications(w http.ResponseWriter, r *http.Request) {
	claims, _ := auth.ClaimsFromContext(r.Context())
	if p, ok := s.notifStore(); ok {
		if rows, err := p.ListNotificationsByRecipient(r.Context(), claims.Sub); err == nil {
			items := make([]ProjectNotification, 0, len(rows))
			for _, row := range rows {
				items = append(items, toAPINotification(row))
			}
			writeJSON(w, http.StatusOK, map[string]any{"items": items, "pending_count": countPendingNotifications(items)})
			return
		}
	}
	items := s.listMemoryNotificationsForUser(claims.Sub)
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "pending_count": countPendingNotifications(items)})
}

type respondNotificationReq struct {
	Action string `json:"action"`
}

func (s *Server) acceptInviteMembership(ctx context.Context, userID string, n ProjectNotification) (int, string) {
	user, err := s.users.GetUserByID(ctx, userID)
	if err != nil {
		return http.StatusInternalServerError, "failed to load recipient profile"
	}
	member := storage.ProjectMember{
		ProjectID: n.ProjectID, UserID: user.ID, Name: user.Name, Email: user.Email,
		Role: n.Role, AvatarDataURL: user.AvatarDataURL, GitHubUsername: user.GitHubUsername,
	}
	if err := s.users.UpsertProjectMember(ctx, member, n.InvitedByID); err != nil {
		return http.StatusInternalServerError, "failed to join project"
	}
	return 0, ""
}

func (s *Server) persistNotificationDecision(ctx context.Context, n ProjectNotification, now time.Time) {
	s.store.mu.Lock()
	for i := range s.store.notifications {
		if s.store.notifications[i].ID == n.ID {
			s.store.notifications[i] = n
			break
		}
	}
	s.store.mu.Unlock()
	if p, ok := s.notifStore(); ok {
		_ = p.UpdateNotificationStatus(ctx, n.ID, n.Status, now)
	}
}

func parseInviteAction(w http.ResponseWriter, r *http.Request) (string, bool) {
	var req respondNotificationReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid notification response payload")
		return "", false
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action != "accept" && action != "decline" {
		writeErr(w, http.StatusBadRequest, "action must be accept or decline")
		return "", false
	}
	return action, true
}

func (s *Server) handleRespondNotification(w http.ResponseWriter, r *http.Request) {
	claims, _ := auth.ClaimsFromContext(r.Context())
	action, ok := parseInviteAction(w, r)
	if !ok {
		return
	}
	n, found := s.findNotificationByID(r.Context(), claims.Sub, r.PathValue("notificationID"))
	if !found {
		writeErr(w, http.StatusNotFound, "notification not found")
		return
	}
	if n.RecipientID != claims.Sub {
		writeErr(w, http.StatusForbidden, "cannot respond to another user's notification")
		return
	}
	if n.Status != "PENDING" {
		writeErr(w, http.StatusConflict, "notification already responded")
		return
	}
	if action == "accept" {
		if code, msg := s.acceptInviteMembership(r.Context(), claims.Sub, n); code != 0 {
			writeErr(w, code, msg)
			return
		}
	}
	s.finalizeInviteDecision(r.Context(), w, n, claims.Sub, action)
}

func (s *Server) finalizeInviteDecision(ctx context.Context, w http.ResponseWriter, n ProjectNotification, userID, action string) {
	now := time.Now().UTC()
	auditAction := "INVITE_DECLINED"
	n.Status = "DECLINED"
	if action == "accept" {
		n.Status = "ACCEPTED"
		auditAction = "INVITE_ACCEPTED"
	}
	n.RespondedAt = &now
	s.persistNotificationDecision(ctx, n, now)
	s.appendAuditEvent(n.ProjectID, userID, auditAction, fmt.Sprintf(`{"notification_id":"%s","role":"%s"}`, n.ID, n.Role))
	writeJSON(w, http.StatusOK, map[string]any{"notification": n})
}

func (s *Server) findNotificationByID(ctx context.Context, userID, notifID string) (ProjectNotification, bool) {
	s.store.mu.RLock()
	for _, n := range s.store.notifications {
		if n.ID == notifID {
			s.store.mu.RUnlock()
			return n, true
		}
	}
	s.store.mu.RUnlock()
	p, ok := s.notifStore()
	if !ok {
		return ProjectNotification{}, false
	}
	rows, err := p.ListNotificationsByRecipient(ctx, userID)
	if err != nil {
		return ProjectNotification{}, false
	}
	for _, row := range rows {
		if row.ID == notifID {
			return toAPINotification(row), true
		}
	}
	return ProjectNotification{}, false
}

type sendProjectInviteReq struct {
	GitHubUsername string    `json:"github_username"`
	Email          string    `json:"email"`
	Role           auth.Role `json:"role"`
}

func isValidRole(role auth.Role) bool {
	return role == auth.RoleManager || role == auth.RoleDeveloper || role == auth.RoleAuditor
}

func (s *Server) projectDisplayMeta(projectID string) (string, string) {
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
	// GF-04 / GF-05: AUDITOR may follow the project inside Tática without GitHub access (e.g., professor/EPS).
	// DEVELOPER and MANAGER strictly require GitHub repository collaborator verification.
	if reqRole != auth.RoleAuditor {
		checkLogin := login
		if checkLogin == "" {
			checkLogin = target.GitHubUsername
		}
		if err := s.verifyGitHubCollaboratorForInvite(r.Context(), ghInviteVerify{projectID: projectID, inviterID: claims.Sub, targetLogin: checkLogin}); err != nil {
			writeErr(w, http.StatusForbidden, err.Error())
			return
		}
	}
	inviter, err := s.users.GetUserByID(r.Context(), claims.Sub)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "inviter not found")
		return
	}
	projName, repo := s.projectDisplayMeta(projectID)
	notif := s.createOrRefreshInvite(r.Context(), inviteRequest{projectID: projectID, projectName: projName, repository: repo, recipient: target, inviter: inviter, role: reqRole})
	identifier := target.GitHubUsername
	if identifier == "" {
		identifier = target.Email
	}
	auditMeta, _ := json.Marshal(map[string]any{"notification_id": notif.ID, "target": identifier, "role": reqRole})
	s.appendAuditEvent(projectID, claims.Sub, "INVITE_SENT", string(auditMeta))
	writeJSON(w, http.StatusCreated, notif)
}

type notificationDeleter interface {
	DeleteNotification(ctx context.Context, id, recipientID string) error
}

func (s *Server) handleDeleteNotification(w http.ResponseWriter, r *http.Request) {
	claims, _ := auth.ClaimsFromContext(r.Context())
	notifID := r.PathValue("notificationID")
	n, found := s.findNotificationByID(r.Context(), claims.Sub, notifID)
	if !found {
		writeErr(w, http.StatusNotFound, "notification not found")
		return
	}
	if n.RecipientID != claims.Sub {
		writeErr(w, http.StatusForbidden, "cannot delete another user's notification")
		return
	}
	if del, ok := s.users.(notificationDeleter); ok {
		if err := del.DeleteNotification(r.Context(), notifID, claims.Sub); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to delete notification")
			return
		}
	}
	s.store.mu.Lock()
	for i := range s.store.notifications {
		if s.store.notifications[i].ID == notifID && s.store.notifications[i].RecipientID == claims.Sub {
			s.store.notifications = append(s.store.notifications[:i], s.store.notifications[i+1:]...)
			break
		}
	}
	s.store.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": notifID})
}

func (s *Server) loadProjectInvitesSnapshot(ctx context.Context, projectID string) []ProjectNotification {
	if p, ok := s.notifStore(); ok {
		if rows, err := p.ListNotificationsByProject(ctx, projectID); err == nil {
			out := make([]ProjectNotification, 0, len(rows))
			for _, row := range rows {
				out = append(out, toAPINotification(row))
			}
			return out
		}
	}
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	var out []ProjectNotification
	for i := len(s.store.notifications) - 1; i >= 0; i-- {
		if s.store.notifications[i].ProjectID == projectID {
			out = append(out, s.store.notifications[i])
		}
	}
	return out
}

func (s *Server) handleListProjectInvites(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	if role, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub); err != nil || role != auth.RoleManager {
		writeErr(w, http.StatusForbidden, "only project MANAGER can view project invites")
		return
	}
	snapshot := s.loadProjectInvitesSnapshot(r.Context(), projectID)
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
