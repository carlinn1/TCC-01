package api

import (
	"context"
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
	Status        string     `json:"status"` // PENDING | ACCEPTED | DECLINED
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

func (s *Server) createOrRefreshInvite(ctx context.Context, projectID, projectName, repository string, recipient, inviter storage.UserRecord, role auth.Role) ProjectNotification {
	now := time.Now().UTC()
	var notif ProjectNotification
	s.store.mu.Lock()
	found := false
	for i := range s.store.notifications {
		n := &s.store.notifications[i]
		if n.ProjectID == projectID && n.RecipientID == recipient.ID && n.Status == "PENDING" {
			n.Role = role
			n.InvitedByID = inviter.ID
			n.InvitedByName = inviter.Name
			n.CreatedAt = now
			notif = *n
			found = true
			break
		}
	}
	if !found {
		notif = ProjectNotification{
			ID: newUUIDv4(), ProjectID: projectID, ProjectName: projectName, Repository: repository,
			RecipientID: recipient.ID, InvitedByID: inviter.ID, InvitedByName: inviter.Name,
			Role: role, Status: "PENDING", CreatedAt: now,
		}
		s.store.notifications = append(s.store.notifications, notif)
	}
	s.store.mu.Unlock()
	if p, ok := s.notifStore(); ok {
		_ = p.UpsertNotification(ctx, storage.NotificationRecord{
			ID: notif.ID, ProjectID: notif.ProjectID, ProjectName: notif.ProjectName, Repository: notif.Repository,
			RecipientID: notif.RecipientID, InvitedByID: notif.InvitedByID, InvitedByName: notif.InvitedByName,
			Role: notif.Role, Status: notif.Status, CreatedAt: notif.CreatedAt,
		})
	}
	return notif
}

func (s *Server) notifyMatchingGitHubCollaborators(ctx context.Context, tok, projectID, projectName, owner, repo string, inviter storage.UserRecord) int {
	var raw []struct {
		Login       string `json:"login"`
		Permissions struct {
			Admin    bool `json:"admin"`
			Maintain bool `json:"maintain"`
			Push     bool `json:"push"`
		} `json:"permissions"`
	}
	if _, err := s.githubAPIGet(ctx, tok, "/repos/"+owner+"/"+repo+"/collaborators?per_page=100", &raw); err != nil {
		return 0
	}
	count := 0
	fullName := owner + "/" + repo
	for _, c := range raw {
		if strings.EqualFold(c.Login, inviter.GitHubUsername) {
			continue
		}
		target, ok := s.findUserByGitHubUsername(ctx, c.Login)
		if !ok || target.ID == inviter.ID {
			continue
		}
		role := deriveGitHubRole(c.Permissions.Admin, c.Permissions.Maintain, c.Permissions.Push)
		s.createOrRefreshInvite(ctx, projectID, projectName, fullName, target, inviter, role)
		count++
	}
	return count
}

func (s *Server) handleListNotifications(w http.ResponseWriter, r *http.Request) {
	claims, _ := auth.ClaimsFromContext(r.Context())
	if p, ok := s.notifStore(); ok {
		if rows, err := p.ListNotificationsByRecipient(r.Context(), claims.Sub); err == nil {
			items := make([]ProjectNotification, 0, len(rows))
			pending := 0
			for _, row := range rows {
				if row.Status == "PENDING" {
					pending++
				}
				items = append(items, toAPINotification(row))
			}
			writeJSON(w, http.StatusOK, map[string]any{"items": items, "pending_count": pending})
			return
		}
	}
	s.store.mu.RLock()
	items := make([]ProjectNotification, 0)
	pending := 0
	for i := len(s.store.notifications) - 1; i >= 0; i-- {
		n := s.store.notifications[i]
		if n.RecipientID != claims.Sub {
			continue
		}
		if n.Status == "PENDING" {
			pending++
		}
		items = append(items, n)
	}
	s.store.mu.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "pending_count": pending})
}

type respondNotificationReq struct {
	Action string `json:"action"` // accept | decline
}

func (s *Server) handleRespondNotification(w http.ResponseWriter, r *http.Request) {
	claims, _ := auth.ClaimsFromContext(r.Context())
	notifID := r.PathValue("notificationID")
	var req respondNotificationReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid notification response payload")
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action != "accept" && action != "decline" {
		writeErr(w, http.StatusBadRequest, "action must be accept or decline")
		return
	}

	n, ok := s.findNotificationByID(r.Context(), claims.Sub, notifID)
	if !ok {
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

	// Execute member upsert BEFORE marking ACCEPTED so partial failures never trap the invite in 409.
	if action == "accept" {
		user, err := s.users.GetUserByID(r.Context(), claims.Sub)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to load recipient profile")
			return
		}
		if err := s.users.UpsertProjectMember(r.Context(), storage.ProjectMember{
			ProjectID: n.ProjectID, UserID: user.ID, Name: user.Name, Email: user.Email,
			Role: n.Role, AvatarDataURL: user.AvatarDataURL, GitHubUsername: user.GitHubUsername,
		}, n.InvitedByID); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to join project")
			return
		}
	}

	now := time.Now().UTC()
	nextStatus := "DECLINED"
	auditAction := "INVITE_DECLINED"
	if action == "accept" {
		nextStatus = "ACCEPTED"
		auditAction = "INVITE_ACCEPTED"
	}
	n.Status = nextStatus
	n.RespondedAt = &now

	s.store.mu.Lock()
	for i := range s.store.notifications {
		if s.store.notifications[i].ID == n.ID {
			s.store.notifications[i] = n
			break
		}
	}
	s.store.mu.Unlock()
	if p, ok := s.notifStore(); ok {
		_ = p.UpdateNotificationStatus(r.Context(), n.ID, nextStatus, now)
	}
	s.appendAuditEvent(n.ProjectID, claims.Sub, auditAction, fmt.Sprintf(`{"notification_id":"%s","role":"%s"}`, n.ID, n.Role))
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
	if p, ok := s.notifStore(); ok {
		if rows, err := p.ListNotificationsByRecipient(ctx, userID); err == nil {
			for _, row := range rows {
				if row.ID == notifID {
					return toAPINotification(row), true
				}
			}
		}
	}
	return ProjectNotification{}, false
}

type sendProjectInviteReq struct {
	GitHubUsername string    `json:"github_username"`
	Role           auth.Role `json:"role"`
}

func (s *Server) handleSendProjectInvite(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	role, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub)
	if err != nil || role != auth.RoleManager {
		writeErr(w, http.StatusForbidden, "only project MANAGER can invite collaborators")
		return
	}
	var req sendProjectInviteReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid invite payload")
		return
	}
	login, err := auth.ValidateGitHubUsername(req.GitHubUsername)
	if err != nil || login == "" {
		writeErr(w, http.StatusBadRequest, "invalid github_username")
		return
	}
	if req.Role != auth.RoleManager && req.Role != auth.RoleDeveloper && req.Role != auth.RoleAuditor {
		writeErr(w, http.StatusBadRequest, "invalid role")
		return
	}
	target, ok := s.findUserByGitHubUsername(r.Context(), login)
	if !ok {
		writeErr(w, http.StatusNotFound, "user with this github_username has not logged in to Tática yet")
		return
	}
	inviter, err := s.users.GetUserByID(r.Context(), claims.Sub)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "inviter not found")
		return
	}
	s.store.mu.RLock()
	projName := projectID
	if p, exists := s.store.projects[projectID]; exists && p.Name != "" {
		projName = p.Name
	}
	repo := projName
	if gh, exists := s.store.github[projectID]; exists && gh.RepoOwner != "" && gh.RepoName != "" {
		repo = gh.RepoOwner + "/" + gh.RepoName
	}
	s.store.mu.RUnlock()

	notif := s.createOrRefreshInvite(r.Context(), projectID, projName, repo, target, inviter, req.Role)
	s.appendAuditEvent(projectID, claims.Sub, "INVITE_SENT", fmt.Sprintf(`{"notification_id":"%s","github_username":"%s","role":"%s"}`, notif.ID, login, req.Role))
	writeJSON(w, http.StatusCreated, notif)
}

func (s *Server) handleListProjectInvites(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	role, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub)
	if err != nil || role != auth.RoleManager {
		writeErr(w, http.StatusForbidden, "only project MANAGER can view project invites")
		return
	}

	var snapshot []ProjectNotification
	if p, ok := s.notifStore(); ok {
		if rows, err := p.ListNotificationsByProject(r.Context(), projectID); err == nil {
			snapshot = make([]ProjectNotification, 0, len(rows))
			for _, row := range rows {
				snapshot = append(snapshot, toAPINotification(row))
			}
		}
	}
	if snapshot == nil {
		// Copy under RLock, then release lock before performing user lookups (no lock-across-I/O).
		s.store.mu.RLock()
		for i := len(s.store.notifications) - 1; i >= 0; i-- {
			if s.store.notifications[i].ProjectID == projectID {
				snapshot = append(snapshot, s.store.notifications[i])
			}
		}
		s.store.mu.RUnlock()
	}

	out := make([]map[string]any, 0, len(snapshot))
	for _, n := range snapshot {
		ghLogin := ""
		if u, err := s.users.GetUserByID(r.Context(), n.RecipientID); err == nil {
			ghLogin = u.GitHubUsername
		}
		out = append(out, map[string]any{
			"id":              n.ID,
			"github_username": ghLogin,
			"role":            n.Role,
			"status":          n.Status,
			"created_at":      n.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, out)
}
