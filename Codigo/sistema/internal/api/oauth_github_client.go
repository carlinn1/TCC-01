package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

func (s *Server) exchangeGitHubCode(ctx context.Context, code string) (string, error) {
	form := url.Values{
		"client_id": {s.oauth.GitHubClientID}, "client_secret": {s.oauth.GitHubClientSecret},
		"code": {code}, "redirect_uri": {s.oauth.AppBaseURL + "/auth/github/callback"},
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
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxOAuthRespBytes)).Decode(&out); err != nil {
		return "", err
	}
	if out.AccessToken == "" {
		return "", errors.New("empty github access token")
	}
	return out.AccessToken, nil
}

func decodeGitHubProfile(body io.Reader) (githubProfile, error) {
	var raw struct {
		ID        int64  `json:"id"`
		Login     string `json:"login"`
		Name      string `json:"name"`
		AvatarURL string `json:"avatar_url"`
	}
	if err := json.NewDecoder(io.LimitReader(body, maxOAuthRespBytes)).Decode(&raw); err != nil {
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
	return decodeGitHubProfile(resp.Body)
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
		UserID: user.ID, Name: user.Name, AvatarDataURL: &dataURL, GitHubUsername: user.GitHubUsername,
	})
	if err != nil {
		return user
	}
	return updated
}

func validateAndEncodeAvatar(body []byte) (string, error) {
	if len(body) == 0 || len(body) > 1<<20 {
		return "", errors.New("invalid github avatar size")
	}
	mime := http.DetectContentType(body)
	if mime != "image/png" && mime != "image/jpeg" && mime != "image/webp" {
		return "", errors.New("unsupported github avatar mime")
	}
	dataURL := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(body)
	return dataURL, auth.ValidateAvatarDataURL(dataURL)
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
	body, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil {
		return "", err
	}
	return validateAndEncodeAvatar(body)
}

type ghEmailItem struct {
	Email    string `json:"email"`
	Primary  bool   `json:"primary"`
	Verified bool   `json:"verified"`
}

func pickVerifiedGitHubEmail(emails []ghEmailItem) string {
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
			return norm
		}
		if fallback == "" {
			fallback = norm
		}
	}
	return fallback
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
	var emails []ghEmailItem
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxOAuthRespBytes)).Decode(&emails); err != nil {
		return "", err
	}
	return pickVerifiedGitHubEmail(emails), nil
}
