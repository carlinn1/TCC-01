package auth

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestVerifierRejectsEmptySecretAndAlgNone(t *testing.T) {
	if _, err := NewVerifier(""); err == nil {
		t.Fatal("empty secret must fail closed")
	}
	v, err := NewVerifier("super-secret-key")
	if err != nil {
		t.Fatalf("NewVerifier failed: %v", err)
	}

	// alg: none forgery (GF-01)
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	pay := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"u1","role":"MANAGER","exp":4102444800}`))
	if _, err := v.ParseAndValidate(hdr + "." + pay + "."); err == nil {
		t.Fatal("alg=none token must be rejected")
	}
}

func TestRBACMiddleware401And403(t *testing.T) {
	v, _ := NewVerifier("test-secret-32bytes")
	devToken, err := v.SignHS256(Claims{Sub: "dev1", Role: RoleDeveloper, Exp: time.Now().Add(time.Hour).Unix()})
	if err != nil {
		t.Fatalf("SignHS256 failed: %v", err)
	}
	mgrToken, _ := v.SignHS256(Claims{Sub: "mgr1", Role: RoleManager, Exp: time.Now().Add(time.Hour).Unix()})

	protected := v.RequireRoles(RoleManager)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Missing token -> 401
	rec := httptest.NewRecorder()
	protected.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/cat2", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}

	// Developer on Cat. 2 -> 403 (RNF01)
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/cat2", nil)
	req.Header.Set("Authorization", "Bearer "+devToken)
	protected.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", rec.Code)
	}

	// Manager on Cat. 2 -> 200
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/cat2", nil)
	req.Header.Set("Authorization", "Bearer "+mgrToken)
	protected.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
}
