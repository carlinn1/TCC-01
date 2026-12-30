package api

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/crypto"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

const (
	oauthOnlyPasswordSentinel = "!oauth-only"
	maxOAuthRespBytes         = 1 << 20
	oauthStateTTL             = 10 * time.Minute
)

// OAuthConfig holds OAuth 2.0 client credentials and injectable endpoints for TDD (GF-06).
type OAuthConfig struct {
	AppBaseURL         string
	GitHubClientID     string
	GitHubClientSecret string
	GitHubAuthBaseURL  string // default https://github.com
	GitHubAPIBaseURL   string // default https://api.github.com
	GoogleClientID     string
	GoogleClientSecret string
	GoogleAuthURL      string // default https://accounts.google.com/o/oauth2/v2/auth
	GoogleTokenURL     string // default https://oauth2.googleapis.com/token
	GoogleUserInfoURL  string // default https://openidconnect.googleapis.com/v1/userinfo
	StateSecret        string
	HTTPClient         *http.Client
}

// OAuthConfigFromEnv builds OAuthConfig strictly from process env vars (GF-06).
func OAuthConfigFromEnv() OAuthConfig {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("APP_BASE_URL")), "/")
	if base == "" {
		base = strings.TrimRight(strings.TrimSpace(os.Getenv("CORS_ORIGIN")), "/")
	}
	if base == "" {
		base = "http://localhost:3000"
	}
	stateSecret := strings.TrimSpace(os.Getenv("JWT_SECRET"))
	if stateSecret == "" {
		stateSecret = "dev-local-jwt-secret-change-in-prod-32bytes"
	}
	return OAuthConfig{
		AppBaseURL:         base,
		GitHubClientID:     strings.TrimSpace(os.Getenv("GITHUB_CLIENT_ID")),
		GitHubClientSecret: strings.TrimSpace(os.Getenv("GITHUB_CLIENT_SECRET")),
		GitHubAuthBaseURL:  "https://github.com",
		GitHubAPIBaseURL:   "https://api.github.com",
		GoogleClientID:     strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_ID")),
		GoogleClientSecret: strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_SECRET")),
		GoogleAuthURL:      "https://accounts.google.com/o/oauth2/v2/auth",
		GoogleTokenURL:     "https://oauth2.googleapis.com/token",
		GoogleUserInfoURL:  "https://openidconnect.googleapis.com/v1/userinfo",
		StateSecret:        stateSecret,
		HTTPClient:         &http.Client{Timeout: 10 * time.Second},
	}
}

type oauthStatePayload struct {
	Provider string `json:"p"`
	Mode     string `json:"m"`
	UserID   string `json:"u,omitempty"`
	Nonce    string `json:"n"`
	Exp      int64  `json:"e"`
}

type oauthExchangeReq struct {
	Code  string `json:"code"`
	State string `json:"state"`
}

type oauthNonceTracker struct {
	mu   sync.Mutex
	used map[string]int64
}

func newOAuthNonceTracker() *oauthNonceTracker {
	return &oauthNonceTracker{used: make(map[string]int64)}
}

func (t *oauthNonceTracker) consume(nonce string, exp int64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now().Unix()
	for k, v := range t.used {
		if v < now {
			delete(t.used, k)
		}
	}
	if _, exists := t.used[nonce]; exists {
		return false
	}
	t.used[nonce] = exp
	return true
}

func (s *Server) signOAuthState(p oauthStatePayload) (string, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	b64 := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, []byte(s.oauth.StateSecret))
	_, _ = mac.Write([]byte(b64))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return b64 + "." + sig, nil
}

func (s *Server) verifyOAuthState(token, expectedProvider string) (oauthStatePayload, error) {
	var payload oauthStatePayload
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return payload, errors.New("malformed oauth state")
	}
	mac := hmac.New(sha256.New, []byte(s.oauth.StateSecret))
	_, _ = mac.Write([]byte(parts[0]))
	if !hmac.Equal([]byte(parts[1]), []byte(base64.RawURLEncoding.EncodeToString(mac.Sum(nil)))) {
		return payload, errors.New("invalid oauth state signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return payload, errors.New("invalid oauth state encoding")
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return payload, errors.New("invalid oauth state payload")
	}
	if payload.Provider != expectedProvider || payload.Exp < time.Now().Unix() {
		return payload, errors.New("oauth state invalid or expired")
	}
	if payload.Nonce == "" || !s.oauthNonces.consume(payload.Nonce, payload.Exp) {
		return payload, errors.New("oauth state already used")
	}
	return payload, nil
}

func randomOAuthNonce() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) optionalBearerClaims(r *http.Request) (auth.Claims, bool) {
	hdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(hdr, "Bearer ") {
		return auth.Claims{}, false
	}
	claims, err := s.verifier.ParseAndValidate(strings.TrimPrefix(hdr, "Bearer "))
	if err != nil {
		return auth.Claims{}, false
	}
	return claims, true
}

type backfillNameInput struct {
	user    storage.UserRecord
	rawName string
	login   string
	email   string
}

func shouldBackfillDisplayName(currentName, login, email string) bool {
	cur := strings.ToLower(strings.TrimSpace(currentName))
	if cur == "" {
		return true
	}
	lg := strings.ToLower(strings.TrimSpace(login))
	if lg != "" && (cur == lg || cur == "@"+lg) {
		return true
	}
	em := strings.ToLower(strings.TrimSpace(email))
	if em == "" {
		return false
	}
	idx := strings.IndexByte(em, '@')
	return cur == em || (idx > 0 && cur == em[:idx])
}

func (s *Server) backfillDisplayNameIfDefault(ctx context.Context, in backfillNameInput) storage.UserRecord {
	clean := auth.SanitizeDisplayName(in.rawName, 120)
	if clean == "" || strings.EqualFold(clean, in.login) || strings.EqualFold(clean, in.email) {
		return in.user
	}
	if !shouldBackfillDisplayName(in.user.Name, in.login, in.email) {
		return in.user
	}
	updated, err := s.users.UpdateUserProfile(ctx, storage.ProfileUpdate{
		UserID: in.user.ID, Name: clean, AvatarDataURL: nil, GitHubUsername: in.user.GitHubUsername,
	})
	if err != nil {
		return in.user
	}
	return updated
}

func (s *Server) oauthHTTPClient() *http.Client {
	if s.oauth.HTTPClient != nil {
		return s.oauth.HTTPClient
	}
	return &http.Client{Timeout: 10 * time.Second}
}

func resolveSealer() *crypto.Sealer {
	key := strings.TrimSpace(os.Getenv("SECRETS_ENCRYPTION_KEY"))
	if len(key) == 32 {
		if s, err := crypto.NewSealer([]byte(key)); err == nil {
			return s
		}
	}
	return defaultDevSealer()
}
