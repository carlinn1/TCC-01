package webhook

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type memorySink struct {
	mu         sync.Mutex
	deliveries map[string]bool
	applied    int
	lastMeta   map[string]any
}

func (m *memorySink) RecordDeliveryIfNew(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.deliveries[id] {
		return false
	}
	m.deliveries[id] = true
	return true
}

func (m *memorySink) ApplyEvent(cmd ApplyEventCommand) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.applied++
	m.lastMeta = cmd.Meta
	return int64(m.applied), nil
}

func signBody(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestWebhookRejectsInvalidHMACAndOversizedBody(t *testing.T) {
	sink := &memorySink{deliveries: map[string]bool{}}
	if _, err := NewHandler(Config{Secret: "", Sink: sink}); err == nil {
		t.Fatal("empty secret must fail closed")
	}
	h, err := NewHandler(Config{Secret: "wh-secret", DebounceWindow: 20 * time.Millisecond, Sink: sink})
	if err != nil {
		t.Fatalf("NewHandler failed: %v", err)
	}
	defer h.Close()

	// Invalid signature -> 401
	req := httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewBufferString(`{}`))
	req.Header.Set("X-Hub-Signature-256", "sha256=deadbeef")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}

	// Body > 1 MiB -> 413 (GF-02)
	bigBody := bytes.Repeat([]byte("a"), MaxWebhookBodyBytes+10)
	reqBig := httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewReader(bigBody))
	recBig := httptest.NewRecorder()
	h.ServeHTTP(recBig, reqBig)
	if recBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413, got %d", recBig.Code)
	}
}

func TestWebhookConcurrentIdempotencyDebounceAndNoPII(t *testing.T) {
	sink := &memorySink{deliveries: map[string]bool{}}
	var recalcCount atomic.Int32
	h, _ := NewHandler(Config{
		Secret:         "wh-secret",
		DebounceWindow: 30 * time.Millisecond,
		Sink:           sink,
		OnRecalc:       func(_ string) { recalcCount.Add(1) },
	})
	defer h.Close()

	body := []byte(`{"project_id":"p1","external_key":"#10","action":"closed","merged":false,"sender_email":"pii@example.com"}`)
	sig := signBody("wh-secret", body)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewReader(body))
			req.Header.Set("X-Hub-Signature-256", sig)
			req.Header.Set("X-GitHub-Delivery", "dup-delivery-1")
			req.Header.Set("X-GitHub-Event", "pull_request")
			h.ServeHTTP(httptest.NewRecorder(), req)
		}()
	}
	wg.Wait()
	time.Sleep(60 * time.Millisecond)

	if sink.applied != 1 {
		t.Fatalf("expected idempotent single apply, got %d", sink.applied)
	}
	if _, hasPII := sink.lastMeta["sender_email"]; hasPII {
		t.Fatal("PII must never be stored in payload_meta")
	}
	if recalcCount.Load() != 1 {
		t.Fatalf("expected debounced single recalc, got %d", recalcCount.Load())
	}
}
