package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

type googleProfile struct {
	Sub           string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	RawName       string `json:"-"`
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

func validateGoogleVerifiedEmail(w http.ResponseWriter, gUser googleProfile) (string, bool) {
	if !gUser.EmailVerified || strings.TrimSpace(gUser.Email) == "" {
		writeErr(w, http.StatusForbidden, "a verified google email is required")
		return "", false
	}
	email, err := auth.NormalizeEmail(gUser.Email)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid google email")
		return "", false
	}
	return email, true
}

func (s *Server) fetchGoogleProfileFromCode(w http.ResponseWriter, r *http.Request) (googleProfile, string, bool) {
	var req oauthExchangeReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil || strings.TrimSpace(req.Code) == "" || strings.TrimSpace(req.State) == "" {
		writeErr(w, http.StatusBadRequest, "code and state are required")
		return googleProfile{}, "", false
	}
	if _, err := s.verifyOAuthState(req.State, "google"); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return googleProfile{}, "", false
	}
	accessToken, err := s.exchangeGoogleCode(r.Context(), req.Code)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "failed to exchange google code")
		return googleProfile{}, "", false
	}
	gUser, err := s.fetchGoogleUserInfo(r.Context(), accessToken)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "failed to fetch google profile")
		return googleProfile{}, "", false
	}
	email, ok := validateGoogleVerifiedEmail(w, gUser)
	return gUser, email, ok
}

func (s *Server) handleOAuthGoogleExchange(w http.ResponseWriter, r *http.Request) {
	if s.oauth.GoogleClientID == "" || s.oauth.GoogleClientSecret == "" {
		writeErr(w, http.StatusServiceUnavailable, "google oauth is not configured")
		return
	}
	gUser, email, ok := s.fetchGoogleProfileFromCode(w, r)
	if !ok {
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
		return s.backfillDisplayNameIfDefault(ctx, backfillNameInput{user: existing, rawName: g.RawName, login: existing.GitHubUsername, email: existing.Email}), nil
	}
	if existing, err := s.users.GetUserByEmail(ctx, email); err == nil {
		linked, lErr := s.users.LinkGoogleAccount(ctx, existing.ID, g.Sub)
		if lErr != nil {
			return linked, lErr
		}
		return s.backfillDisplayNameIfDefault(ctx, backfillNameInput{user: linked, rawName: g.RawName, login: linked.GitHubUsername, email: linked.Email}), nil
	}
	return s.users.CreateUser(ctx, storage.UserRecord{
		Name: g.Name, Email: email, PasswordHash: oauthOnlyPasswordSentinel,
		Role: auth.RoleAuditor, GoogleSub: g.Sub,
	})
}
