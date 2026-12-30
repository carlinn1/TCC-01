package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

var errGitHubTokenUnauthorized = errors.New("github oauth token unauthorized")

type githubProfile struct {
	ID        string
	Login     string
	Name      string
	RawName   string
	AvatarURL string
}

func (s *Server) resolveGitHubStartMode(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	mode := r.URL.Query().Get("mode")
	if mode == "" {
		mode = "login"
	}
	if mode != "login" && mode != "connect" {
		writeErr(w, http.StatusBadRequest, "invalid oauth mode")
		return "", "", false
	}
	if mode != "connect" {
		return mode, "", true
	}
	claims, ok := s.optionalBearerClaims(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required to connect github")
		return "", "", false
	}
	return mode, claims.Sub, true
}

func (s *Server) handleOAuthGitHubStart(w http.ResponseWriter, r *http.Request) {
	if s.oauth.GitHubClientID == "" || s.oauth.GitHubClientSecret == "" {
		writeErr(w, http.StatusServiceUnavailable, "github oauth is not configured")
		return
	}
	mode, userID, ok := s.resolveGitHubStartMode(w, r)
	if !ok {
		return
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
		"client_id": {s.oauth.GitHubClientID}, "redirect_uri": {s.oauth.AppBaseURL + "/auth/github/callback"},
		"scope": {scope}, "state": {state},
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"auth_url": strings.TrimRight(s.oauth.GitHubAuthBaseURL, "/") + "/login/oauth/authorize?" + q.Encode(),
		"state":    state,
	})
}

func (s *Server) verifyGitHubExchangeState(w http.ResponseWriter, r *http.Request) (oauthExchangeReq, oauthStatePayload, bool) {
	var req oauthExchangeReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil || strings.TrimSpace(req.Code) == "" || strings.TrimSpace(req.State) == "" {
		writeErr(w, http.StatusBadRequest, "code and state are required")
		return req, oauthStatePayload{}, false
	}
	st, err := s.verifyOAuthState(req.State, "github")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return req, st, false
	}
	if st.Mode != "connect" {
		return req, st, true
	}
	claims, ok := s.optionalBearerClaims(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required to complete github connection")
		return req, st, false
	}
	if claims.Sub != st.UserID {
		writeErr(w, http.StatusForbidden, "oauth state does not match authenticated user")
		return req, st, false
	}
	return req, st, true
}

func (s *Server) handleOAuthGitHubExchange(w http.ResponseWriter, r *http.Request) {
	if s.oauth.GitHubClientID == "" || s.oauth.GitHubClientSecret == "" {
		writeErr(w, http.StatusServiceUnavailable, "github oauth is not configured")
		return
	}
	req, st, ok := s.verifyGitHubExchangeState(w, r)
	if !ok {
		return
	}
	accessToken, ghUser, tokenEnc, ok := s.fetchGitHubOAuthBundle(w, r.Context(), req.Code)
	if !ok {
		return
	}
	if st.Mode == "connect" {
		s.finishGitHubConnect(w, r.Context(), ghConnectInput{userID: st.UserID, ghUser: ghUser, tokenEnc: tokenEnc})
		return
	}
	s.finishGitHubLogin(w, r.Context(), ghLoginInput{accessToken: accessToken, ghUser: ghUser, tokenEnc: tokenEnc})
}

func (s *Server) fetchGitHubOAuthBundle(w http.ResponseWriter, ctx context.Context, code string) (string, githubProfile, string, bool) {
	accessToken, err := s.exchangeGitHubCode(ctx, code)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "failed to exchange github code")
		return "", githubProfile{}, "", false
	}
	ghUser, err := s.fetchGitHubProfile(ctx, accessToken)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "failed to fetch github profile")
		return "", githubProfile{}, "", false
	}
	tokenEnc, err := s.sealer.Encrypt(accessToken)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to encrypt github token")
		return "", githubProfile{}, "", false
	}
	return accessToken, ghUser, tokenEnc, true
}

type ghConnectInput struct {
	userID   string
	ghUser   githubProfile
	tokenEnc string
}

func (s *Server) finishGitHubConnect(w http.ResponseWriter, ctx context.Context, in ghConnectInput) {
	updated, err := s.users.LinkGitHubAccount(ctx, in.userID, in.ghUser.ID, in.ghUser.Login, in.tokenEnc)
	if errors.Is(err, storage.ErrConflict) {
		writeErr(w, http.StatusConflict, "github account already linked to another user")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to link github account")
		return
	}
	updated = s.backfillDisplayNameIfDefault(ctx, backfillNameInput{user: updated, rawName: in.ghUser.RawName, login: in.ghUser.Login, email: updated.Email})
	updated = s.syncGitHubAvatarIfEmpty(ctx, updated, in.ghUser.AvatarURL)
	s.refreshOwnerIntegrationTokens(ctx, ownerTokenRefresh{userID: in.userID, ghLogin: in.ghUser.Login, tokenEnc: in.tokenEnc})
	writeJSON(w, http.StatusOK, map[string]any{"mode": "connect", "user": updated})
}

type ghLoginInput struct {
	accessToken string
	ghUser      githubProfile
	tokenEnc    string
}

func (s *Server) finishGitHubLogin(w http.ResponseWriter, ctx context.Context, in ghLoginInput) {
	verifiedEmail, err := s.fetchGitHubVerifiedEmail(ctx, in.accessToken)
	if err != nil || verifiedEmail == "" {
		writeErr(w, http.StatusForbidden, "a verified github email is required to sign in")
		return
	}
	user, err := s.upsertGitHubLoginUser(ctx, ghUpsertInput{gh: in.ghUser, email: verifiedEmail, tokenEnc: in.tokenEnc})
	if errors.Is(err, storage.ErrConflict) {
		writeErr(w, http.StatusConflict, "github account conflict")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to complete github login")
		return
	}
	user = s.syncGitHubAvatarIfEmpty(ctx, user, in.ghUser.AvatarURL)
	s.respondWithSession(w, http.StatusOK, user)
}

type ghUpsertInput struct {
	gh       githubProfile
	email    string
	tokenEnc string
}

func (s *Server) upsertGitHubLoginUser(ctx context.Context, in ghUpsertInput) (storage.UserRecord, error) {
	if existing, err := s.users.GetUserByOAuth(ctx, "github", in.gh.ID); err == nil {
		linked, lErr := s.users.LinkGitHubAccount(ctx, existing.ID, in.gh.ID, in.gh.Login, in.tokenEnc)
		if lErr != nil {
			return linked, lErr
		}
		return s.backfillDisplayNameIfDefault(ctx, backfillNameInput{user: linked, rawName: in.gh.RawName, login: in.gh.Login, email: linked.Email}), nil
	}
	if existing, err := s.users.GetUserByEmail(ctx, in.email); err == nil {
		linked, lErr := s.users.LinkGitHubAccount(ctx, existing.ID, in.gh.ID, in.gh.Login, in.tokenEnc)
		if lErr != nil {
			return linked, lErr
		}
		return s.backfillDisplayNameIfDefault(ctx, backfillNameInput{user: linked, rawName: in.gh.RawName, login: in.gh.Login, email: linked.Email}), nil
	}
	return s.users.CreateUser(ctx, storage.UserRecord{
		Name: in.gh.Name, Email: in.email, PasswordHash: oauthOnlyPasswordSentinel, Role: auth.RoleAuditor,
		GitHubUsername: in.gh.Login, GitHubID: in.gh.ID, GitHubTokenEnc: in.tokenEnc, GitHubConnected: true,
	})
}
