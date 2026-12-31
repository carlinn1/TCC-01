package api

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/governance"
)

const (
	ciAIMaxConcurrent = 2
	ciAIDedupTTL      = 10 * time.Minute
	ciAICallTimeout   = 30 * time.Second
)

type ciAITrigger struct {
	enabled bool
	ttl     time.Duration
	now     func() time.Time
	sem     chan struct{}
	mu      sync.Mutex
	seen    map[string]time.Time
	rootCtx context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

func newCIAITrigger(enabled bool) *ciAITrigger {
	rootCtx, cancel := context.WithCancel(context.Background())
	return &ciAITrigger{
		enabled: enabled, ttl: ciAIDedupTTL,
		now: func() time.Time { return time.Now().UTC() },
		sem: make(chan struct{}, ciAIMaxConcurrent),
		seen: make(map[string]time.Time),
		rootCtx: rootCtx, cancel: cancel,
	}
}

func (t *ciAITrigger) start(parent context.Context) {
	if parent == nil {
		parent = context.Background()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cancel != nil {
		t.cancel()
	}
	t.rootCtx, t.cancel = context.WithCancel(parent)
}

func (t *ciAITrigger) stop() {
	t.mu.Lock()
	cancel := t.cancel
	t.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	t.wg.Wait()
}

// claim registers (projectID, taskID) under mutex BEFORE spawning the goroutine (anti double workflow_run+check_suite).
func (t *ciAITrigger) claim(key string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	for k, exp := range t.seen {
		if !now.Before(exp) {
			delete(t.seen, k)
		}
	}
	if exp, exists := t.seen[key]; exists && now.Before(exp) {
		return false
	}
	t.seen[key] = now.Add(t.ttl)
	return true
}

func (t *ciAITrigger) release(key string) {
	t.mu.Lock()
	delete(t.seen, key)
	t.mu.Unlock()
}

type ciFailureAIInput struct {
	projectID    string
	taskID       string
	workflowName string
	conclusion   string
}

func (s *Server) maybeTriggerCIFailureAI(in ciFailureAIInput) {
	tr := s.ciAITrigger
	if tr == nil || !tr.enabled || in.taskID == "" || s.aiClient == nil {
		return
	}
	key := in.projectID + ":" + in.taskID
	if !tr.claim(key) {
		return
	}
	select {
	case tr.sem <- struct{}{}:
		tr.wg.Add(1)
		go func() {
			defer tr.wg.Done()
			defer func() { <-tr.sem }()
			s.executeCIFailureAI(key, in)
		}()
	default:
		tr.release(key) // non-blocking semaphore full: do not stack blocked goroutines (GF-15)
	}
}

func (s *Server) executeCIFailureAI(dedupKey string, in ciFailureAIInput) {
	ctx, cancel := context.WithTimeout(s.ciAITrigger.rootCtx, ciAICallTimeout)
	defer cancel()
	snap, err := s.loadGovSnapshot(ctx, in.projectID)
	if err != nil {
		s.ciAITrigger.release(dedupKey)
		return
	}
	// GF-07: check draft_risks quota BEFORE aiLimiter so quota-full projects never burn LLM slots.
	if s.countActiveDrafts(ctx, in.projectID, snap.project.StateVersion) >= governance.MaxDraftRisksPerVersion {
		return
	}
	if !s.aiLimiter.Allow(in.projectID) {
		s.ciAITrigger.release(dedupKey)
		return
	}
	rawResp, err := s.aiClient.Propose(ctx, aiProposeReq{
		ProjectID: in.projectID, SystemPrompt: governedSystemPrompt,
		UserPrompt: formatCIFailurePrompt(in),
	})
	if err != nil {
		s.auditCIFailureAIBlock(ctx, ciAuditBlock{projectID: in.projectID, actionType: "CI_AI_PROVIDER_ERROR", reason: err.Error()})
		return
	}
	s.evaluateCIFailureProposal(ctx, ciEvalInput{snap: snap, in: in, rawResp: rawResp})
}

type ciEvalInput struct {
	snap    govProjectSnapshot
	in      ciFailureAIInput
	rawResp string
}

func formatCIFailurePrompt(in ciFailureAIInput) string {
	return "Mode: draft_risk\nTaskID: " + in.taskID +
		"\nSignal: CI_FAILURE (" + in.conclusion + ")\n" +
		governance.SanitizeTitle(in.workflowName) +
		"\nPropose ONLY CREATE_DRAFT_RISK pinned to TaskID=" + in.taskID + ". Zero PII."
}

func (s *Server) evaluateCIFailureProposal(ctx context.Context, ev ciEvalInput) {
	parsed, parseErr := governance.ParseStrictProposal([]byte(ev.rawResp))
	evalCtx := s.buildGovernanceEvalContext(ctx, ev.snap, parsed)
	dec := governance.ClassifyProposal([]byte(ev.rawResp), evalCtx)
	if parseErr != nil || dec.Status == governance.DecisionRejected || dec.Status == governance.DecisionQuotaExceeded {
		s.auditCIFailureAIBlock(ctx, ciAuditBlock{projectID: ev.in.projectID, actionType: dec.AuditEvent, reason: dec.Reason})
		return
	}
	// GF-07: strictly pin task_id to the failing PR's task (NEVER fall back to snap.tasks[0].ID).
	if parsed.TaskID != ev.in.taskID {
		s.auditCIFailureAIBlock(ctx, ciAuditBlock{projectID: ev.in.projectID, actionType: "SECURITY_POLICY_VIOLATION", reason: "CI_FAILURE draft_risk task_id mismatch"})
		return
	}
	if msg := validateActionModeAndOwnership("draft_risk", parsed, ev.snap); msg != "" {
		s.auditCIFailureAIBlock(ctx, ciAuditBlock{projectID: ev.in.projectID, actionType: "SECURITY_POLICY_VIOLATION", reason: msg})
		return
	}
	_, _ = s.persistAIDraftRisk(ctx, aiPersistInput{snap: ev.snap, actorID: "github-webhook", mode: "draft_risk", parsed: parsed, decision: dec, evalCtx: evalCtx})
}

type ciAuditBlock struct {
	projectID  string
	actionType string
	reason     string
}

func (s *Server) auditCIFailureAIBlock(ctx context.Context, blk ciAuditBlock) {
	action := strings.TrimSpace(blk.actionType)
	if action == "" {
		action = "SECURITY_POLICY_VIOLATION"
	}
	meta := marshalCanonicalMeta(map[string]string{"source": "ci_failure_ai", "reason": domain.TruncateCodepoints(blk.reason, 200)})
	_, _ = s.appendAuditEvent(ctx, auditEventInput{projectID: blk.projectID, actorID: "github-webhook", actionType: action, payloadCanonical: meta})
}
