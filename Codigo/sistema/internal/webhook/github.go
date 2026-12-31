package webhook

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

// Debouncer collapses bursts of events per projectID and guarantees leak-free shutdown (GF-06, GF-15).
type Debouncer struct {
	window   time.Duration
	onFire   func(ctx context.Context, projectID string)
	rootCtx  context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	timers   map[string]*time.Timer
	wg       sync.WaitGroup
	closed   bool
}

// NewDebouncer creates a reusable per-project debouncer bound to a cancellable root context.
func NewDebouncer(parent context.Context, window time.Duration, onFire func(ctx context.Context, projectID string)) *Debouncer {
	if parent == nil {
		parent = context.Background()
	}
	if window <= 0 {
		window = DefaultDebounceWindow
	}
	rootCtx, cancel := context.WithCancel(parent)
	return &Debouncer{
		window:  window,
		onFire:  onFire,
		rootCtx: rootCtx,
		cancel:  cancel,
		timers:  make(map[string]*time.Timer),
	}
}

// Schedule resets the debounce window for projectID unless the debouncer is already closed.
func (d *Debouncer) Schedule(projectID string) {
	if d == nil || d.onFire == nil || projectID == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	if existing, ok := d.timers[projectID]; ok {
		existing.Stop()
	}
	d.timers[projectID] = time.AfterFunc(d.window, func() {
		d.fire(projectID)
	})
}

func (d *Debouncer) fire(projectID string) {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	delete(d.timers, projectID)
	d.wg.Add(1)
	d.mu.Unlock()
	defer d.wg.Done()
	d.onFire(d.rootCtx, projectID)
}

// Stop stops pending timers, cancels rootCtx BEFORE waiting, and drains active callbacks (GF-15).
func (d *Debouncer) Stop() {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.closed = true
	for k, timer := range d.timers {
		timer.Stop()
		delete(d.timers, k)
	}
	d.mu.Unlock()
	d.cancel()
	d.wg.Wait()
}

// Handler validates HMAC-SHA256, enforces delivery_id idempotency, and debounces recalculations.
type Handler struct {
	secret         []byte
	debounceWindow time.Duration
	sink           EventSink
	debouncer      *Debouncer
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
	var db *Debouncer
	if cfg.OnRecalc != nil {
		fn := cfg.OnRecalc
		db = NewDebouncer(context.Background(), window, func(_ context.Context, projectID string) {
			fn(projectID)
		})
	}
	return &Handler{
		secret:         []byte(cfg.Secret),
		debounceWindow: window,
		sink:           cfg.Sink,
		debouncer:      db,
	}, nil
}

// Close stops all pending debounce timers and drains in-flight callbacks cleanly (GF-04, GF-06).
func (h *Handler) Close() {
	h.debouncer.Stop()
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
	h.debouncer.Schedule(projectID)
}
