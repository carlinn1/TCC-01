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
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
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
	expectedSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(parts[1]), []byte(expectedSig)) {
		return payload, errors.New("invalid oauth state signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return payload, errors.New("invalid oauth state encoding")
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return payload, errors.New("invalid oauth state payload")
	}
	if payload.Provider != expectedProvider {
		return payload, errors.New("oauth state provider mismatch")
	}
	if payload.Exp < time.Now().Unix() {
		return payload, errors.New("oauth state expired")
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

func (s *Server) handleOAuthGitHubStart(w http.ResponseWriter, r *http.Request) {
	if s.oauth.GitHubClientID == "" || s.oauth.GitHubClientSecret == "" {
		writeErr(w, http.StatusServiceUnavailable, "github oauth is not configured")
		return
	}
	mode := r.URL.Query().Get("mode")
	if mode == "" {
		mode = "login"
	}
	if mode != "login" && mode != "connect" {
		writeErr(w, http.StatusBadRequest, "invalid oauth mode")
		return
	}
	var userID string
	if mode == "connect" {
		claims, ok := s.optionalBearerClaims(r)
		if !ok {
			writeErr(w, http.StatusUnauthorized, "authentication required to connect github")
			return
		}
		userID = claims.Sub
	}
	state, err := s.signOAuthState(oauthStatePayload{
		Provider: "github", Mode: mode, UserID: userID, Nonce: randomOAuthNonce(), Exp: time.Now().Add(oauthStateTTL).Unix(),
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to sign oauth state")
		return
	}
	// GF-03a: least privilege — request write `project` scope only in mode=connect.
	scope := "read:user user:email repo"
	if mode == "connect" {
		scope = "read:user user:email repo project"
	}
	q := url.Values{
		"client_id":    {s.oauth.GitHubClientID},
		"redirect_uri": {s.oauth.AppBaseURL + "/auth/github/callback"},
		"scope":        {scope},
		"state":        {state},
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"auth_url": strings.TrimRight(s.oauth.GitHubAuthBaseURL, "/") + "/login/oauth/authorize?" + q.Encode(),
		"state":    state,
	})
}

func (s *Server) handleOAuthGoogleStart(w http.ResponseWriter, r *http.Request) {
	if s.oauth.GoogleClientID == "" || s.oauth.GoogleClientSecret == "" {
		writeErr(w, http.StatusServiceUnavailable, "google oauth is not configured")
		return
	}
	state, err := s.signOAuthState(oauthStatePayload{
		Provider: "google", Mode: "login", Nonce: randomOAuthNonce(), Exp: time.Now().Add(oauthStateTTL).Unix(),
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to sign oauth state")
		return
	}
	q := url.Values{
		"client_id":     {s.oauth.GoogleClientID},
		"redirect_uri":  {s.oauth.AppBaseURL + "/auth/google/callback"},
		"response_type": {"code"},
		"scope":         {"openid email profile"},
		"state":         {state},
		"prompt":        {"select_account"},
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"auth_url": s.oauth.GoogleAuthURL + "?" + q.Encode(),
		"state":    state,
	})
}

type oauthExchangeReq struct {
	Code  string `json:"code"`
	State string `json:"state"`
}

func (s *Server) handleOAuthGitHubExchange(w http.ResponseWriter, r *http.Request) {
	if s.oauth.GitHubClientID == "" || s.oauth.GitHubClientSecret == "" {
		writeErr(w, http.StatusServiceUnavailable, "github oauth is not configured")
		return
	}
	var req oauthExchangeReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil || strings.TrimSpace(req.Code) == "" || strings.TrimSpace(req.State) == "" {
		writeErr(w, http.StatusBadRequest, "code and state are required")
		return
	}
	st, err := s.verifyOAuthState(req.State, "github")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if st.Mode == "connect" {
		claims, ok := s.optionalBearerClaims(r)
		if !ok {
			writeErr(w, http.StatusUnauthorized, "authentication required to complete github connection")
			return
		}
		if claims.Sub != st.UserID {
			writeErr(w, http.StatusForbidden, "oauth state does not match authenticated user")
			return
		}
	}
	accessToken, err := s.exchangeGitHubCode(r.Context(), req.Code)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "failed to exchange github code")
		return
	}
	ghUser, err := s.fetchGitHubProfile(r.Context(), accessToken)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "failed to fetch github profile")
		return
	}
	tokenEnc, err := s.sealer.Encrypt(accessToken)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to encrypt github token")
		return
	}
	if st.Mode == "connect" {
		updated, err := s.users.LinkGitHubAccount(r.Context(), st.UserID, ghUser.ID, ghUser.Login, tokenEnc)
		if errors.Is(err, storage.ErrConflict) {
			writeErr(w, http.StatusConflict, "github account already linked to another user")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to link github account")
			return
		}
		updated = s.backfillDisplayNameIfDefault(r.Context(), updated, ghUser.RawName, ghUser.Login, updated.Email)
		updated = s.syncGitHubAvatarIfEmpty(r.Context(), updated, ghUser.AvatarURL)
		s.refreshOwnerIntegrationTokens(r.Context(), st.UserID, ghUser.Login, tokenEnc)
		writeJSON(w, http.StatusOK, map[string]any{"mode": "connect", "user": updated})
		return
	}
	verifiedEmail, err := s.fetchGitHubVerifiedEmail(r.Context(), accessToken)
	if err != nil || verifiedEmail == "" {
		writeErr(w, http.StatusForbidden, "a verified github email is required to sign in")
		return
	}
	user, err := s.upsertGitHubLoginUser(r.Context(), ghUser, verifiedEmail, tokenEnc)
	if errors.Is(err, storage.ErrConflict) {
		writeErr(w, http.StatusConflict, "github account conflict")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to complete github login")
		return
	}
	user = s.syncGitHubAvatarIfEmpty(r.Context(), user, ghUser.AvatarURL)
	s.respondWithSession(w, http.StatusOK, user)
}

func (s *Server) handleOAuthGoogleExchange(w http.ResponseWriter, r *http.Request) {
	if s.oauth.GoogleClientID == "" || s.oauth.GoogleClientSecret == "" {
		writeErr(w, http.StatusServiceUnavailable, "google oauth is not configured")
		return
	}
	var req oauthExchangeReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil || strings.TrimSpace(req.Code) == "" || strings.TrimSpace(req.State) == "" {
		writeErr(w, http.StatusBadRequest, "code and state are required")
		return
	}
	if _, err := s.verifyOAuthState(req.State, "google"); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	accessToken, err := s.exchangeGoogleCode(r.Context(), req.Code)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "failed to exchange google code")
		return
	}
	gUser, err := s.fetchGoogleUserInfo(r.Context(), accessToken)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "failed to fetch google profile")
		return
	}
	if !gUser.EmailVerified || strings.TrimSpace(gUser.Email) == "" {
		writeErr(w, http.StatusForbidden, "a verified google email is required")
		return
	}
	email, err := auth.NormalizeEmail(gUser.Email)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid google email")
		return
	}
	user, err := s.upsertGoogleLoginUser(r.Context(), gUser, email)
	if errors.Is(err, storage.ErrConflict) {
		writeErr(w, http.StatusConflict, "google account conflict")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to complete google login")
		return
	}
	s.respondWithSession(w, http.StatusOK, user)
}

var errGitHubTokenUnauthorized = errors.New("github oauth token unauthorized")

type githubProfile struct {
	ID        string
	Login     string
	Name      string
	RawName   string
	AvatarURL string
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
	if em != "" {
		if cur == em {
			return true
		}
		if idx := strings.IndexByte(em, '@'); idx > 0 && cur == em[:idx] {
			return true
		}
	}
	return false
}

func (s *Server) backfillDisplayNameIfDefault(ctx context.Context, user storage.UserRecord, rawName, login, email string) storage.UserRecord {
	clean := auth.SanitizeDisplayName(rawName, 120)
	if clean == "" || strings.EqualFold(clean, login) || strings.EqualFold(clean, email) {
		return user
	}
	if !shouldBackfillDisplayName(user.Name, login, email) {
		return user
	}
	updated, err := s.users.UpdateUserProfile(ctx, storage.ProfileUpdate{
		UserID: user.ID, Name: clean, AvatarDataURL: nil, GitHubUsername: user.GitHubUsername,
	})
	if err != nil {
		return user
	}
	return updated
}

func (s *Server) exchangeGitHubCode(ctx context.Context, code string) (string, error) {
	form := url.Values{
		"client_id":     {s.oauth.GitHubClientID},
		"client_secret": {s.oauth.GitHubClientSecret},
		"code":          {code},
		"redirect_uri":  {s.oauth.AppBaseURL + "/auth/github/callback"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(s.oauth.GitHubAuthBaseURL, "/")+"/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := s.oauthHTTPClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("github token status %d", resp.StatusCode)
	}
	var out struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxOAuthRespBytes)).Decode(&out); err != nil {
		return "", err
	}
	if out.AccessToken == "" {
		return "", errors.New("empty github access token")
	}
	return out.AccessToken, nil
}

func (s *Server) fetchGitHubProfile(ctx context.Context, accessToken string) (githubProfile, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(s.oauth.GitHubAPIBaseURL, "/")+"/user", nil)
	if err != nil {
		return githubProfile{}, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "gdg-tcc2-core-pm")
	resp, err := s.oauthHTTPClient().Do(req)
	if err != nil {
		return githubProfile{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return githubProfile{}, errGitHubTokenUnauthorized
	}
	if resp.StatusCode != http.StatusOK {
		return githubProfile{}, fmt.Errorf("github user status %d", resp.StatusCode)
	}
	var raw struct {
		ID        int64  `json:"id"`
		Login     string `json:"login"`
		Name      string `json:"name"`
		AvatarURL string `json:"avatar_url"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxOAuthRespBytes)).Decode(&raw); err != nil {
		return githubProfile{}, err
	}
	if raw.ID == 0 || strings.TrimSpace(raw.Login) == "" {
		return githubProfile{}, errors.New("incomplete github profile")
	}
	rawName := auth.SanitizeDisplayName(raw.Name, 120)
	name := rawName
	if name == "" {
		name = raw.Login
	}
	return githubProfile{ID: strconv.FormatInt(raw.ID, 10), Login: raw.Login, Name: name, RawName: rawName, AvatarURL: strings.TrimSpace(raw.AvatarURL)}, nil
}

func (s *Server) syncGitHubAvatarIfEmpty(ctx context.Context, user storage.UserRecord, avatarURL string) storage.UserRecord {
	if strings.TrimSpace(user.AvatarDataURL) != "" || strings.TrimSpace(avatarURL) == "" {
		return user
	}
	dataURL, err := s.fetchGitHubAvatarDataURL(ctx, avatarURL)
	if err != nil || dataURL == "" {
		return user
	}
	updated, err := s.users.UpdateUserProfile(ctx, storage.ProfileUpdate{
		UserID:         user.ID,
		Name:           user.Name,
		AvatarDataURL:  &dataURL,
		GitHubUsername: user.GitHubUsername,
	})
	if err != nil {
		return user
	}
	return updated
}

func (s *Server) fetchGitHubAvatarDataURL(ctx context.Context, rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Hostname() != "avatars.githubusercontent.com" {
		return "", errors.New("untrusted github avatar host")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "gdg-tcc2-core-pm")
	resp, err := s.oauthHTTPClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("github avatar status %d", resp.StatusCode)
	}
	const maxBytes = 1 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil || len(body) == 0 || len(body) > maxBytes {
		return "", errors.New("invalid github avatar size")
	}
	mime := http.DetectContentType(body)
	if mime != "image/png" && mime != "image/jpeg" && mime != "image/webp" {
		return "", errors.New("unsupported github avatar mime")
	}
	dataURL := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(body)
	if err := auth.ValidateAvatarDataURL(dataURL); err != nil {
		return "", err
	}
	return dataURL, nil
}

func (s *Server) fetchGitHubVerifiedEmail(ctx context.Context, accessToken string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(s.oauth.GitHubAPIBaseURL, "/")+"/user/emails", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "gdg-tcc2-core-pm")
	resp, err := s.oauthHTTPClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("github emails status %d", resp.StatusCode)
	}
	var emails []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxOAuthRespBytes)).Decode(&emails); err != nil {
		return "", err
	}
	fallback := ""
	for _, e := range emails {
		if !e.Verified {
			continue
		}
		norm, err := auth.NormalizeEmail(e.Email)
		if err != nil {
			continue
		}
		if e.Primary {
			return norm, nil
		}
		if fallback == "" {
			fallback = norm
		}
	}
	return fallback, nil
}

func (s *Server) upsertGitHubLoginUser(ctx context.Context, gh githubProfile, email, tokenEnc string) (storage.UserRecord, error) {
	if existing, err := s.users.GetUserByOAuth(ctx, "github", gh.ID); err == nil {
		linked, lErr := s.users.LinkGitHubAccount(ctx, existing.ID, gh.ID, gh.Login, tokenEnc)
		if lErr != nil {
			return linked, lErr
		}
		return s.backfillDisplayNameIfDefault(ctx, linked, gh.RawName, gh.Login, linked.Email), nil
	}
	if existing, err := s.users.GetUserByEmail(ctx, email); err == nil {
		linked, lErr := s.users.LinkGitHubAccount(ctx, existing.ID, gh.ID, gh.Login, tokenEnc)
		if lErr != nil {
			return linked, lErr
		}
		return s.backfillDisplayNameIfDefault(ctx, linked, gh.RawName, gh.Login, linked.Email), nil
	}
	return s.users.CreateUser(ctx, storage.UserRecord{
		Name:            gh.Name,
		Email:           email,
		PasswordHash:    oauthOnlyPasswordSentinel,
		Role:            auth.RoleAuditor,
		GitHubUsername:  gh.Login,
		GitHubID:        gh.ID,
		GitHubTokenEnc:  tokenEnc,
		GitHubConnected: true,
	})
}

type googleProfile struct {
	Sub           string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	RawName       string `json:"-"`
}

func (s *Server) exchangeGoogleCode(ctx context.Context, code string) (string, error) {
	form := url.Values{
		"client_id":     {s.oauth.GoogleClientID},
		"client_secret": {s.oauth.GoogleClientSecret},
		"code":          {code},
		"redirect_uri":  {s.oauth.AppBaseURL + "/auth/google/callback"},
		"grant_type":    {"authorization_code"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.oauth.GoogleTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.oauthHTTPClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("google token status %d", resp.StatusCode)
	}
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxOAuthRespBytes)).Decode(&out); err != nil {
		return "", err
	}
	if out.AccessToken == "" {
		return "", errors.New("empty google access token")
	}
	return out.AccessToken, nil
}

func (s *Server) fetchGoogleUserInfo(ctx context.Context, accessToken string) (googleProfile, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.oauth.GoogleUserInfoURL, nil)
	if err != nil {
		return googleProfile{}, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := s.oauthHTTPClient().Do(req)
	if err != nil {
		return googleProfile{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return googleProfile{}, fmt.Errorf("google userinfo status %d", resp.StatusCode)
	}
	var p googleProfile
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxOAuthRespBytes)).Decode(&p); err != nil {
		return googleProfile{}, err
	}
	if strings.TrimSpace(p.Sub) == "" {
		return googleProfile{}, errors.New("missing google sub")
	}
	p.RawName = auth.SanitizeDisplayName(p.Name, 120)
	if p.RawName == "" {
		p.Name = p.Email
	} else {
		p.Name = p.RawName
	}
	return p, nil
}

func (s *Server) upsertGoogleLoginUser(ctx context.Context, g googleProfile, email string) (storage.UserRecord, error) {
	if existing, err := s.users.GetUserByOAuth(ctx, "google", g.Sub); err == nil {
		return s.backfillDisplayNameIfDefault(ctx, existing, g.RawName, existing.GitHubUsername, existing.Email), nil
	}
	if existing, err := s.users.GetUserByEmail(ctx, email); err == nil {
		linked, lErr := s.users.LinkGoogleAccount(ctx, existing.ID, g.Sub)
		if lErr != nil {
			return linked, lErr
		}
		return s.backfillDisplayNameIfDefault(ctx, linked, g.RawName, linked.GitHubUsername, linked.Email), nil
	}
	return s.users.CreateUser(ctx, storage.UserRecord{
		Name:         g.Name,
		Email:        email,
		PasswordHash: oauthOnlyPasswordSentinel,
		Role:         auth.RoleAuditor,
		GoogleSub:    g.Sub,
	})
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
