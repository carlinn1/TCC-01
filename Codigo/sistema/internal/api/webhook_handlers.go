package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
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

func (s *Server) handleGitHubWebhook(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	deliveryID := strings.TrimSpace(r.Header.Get("X-GitHub-Delivery"))
	sigHeader := strings.TrimSpace(r.Header.Get("X-Hub-Signature-256"))
	ghEvent := strings.TrimSpace(r.Header.Get("X-GitHub-Event"))
	if deliveryID == "" {
		writeErr(w, http.StatusBadRequest, "missing X-GitHub-Delivery header")
		return
	}

	s.store.mu.RLock()
	cfg, ok := s.store.github[projectID]
	s.store.mu.RUnlock()
	if !ok && s.pg != nil {
		if pgCfg, err := s.pg.GetGitHubIntegration(r.Context(), projectID); err == nil {
			cfg = storedGitHubIntegration{RepoOwner: pgCfg.RepoOwner, RepoName: pgCfg.RepoName, WebhookSecretEnc: pgCfg.WebhookSecretEnc}
			ok = true
		}
	}
	if !ok || cfg.WebhookSecretEnc == "" {
		writeErr(w, http.StatusNotFound, "webhook secret not configured for this project")
		return
	}
	secret, err := s.sealer.Decrypt(cfg.WebhookSecretEnc)
	if err != nil || secret == "" {
		writeErr(w, http.StatusInternalServerError, "failed to decrypt webhook secret")
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, MaxRequestBodyBytes))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "failed to read webhook body")
		return
	}
	// GF-01: constant-time HMAC-SHA256 verification before any parsing
	if !verifyGitHubHMAC256(secret, body, sigHeader) {
		writeErr(w, http.StatusUnauthorized, "invalid webhook signature")
		return
	}
	if !s.webhookDeliveries.markIfNew(deliveryID) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "duplicate_ignored", "delivery_id": deliveryID})
		return
	}

	eventType := "PR_READY_FOR_REVIEW"
	switch ghEvent {
	case "workflow_run", "check_suite":
		eventType = "CI_FAILURE"
	case "pull_request_review":
		eventType = "PR_REVIEW_SUBMITTED"
	case "push":
		eventType = "PUSH"
	case "issues":
		eventType = "ISSUE_UPDATED"
	case "member":
		eventType = "MEMBER_UPDATED"
		var payload struct {
			Action string `json:"action"`
			Member struct {
				Login string `json:"login"`
			} `json:"member"`
		}
		if err := json.Unmarshal(body, &payload); err == nil && payload.Action == "removed" && payload.Member.Login != "" {
			if target, found := s.findUserByGitHubUsername(r.Context(), payload.Member.Login); found {
				if mRole, rErr := s.users.GetMemberRole(r.Context(), projectID, target.ID); rErr == nil {
					canRemove := mRole != auth.RoleManager
					if !canRemove {
						if members, mErr := s.users.ListProjectMembers(r.Context(), projectID); mErr == nil {
							mgrs := 0
							for _, m := range members {
								if m.Role == auth.RoleManager {
									mgrs++
								}
							}
							canRemove = mgrs > 1
						}
					}
					if canRemove {
						_ = s.removeMemberInternal(r.Context(), projectID, target.ID)
						s.appendAuditEvent(projectID, "github-webhook", "MEMBER_REMOVED_FROM_GITHUB", fmt.Sprintf(`{"github_username":"%s","user_id":"%s"}`, payload.Member.Login, target.ID))
					}
				}
			}
		}
	}
	meta := fmt.Sprintf(`{"github_event":"%s","repository":"%s/%s"}`, ghEvent, cfg.RepoOwner, cfg.RepoName)
	if s.pg != nil {
		_ = s.pg.InsertProjectEvent(r.Context(), storage.ProjectEventRecord{
			ID:          newUUIDv4(),
			ProjectID:   projectID,
			DeliveryID:  deliveryID,
			EventType:   eventType,
			PayloadMeta: meta,
			ObservedAt:  time.Now().UTC(),
		})
	}
	s.appendAuditEvent(projectID, "github-webhook", "WEBHOOK_"+eventType, meta)
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "accepted", "delivery_id": deliveryID, "event_type": eventType})
}
