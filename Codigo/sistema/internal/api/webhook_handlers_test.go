package api

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func signWebhookPayload(secret string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(payload)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestGitHubWebhookHMACVerificationAndIdempotency(t *testing.T) {
	srv, _, _ := setupTestServer(t)

	reg := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"Mgr","email":"wh@unb.br","password":"password123"}`})
	var sess struct{ Token string `json:"token"` }
	_ = json.Unmarshal(reg.Body.Bytes(), &sess)
	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", sess.Token, `{"id":"p-wh","name":"WH Proj","target_days":20}`})
	doJSON(srv, jsonReq{http.MethodPut, "/api/v1/projects/p-wh/github", sess.Token, `{"repo_owner":"carlinn1","repo_name":"TCC-01","webhook_secret":"whsec_test_123"}`})

	payload := []byte(`{"action":"opened"}`)

	// Invalid signature -> 401 (GF-01)
	badReq := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/github/p-wh", bytes.NewReader(payload))
	badReq.Header.Set("X-GitHub-Delivery", "deliv-1")
	badReq.Header.Set("X-GitHub-Event", "pull_request")
	badReq.Header.Set("X-Hub-Signature-256", "sha256=deadbeef")
	badRec := httptest.NewRecorder()
	srv.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on invalid hmac, got %d", badRec.Code)
	}

	// Valid signature -> 202 Accepted
	goodSig := signWebhookPayload("whsec_test_123", payload)
	okReq := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/github/p-wh", bytes.NewReader(payload))
	okReq.Header.Set("X-GitHub-Delivery", "deliv-1")
	okReq.Header.Set("X-GitHub-Event", "pull_request")
	okReq.Header.Set("X-Hub-Signature-256", goodSig)
	okRec := httptest.NewRecorder()
	srv.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 on valid hmac, got %d: %s", okRec.Code, okRec.Body.String())
	}

	// Duplicate delivery_id -> 200 idempotent
	dupReq := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/github/p-wh", bytes.NewReader(payload))
	dupReq.Header.Set("X-GitHub-Delivery", "deliv-1")
	dupReq.Header.Set("X-GitHub-Event", "pull_request")
	dupReq.Header.Set("X-Hub-Signature-256", goodSig)
	dupRec := httptest.NewRecorder()
	srv.ServeHTTP(dupRec, dupReq)
	if dupRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on duplicate delivery_id, got %d", dupRec.Code)
	}
}
