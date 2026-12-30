package api

import (
	"context"
	"errors"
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
	UpsertNotification(ctx context.Context, n storage.NotificationRecord) (string, error)
	ListNotificationsByRecipient(ctx context.Context, recipientID string) ([]storage.NotificationRecord, error)
	ListNotificationsByProject(ctx context.Context, projectID string) ([]storage.NotificationRecord, error)
	UpdateNotificationStatus(ctx context.Context, up storage.NotificationStatusUpdate) error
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

type inviteDecisionCtx struct {
	notif  ProjectNotification
	userID string
	action string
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

func (s *Server) createOrRefreshInvite(ctx context.Context, req inviteRequest) (ProjectNotification, error) {
	now := time.Now().UTC()
	if s.pg != nil {
		p, ok := s.notifStore()
		if !ok {
			return ProjectNotification{}, errors.New("notification persistence unavailable")
		}
		notif := ProjectNotification{
			ID: newUUIDv4(), ProjectID: req.projectID, ProjectName: req.projectName, Repository: req.repository,
			RecipientID: req.recipient.ID, InvitedByID: req.inviter.ID, InvitedByName: req.inviter.Name,
			Role: req.role, Status: "PENDING", CreatedAt: now,
		}
		persistedID, err := p.UpsertNotification(ctx, storage.NotificationRecord{
			ID: notif.ID, ProjectID: notif.ProjectID, ProjectName: notif.ProjectName, Repository: notif.Repository,
			RecipientID: notif.RecipientID, InvitedByID: notif.InvitedByID, InvitedByName: notif.InvitedByName,
			Role: notif.Role, Status: notif.Status, CreatedAt: notif.CreatedAt,
		})
		if err != nil {
			return ProjectNotification{}, err
		}
		notif.ID = persistedID
		return notif, nil
	}
	return s.upsertInMemoryInvite(req, now), nil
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
		if _, err := s.createOrRefreshInvite(ctx, inviteRequest{projectID: p.projectID, projectName: p.projectName, repository: fullName, recipient: target, inviter: p.inviter, role: role}); err != nil {
			continue
		}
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

func (s *Server) listNotificationsForPG(ctx context.Context, userID string) ([]ProjectNotification, bool, error) {
	p, ok := s.notifStore()
	if !ok {
		return nil, false, nil
	}
	rows, err := p.ListNotificationsByRecipient(ctx, userID)
	if err != nil {
		return nil, true, err
	}
	items := make([]ProjectNotification, 0, len(rows))
	for _, row := range rows {
		items = append(items, toAPINotification(row))
	}
	return items, true, nil
}

func (s *Server) handleListNotifications(w http.ResponseWriter, r *http.Request) {
	claims, _ := auth.ClaimsFromContext(r.Context())
	if s.pg != nil {
		items, handled, err := s.listNotificationsForPG(r.Context(), claims.Sub)
		if err != nil || !handled {
			writeErr(w, http.StatusInternalServerError, "failed to load notifications")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "pending_count": countPendingNotifications(items)})
		return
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

func (s *Server) persistNotificationDecision(ctx context.Context, n ProjectNotification, now time.Time) error {
	if s.pg != nil {
		p, ok := s.notifStore()
		if !ok {
			return errors.New("notification persistence unavailable")
		}
		return p.UpdateNotificationStatus(ctx, storage.NotificationStatusUpdate{ID: n.ID, Status: n.Status, RespondedAt: now})
	}
	s.store.mu.Lock()
	for i := range s.store.notifications {
		if s.store.notifications[i].ID == n.ID {
			s.store.notifications[i] = n
			break
		}
	}
	s.store.mu.Unlock()
	return nil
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
	n, found, err := s.findNotificationByID(r.Context(), claims.Sub, r.PathValue("notificationID"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load notification")
		return
	}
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
	s.finalizeInviteDecision(r.Context(), w, inviteDecisionCtx{notif: n, userID: claims.Sub, action: action})
}

func (s *Server) finalizeInviteDecision(ctx context.Context, w http.ResponseWriter, dc inviteDecisionCtx) {
	now := time.Now().UTC()
	auditAction, n := "INVITE_DECLINED", dc.notif
	n.Status = "DECLINED"
	if dc.action == "accept" {
		n.Status, auditAction = "ACCEPTED", "INVITE_ACCEPTED"
	}
	n.RespondedAt = &now
	if err := s.persistNotificationDecision(ctx, n, now); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to update notification")
		return
	}
	meta := marshalCanonicalMeta(map[string]any{"notification_id": n.ID, "role": n.Role})
	if _, err := s.appendAuditEvent(ctx, auditEventInput{projectID: n.ProjectID, actorID: dc.userID, actionType: auditAction, payloadCanonical: meta}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"notification": n})
}

func (s *Server) findNotificationByID(ctx context.Context, userID, notifID string) (ProjectNotification, bool, error) {
	if s.pg != nil {
		return s.findNotificationByIDPG(ctx, userID, notifID)
	}
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	for _, n := range s.store.notifications {
		if n.ID == notifID {
			return n, true, nil
		}
	}
	return ProjectNotification{}, false, nil
}

func (s *Server) findNotificationByIDPG(ctx context.Context, userID, notifID string) (ProjectNotification, bool, error) {
	p, ok := s.notifStore()
	if !ok {
		return ProjectNotification{}, false, errors.New("notification persistence unavailable")
	}
	rows, err := p.ListNotificationsByRecipient(ctx, userID)
	if err != nil {
		return ProjectNotification{}, false, err
	}
	for _, row := range rows {
		if row.ID == notifID {
			return toAPINotification(row), true, nil
		}
	}
	return ProjectNotification{}, false, nil
}
