package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

type webhookDeliveryTracker struct {
	mu   sync.Mutex
	seen map[string]time.Time
}

func newWebhookDeliveryTracker() *webhookDeliveryTracker {
	return &webhookDeliveryTracker{seen: make(map[string]time.Time)}
}

func (t *webhookDeliveryTracker) markIfNew(deliveryID string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, exists := t.seen[deliveryID]; exists {
		return false
	}
	t.seen[deliveryID] = time.Now().UTC()
	return true
}

func verifyGitHubHMAC256(secret string, body []byte, sigHeader string) bool {
	if secret == "" || !strings.HasPrefix(sigHeader, "sha256=") {
		return false
	}
	provided, err := hex.DecodeString(strings.TrimPrefix(sigHeader, "sha256="))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return hmac.Equal(provided, mac.Sum(nil))
}

type webhookAuthResult struct {
	projectID  string
	deliveryID string
	ghEvent    string
	cfg        storedGitHubIntegration
	body       []byte
}

func (s *Server) authenticateWebhook(r *http.Request) (webhookAuthResult, int, string) {
	res := webhookAuthResult{
		projectID:  r.PathValue("projectID"),
		deliveryID: strings.TrimSpace(r.Header.Get("X-GitHub-Delivery")),
		ghEvent:    strings.TrimSpace(r.Header.Get("X-GitHub-Event")),
	}
	if res.deliveryID == "" {
		return res, http.StatusBadRequest, "missing X-GitHub-Delivery header"
	}
	cfg, ok := s.projectGitHubConfig(r.Context(), res.projectID)
	if !ok || cfg.WebhookSecretEnc == "" {
		return res, http.StatusNotFound, "webhook secret not configured for this project"
	}
	res.cfg = cfg
	secret, err := s.sealer.Decrypt(cfg.WebhookSecretEnc)
	if err != nil || secret == "" {
		return res, http.StatusInternalServerError, "failed to decrypt webhook secret"
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, MaxRequestBodyBytes))
	if err != nil {
		return res, http.StatusBadRequest, "failed to read webhook body"
	}
	if !verifyGitHubHMAC256(secret, body, strings.TrimSpace(r.Header.Get("X-Hub-Signature-256"))) {
		return res, http.StatusUnauthorized, "invalid webhook signature"
	}
	res.body = body
	return res, 0, ""
}

type webhookPersistInput struct {
	wh        webhookAuthResult
	eventType string
	meta      string
}

// persistWebhookIfNew performs durable deduplication BEFORE any side effects (GF-07).
func (s *Server) persistWebhookIfNew(ctx context.Context, in webhookPersistInput) (bool, error) {
	if s.pg == nil {
		return s.webhookDeliveries.markIfNew(in.wh.deliveryID), nil
	}
	ev := storage.ProjectEventRecord{
		ID: newUUIDv4(), ProjectID: in.wh.projectID, DeliveryID: in.wh.deliveryID,
		EventType: in.eventType, PayloadMeta: in.meta, ObservedAt: time.Now().UTC(),
	}
	if dp, ok := s.pg.(projectEventIfNewPersister); ok {
		return dp.InsertProjectEventIfNew(ctx, ev)
	}
	return false, errors.New("durable webhook deduplication unavailable")
}

func (s *Server) handleGitHubWebhook(w http.ResponseWriter, r *http.Request) {
	wh, code, msg := s.authenticateWebhook(r)
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	eventType := mapGitHubWebhookEventType(wh.ghEvent)
	meta := marshalCanonicalMeta(map[string]string{
		"github_event": wh.ghEvent,
		"repository":   wh.cfg.RepoOwner + "/" + wh.cfg.RepoName,
	})
	isNew, err := s.persistWebhookIfNew(r.Context(), webhookPersistInput{wh: wh, eventType: eventType, meta: meta})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to persist webhook event")
		return
	}
	if !isNew {
		writeJSON(w, http.StatusOK, map[string]any{"status": "duplicate_ignored", "delivery_id": wh.deliveryID})
		return
	}
	if wh.ghEvent == "member" {
		if err := s.handleMemberRemovedWebhook(r, wh.projectID, wh.body); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to append member audit log")
			return
		}
	}
	if _, err := s.appendAuditEvent(r.Context(), auditEventInput{projectID: wh.projectID, actorID: "github-webhook", actionType: "WEBHOOK_" + eventType, payloadCanonical: meta}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "accepted", "delivery_id": wh.deliveryID, "event_type": eventType})
}

func mapGitHubWebhookEventType(ghEvent string) string {
	switch ghEvent {
	case "workflow_run", "check_suite":
		return "CI_FAILURE"
	case "pull_request_review":
		return "PR_REVIEW_SUBMITTED"
	case "push":
		return "PUSH"
	case "issues":
		return "ISSUE_UPDATED"
	case "member":
		return "MEMBER_UPDATED"
	default:
		return "PR_READY_FOR_REVIEW"
	}
}

func (s *Server) canRemoveMemberByWebhook(ctx context.Context, projectID, userID string) bool {
	role, err := s.users.GetMemberRole(ctx, projectID, userID)
	if err != nil {
		return false
	}
	if role != auth.RoleManager {
		return true
	}
	members, err := s.users.ListProjectMembers(ctx, projectID)
	if err != nil {
		return false
	}
	mgrs := 0
	for _, m := range members {
		if m.Role == auth.RoleManager {
			mgrs++
		}
	}
	return mgrs > 1
}

func (s *Server) handleMemberRemovedWebhook(r *http.Request, projectID string, body []byte) error {
	var payload struct {
		Action string `json:"action"`
		Member struct {
			Login string `json:"login"`
		} `json:"member"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.Action != "removed" || payload.Member.Login == "" {
		return nil
	}
	target, found := s.findUserByGitHubUsername(r.Context(), payload.Member.Login)
	if !found || !s.canRemoveMemberByWebhook(r.Context(), projectID, target.ID) {
		return nil
	}
	if err := s.removeMemberInternal(r.Context(), projectID, target.ID); err != nil {
		return err
	}
	meta := marshalCanonicalMeta(map[string]string{"github_username": payload.Member.Login, "user_id": target.ID})
	_, err := s.appendAuditEvent(r.Context(), auditEventInput{projectID: projectID, actorID: "github-webhook", actionType: "MEMBER_REMOVED_FROM_GITHUB", payloadCanonical: meta})
	return err
}
