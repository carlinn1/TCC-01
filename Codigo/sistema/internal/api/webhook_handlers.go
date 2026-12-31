package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

const (
	maxWebhookDeliveryCache = 4096
	webhookDeliveryTTL      = 24 * time.Hour
)

type webhookDeliveryTracker struct {
	mu   sync.Mutex
	seen map[string]time.Time
}

func newWebhookDeliveryTracker() *webhookDeliveryTracker {
	return &webhookDeliveryTracker{seen: make(map[string]time.Time)}
}

func (t *webhookDeliveryTracker) evictExpiredLocked(now time.Time) {
	if len(t.seen) < maxWebhookDeliveryCache {
		return
	}
	for k, ts := range t.seen {
		if now.Sub(ts) >= webhookDeliveryTTL {
			delete(t.seen, k)
		}
	}
	if len(t.seen) >= maxWebhookDeliveryCache {
		clear(t.seen) // hard memory cap against CWE-400
	}
}

func (t *webhookDeliveryTracker) markIfNew(deliveryID string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now().UTC()
	t.evictExpiredLocked(now)
	if ts, exists := t.seen[deliveryID]; exists && now.Sub(ts) < webhookDeliveryTTL {
		return false
	}
	t.seen[deliveryID] = now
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

func readWebhookBody(w http.ResponseWriter, r *http.Request) ([]byte, int, string) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxRequestBodyBytes))
	if err == nil {
		return body, 0, ""
	}
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		return nil, http.StatusRequestEntityTooLarge, "webhook payload exceeds 1 MiB limit"
	}
	return nil, http.StatusBadRequest, "failed to read webhook body"
}

func (s *Server) authenticateWebhook(w http.ResponseWriter, r *http.Request) (webhookAuthResult, int, string) {
	res := webhookAuthResult{
		projectID: r.PathValue("projectID"), deliveryID: strings.TrimSpace(r.Header.Get("X-GitHub-Delivery")),
		ghEvent: strings.TrimSpace(r.Header.Get("X-GitHub-Event")),
	}
	if res.deliveryID == "" || res.ghEvent == "" {
		return res, http.StatusBadRequest, "missing X-GitHub-Delivery or X-GitHub-Event header"
	}
	cfg, ok := s.projectGitHubConfig(r.Context(), res.projectID)
	if !ok || cfg.WebhookSecretEnc == "" {
		return res, http.StatusUnauthorized, "webhook secret not configured for this project"
	}
	secret, err := s.sealer.Decrypt(cfg.WebhookSecretEnc)
	if err != nil || secret == "" {
		return res, http.StatusInternalServerError, "failed to decrypt webhook secret"
	}
	body, code, msg := readWebhookBody(w, r)
	if code != 0 {
		return res, code, msg
	}
	if !verifyGitHubHMAC256(secret, body, strings.TrimSpace(r.Header.Get("X-Hub-Signature-256"))) {
		return res, http.StatusUnauthorized, "invalid webhook signature"
	}
	res.cfg, res.body = cfg, body
	return res, 0, ""
}

type webhookPatchCtx struct {
	wh     webhookAuthResult
	parsed parsedWebhookPayload
	txIn   *storage.WebhookTxInput
}

func (s *Server) applyWebhookTaskPatchTx(ctx context.Context, pc webhookPatchCtx) string {
	task, found := s.resolveWebhookTask(ctx, pc.wh.projectID, pc.parsed)
	if !found {
		return ""
	}
	taskID := task.ID
	pc.txIn.Event.TaskID = &taskID
	if pc.parsed.gitEvent.EventType == "" {
		return taskID
	}
	tr := domain.ApplyGitEvent(task, pc.parsed.gitEvent, s.resolveProjectCRev(ctx, pc.wh.projectID))
	if tr.Task.Status != task.Status || tr.Task.ProgressC != task.ProgressC {
		pc.txIn.TaskPatch = &storage.WebhookTaskPatch{ProjectID: pc.wh.projectID, TaskID: task.ID, Status: tr.Task.Status, ProgressC: tr.Task.ProgressC}
		pc.txIn.BumpVersion = true
	}
	return taskID
}

func (s *Server) prepareWebhookTx(ctx context.Context, wh webhookAuthResult, parsed parsedWebhookPayload) (storage.WebhookTxInput, string, bool) {
	meta := marshalCanonicalMeta(parsed.meta)
	ev := storage.ProjectEventRecord{
		ID: newUUIDv4(), ProjectID: wh.projectID, DeliveryID: wh.deliveryID,
		EventType: parsed.eventType, PayloadMeta: meta, ObservedAt: time.Now().UTC(),
	}
	txIn := storage.WebhookTxInput{Event: ev, AuditActorID: "github-webhook", AuditActionType: "WEBHOOK_" + parsed.eventType, AuditPayload: meta}
	taskID := s.applyWebhookTaskPatchTx(ctx, webhookPatchCtx{wh: wh, parsed: parsed, txIn: &txIn})
	if parsed.memberAction == "removed" && parsed.memberLogin != "" {
		if target, found := s.findUserByGitHubUsername(ctx, parsed.memberLogin); found {
			txIn.MemberRemoveUserID = target.ID
			txIn.MemberRemoveMeta = marshalCanonicalMeta(map[string]string{"github_username": parsed.memberLogin, "user_id": target.ID})
		}
	}
	return txIn, taskID, txIn.BumpVersion
}

func (s *Server) applyWebhookEvent(ctx context.Context, in storage.WebhookTxInput) (storage.WebhookTxResult, error) {
	if s.pg != nil {
		if tp, ok := s.pg.(webhookTxPersister); ok {
			return tp.ApplyWebhookEventTx(ctx, in)
		}
		if dp, ok := s.pg.(projectEventIfNewPersister); ok {
			return s.applyWebhookFallbackPG(ctx, dp, in)
		}
		return storage.WebhookTxResult{}, errors.New("durable webhook deduplication unavailable")
	}
	return s.applyWebhookMemory(ctx, in)
}

func (s *Server) applyWebhookFallbackPG(ctx context.Context, dp projectEventIfNewPersister, in storage.WebhookTxInput) (storage.WebhookTxResult, error) {
	inserted, err := dp.InsertProjectEventIfNew(ctx, in.Event)
	if err != nil || !inserted {
		return storage.WebhookTxResult{Inserted: inserted}, err
	}
	if in.MemberRemoveUserID != "" && s.canRemoveMemberByWebhook(ctx, in.Event.ProjectID, in.MemberRemoveUserID) {
		_ = s.removeMemberInternal(ctx, in.Event.ProjectID, in.MemberRemoveUserID)
		_, _ = s.appendAuditEvent(ctx, auditEventInput{projectID: in.Event.ProjectID, actorID: in.AuditActorID, actionType: "MEMBER_REMOVED_FROM_GITHUB", payloadCanonical: in.MemberRemoveMeta})
	}
	_, err = s.appendAuditEvent(ctx, auditEventInput{projectID: in.Event.ProjectID, actorID: in.AuditActorID, actionType: in.AuditActionType, payloadCanonical: in.AuditPayload})
	return storage.WebhookTxResult{Inserted: true}, err
}

func (s *Server) commitWebhookMemoryState(in storage.WebhookTxInput) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.projectEvents[in.Event.ProjectID] = append([]storage.ProjectEventRecord{in.Event}, s.store.projectEvents[in.Event.ProjectID]...)
	if in.TaskPatch != nil {
		patchTaskInSlice(s.store.tasks[in.Event.ProjectID], *in.TaskPatch)
	}
	if in.BumpVersion {
		if p, ok := s.store.projects[in.Event.ProjectID]; ok {
			p.StateVersion++
			s.store.projects[in.Event.ProjectID] = p
		}
	}
}

func patchTaskInSlice(tasks []domain.Task, patch storage.WebhookTaskPatch) {
	for i := range tasks {
		if tasks[i].ID == patch.TaskID {
			tasks[i].Status, tasks[i].ProgressC = patch.Status, patch.ProgressC
		}
	}
}

func (s *Server) applyWebhookMemory(ctx context.Context, in storage.WebhookTxInput) (storage.WebhookTxResult, error) {
	if !s.webhookDeliveries.markIfNew(in.Event.DeliveryID) {
		return storage.WebhookTxResult{Inserted: false}, nil
	}
	s.commitWebhookMemoryState(in)
	if in.MemberRemoveUserID != "" && s.canRemoveMemberByWebhook(ctx, in.Event.ProjectID, in.MemberRemoveUserID) {
		_ = s.removeMemberInternal(ctx, in.Event.ProjectID, in.MemberRemoveUserID)
		_, _ = s.appendAuditEvent(ctx, auditEventInput{projectID: in.Event.ProjectID, actorID: in.AuditActorID, actionType: "MEMBER_REMOVED_FROM_GITHUB", payloadCanonical: in.MemberRemoveMeta})
	}
	_, err := s.appendAuditEvent(ctx, auditEventInput{projectID: in.Event.ProjectID, actorID: in.AuditActorID, actionType: in.AuditActionType, payloadCanonical: in.AuditPayload})
	return storage.WebhookTxResult{Inserted: true}, err
}

type webhookSideEffect struct {
	wh     webhookAuthResult
	parsed parsedWebhookPayload
	taskID string
	bumped bool
}

func (s *Server) dispatchWebhookSideEffects(ef webhookSideEffect) {
	if ef.bumped {
		s.scheduleDebouncedRecalc(ef.wh.projectID) // only reschedule Monte Carlo when state_version changed
	}
	if ef.parsed.isCIFailure && ef.taskID != "" {
		s.maybeTriggerCIFailureAI(ciFailureAIInput{projectID: ef.wh.projectID, taskID: ef.taskID, workflowName: ef.parsed.workflowName, conclusion: ef.parsed.conclusion})
	}
}

func validateWebhookPayload(wh webhookAuthResult) (parsedWebhookPayload, int, string) {
	parsed, err := parseWebhookPayload(wh)
	if err != nil {
		return parsed, http.StatusBadRequest, "invalid webhook JSON payload"
	}
	expectedRepo := wh.cfg.RepoOwner + "/" + wh.cfg.RepoName
	if parsed.repoFullName != "" && !strings.EqualFold(parsed.repoFullName, expectedRepo) {
		return parsed, http.StatusBadRequest, "webhook repository mismatch"
	}
	return parsed, 0, ""
}

func (s *Server) handleGitHubWebhook(w http.ResponseWriter, r *http.Request) {
	wh, code, msg := s.authenticateWebhook(w, r)
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	parsed, code, msg := validateWebhookPayload(wh)
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	if parsed.ignored {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ignored", "delivery_id": wh.deliveryID})
		return
	}
	txIn, taskID, bumped := s.prepareWebhookTx(r.Context(), wh, parsed)
	res, err := s.applyWebhookEvent(r.Context(), txIn)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to persist webhook event")
		return
	}
	if !res.Inserted {
		writeJSON(w, http.StatusOK, map[string]any{"status": "duplicate_ignored", "delivery_id": wh.deliveryID})
		return
	}
	s.dispatchWebhookSideEffects(webhookSideEffect{wh: wh, parsed: parsed, taskID: taskID, bumped: bumped})
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "accepted", "delivery_id": wh.deliveryID, "event_type": parsed.eventType})
}

func (s *Server) canRemoveMemberByWebhook(ctx context.Context, projectID, userID string) bool {
	if s.isRepoOwner(ctx, projectID, userID) {
		return false // GF-05: preserve repository owner
	}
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
