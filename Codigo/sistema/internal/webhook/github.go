package webhook

import (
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

	"github.com/carlinn1/tcc-sistema/internal/domain"
)

const (
	// MaxWebhookBodyBytes caps webhook payload size at 1 MiB (TM-05 / GF-02).
	MaxWebhookBodyBytes = 1 << 20
	// DefaultDebounceWindow is the 30-second debounce window (RF04 / RNF05).
	DefaultDebounceWindow = 30 * time.Second
)

// ApplyEventCommand groups parameters for EventSink.ApplyEvent (R15).
type ApplyEventCommand struct {
	ProjectID   string
	ExternalKey string
	Event       domain.GitEventInput
	Meta        map[string]any
}

// EventSink abstracts persistence of minimized events and state transitions.
type EventSink interface {
	RecordDeliveryIfNew(deliveryID string) bool
	ApplyEvent(cmd ApplyEventCommand) (int64, error)
}

// Config configures the GitHub webhook handler.
type Config struct {
	Secret         string
	DebounceWindow time.Duration
	Sink           EventSink
	OnRecalc       func(projectID string)
}

// Handler validates HMAC-SHA256, enforces delivery_id idempotency, and debounces recalculations.
type Handler struct {
	secret         []byte
	debounceWindow time.Duration
	sink           EventSink
	onRecalc       func(projectID string)

	mu     sync.Mutex
	timers map[string]*time.Timer
	closed bool
}

// NewHandler creates a fail-closed GitHub webhook handler (GF-02, GF-04).
func NewHandler(cfg Config) (*Handler, error) {
	if strings.TrimSpace(cfg.Secret) == "" {
		return nil, errors.New("webhook secret must not be empty")
	}
	if cfg.Sink == nil {
		return nil, errors.New("webhook event sink is required")
	}
	window := cfg.DebounceWindow
	if window <= 0 {
		window = DefaultDebounceWindow
	}
	return &Handler{
		secret:         []byte(cfg.Secret),
		debounceWindow: window,
		sink:           cfg.Sink,
		onRecalc:       cfg.OnRecalc,
		timers:         make(map[string]*time.Timer),
	}, nil
}

// Close stops all pending debounce timers cleanly to prevent goroutine leaks (GF-04).
func (h *Handler) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for k, timer := range h.timers {
		timer.Stop()
		delete(h.timers, k)
	}
}

type githubPayload struct {
	Action      string `json:"action"`
	ProjectID   string `json:"project_id"`
	ExternalKey string `json:"external_key"`
	StateReason string `json:"state_reason"`
	Draft       bool   `json:"draft"`
	Merged      bool   `json:"merged"`
	PendingPR   bool   `json:"has_pending_pr"`
	Checked     int    `json:"checked_count"`
	Total       int    `json:"total_count"`
}

// ServeHTTP handles POST /webhooks/github with HMAC-SHA256, MaxBytesReader, and idempotency.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	payload, deliveryID, eventType, status := h.parseAndVerifyRequest(w, r)
	if status != http.StatusOK {
		http.Error(w, http.StatusText(status), status)
		return
	}
	if !h.sink.RecordDeliveryIfNew(deliveryID) {
		w.WriteHeader(http.StatusOK)
		return
	}
	cmd := buildApplyCommand(payload, eventType)
	if _, err := h.sink.ApplyEvent(cmd); err != nil {
		http.Error(w, "failed to apply event", http.StatusBadRequest)
		return
	}
	h.scheduleRecalc(payload.ProjectID)
	w.WriteHeader(http.StatusAccepted)
}

func (h *Handler) parseAndVerifyRequest(w http.ResponseWriter, r *http.Request) (githubPayload, string, string, int) {
	if r.Method != http.MethodPost {
		return githubPayload{}, "", "", http.StatusMethodNotAllowed
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxWebhookBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return githubPayload{}, "", "", http.StatusRequestEntityTooLarge
	}
	if !h.verifySignature(r.Header.Get("X-Hub-Signature-256"), body) {
		return githubPayload{}, "", "", http.StatusUnauthorized
	}
	deliveryID := strings.TrimSpace(r.Header.Get("X-GitHub-Delivery"))
	eventType := strings.TrimSpace(r.Header.Get("X-GitHub-Event"))
	if deliveryID == "" || eventType == "" {
		return githubPayload{}, "", "", http.StatusBadRequest
	}
	var payload githubPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return githubPayload{}, "", "", http.StatusBadRequest
	}
	return payload, deliveryID, eventType, http.StatusOK
}

func buildApplyCommand(p githubPayload, eventType string) ApplyEventCommand {
	return ApplyEventCommand{
		ProjectID:   p.ProjectID,
		ExternalKey: p.ExternalKey,
		Event: domain.GitEventInput{
			EventType:    eventType,
			Action:       p.Action,
			StateReason:  p.StateReason,
			IsDraft:      p.Draft,
			IsMerged:     p.Merged,
			HasPendingPR: p.PendingPR,
			CheckedCount: p.Checked,
			TotalCount:   p.Total,
			ObservedAt:   time.Now().UTC(),
		},
		// GF-07: minimized PII-free metadata only (never raw payload)
		Meta: map[string]any{
			"event_type": eventType,
			"action":     p.Action,
			"draft":      p.Draft,
			"merged":     p.Merged,
		},
	}
}

func (h *Handler) verifySignature(sigHeader string, body []byte) bool {
	if !strings.HasPrefix(sigHeader, "sha256=") {
		return false
	}
	provided, err := hex.DecodeString(strings.TrimPrefix(sigHeader, "sha256="))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, h.secret)
	mac.Write(body)
	return hmac.Equal(provided, mac.Sum(nil))
}

func (h *Handler) scheduleRecalc(projectID string) {
	if h.onRecalc == nil || projectID == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	if existing, ok := h.timers[projectID]; ok {
		existing.Stop()
	}
	h.timers[projectID] = time.AfterFunc(h.debounceWindow, func() {
		h.onRecalc(projectID)
	})
}
