package api

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

const MaxProfileBodyBytes = 2 << 20 // 2 MiB to accommodate 1 MiB image in Base64 (~1.33 MiB — GF-05)

// UserStore abstracts real PostgreSQL 16 persistence or in-memory test store.
type UserStore interface {
	CreateUser(ctx context.Context, u storage.UserRecord) (storage.UserRecord, error)
	GetUserByEmail(ctx context.Context, email string) (storage.UserRecord, error)
	GetUserByID(ctx context.Context, userID string) (storage.UserRecord, error)
	GetUserByOAuth(ctx context.Context, provider, subject string) (storage.UserRecord, error)
	LinkGitHubAccount(ctx context.Context, userID, githubID, githubLogin, tokenEnc string) (storage.UserRecord, error)
	LinkGoogleAccount(ctx context.Context, userID, googleSub string) (storage.UserRecord, error)
	UpdateUserProfile(ctx context.Context, up storage.ProfileUpdate) (storage.UserRecord, error)
	UpdateUserPassword(ctx context.Context, userID, newHash string) error
	UpsertProjectMember(ctx context.Context, m storage.ProjectMember, invitedBy string) error
	GetMemberRole(ctx context.Context, projectID, userID string) (auth.Role, error)
	ListProjectMembers(ctx context.Context, projectID string) ([]storage.ProjectMember, error)
}

type registerReq struct {
	Name     string `json:"name"`
	Email    string `json:"email"`
	Password string `json:"password"`
}

type loginReq struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type profilePatchReq struct {
	Name            string  `json:"name"`
	AvatarDataURL   *string `json:"avatar_data_url"`
	GitHubUsername  string  `json:"github_username"`
	CurrentPassword string  `json:"current_password"`
	NewPassword     string  `json:"new_password"`
}

type inviteMemberReq struct {
	Email          string    `json:"email"`
	GitHubUsername string    `json:"github_username"`
	Role           auth.Role `json:"role"`
}

func decodeStrictJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req registerReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid registration payload")
		return
	}
	email, err := auth.NormalizeEmail(req.Email)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	name := auth.SanitizeDisplayName(req.Name, 0)
	if utf8.RuneCountInString(name) < 1 || utf8.RuneCountInString(name) > 120 {
		writeErr(w, http.StatusBadRequest, "name must have 1..120 characters")
		return
	}
	// GF-01 (CWE-269): new accounts always start with minimal global role (AUDITOR);
	// project-scoped roles (MANAGER/DEVELOPER/AUDITOR) are granted per project via project_members / GitHub permissions.
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	user, err := s.users.CreateUser(r.Context(), storage.UserRecord{Name: name, Email: email, PasswordHash: hash, Role: auth.RoleAuditor})
	if errors.Is(err, storage.ErrConflict) {
		writeErr(w, http.StatusConflict, "email already registered")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to create user")
		return
	}
	s.respondWithSession(w, http.StatusCreated, user)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid login payload")
		return
	}
	email, err := auth.NormalizeEmail(req.Email)
	if err != nil {
		auth.DummyPasswordCheck(req.Password)
		writeErr(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	user, err := s.users.GetUserByEmail(r.Context(), email)
	if err != nil {
		// GF-02: burn constant bcrypt time on unknown email (CWE-208)
		auth.DummyPasswordCheck(req.Password)
		writeErr(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	if !auth.VerifyPassword(user.PasswordHash, req.Password) {
		writeErr(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	s.respondWithSession(w, http.StatusOK, user)
}

func (s *Server) handleGetMe(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.ClaimsFromContext(r.Context())
	if !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	user, err := s.users.GetUserByID(r.Context(), claims.Sub)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "user not found")
		return
	}
	writeJSON(w, http.StatusOK, user)
}

func (s *Server) handleUpdateMe(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.ClaimsFromContext(r.Context())
	if !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req profilePatchReq
	if err := decodeStrictJSON(w, r, MaxProfileBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid profile payload")
		return
	}
	updated, status, msg := s.applyProfileUpdate(r.Context(), claims.Sub, req)
	if status != http.StatusOK {
		writeErr(w, status, msg)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) applyProfileUpdate(ctx context.Context, userID string, req profilePatchReq) (storage.UserRecord, int, string) {
	existing, err := s.users.GetUserByID(ctx, userID)
	if err != nil {
		return storage.UserRecord{}, http.StatusUnauthorized, "user not found"
	}
	if req.AvatarDataURL != nil {
		if err := auth.ValidateAvatarDataURL(*req.AvatarDataURL); err != nil {
			return storage.UserRecord{}, http.StatusBadRequest, err.Error()
		}
	}
	ghUser, err := auth.ValidateGitHubUsername(req.GitHubUsername)
	if err != nil {
		return storage.UserRecord{}, http.StatusBadRequest, err.Error()
	}
	if req.NewPassword != "" {
		if status, msg := s.rotatePassword(ctx, existing, req.CurrentPassword, req.NewPassword); status != http.StatusOK {
			return storage.UserRecord{}, status, msg
		}
	}
	name := existing.Name
	if req.Name != "" {
		clean := auth.SanitizeDisplayName(req.Name, 0)
		if clean == "" || utf8.RuneCountInString(clean) > 120 {
			return storage.UserRecord{}, http.StatusBadRequest, "name must have 1..120 valid characters"
		}
		name = clean
	}
	updated, err := s.users.UpdateUserProfile(ctx, storage.ProfileUpdate{
		UserID: userID, Name: name, AvatarDataURL: req.AvatarDataURL, GitHubUsername: ghUser,
	})
	if err != nil {
		return storage.UserRecord{}, http.StatusInternalServerError, "failed to update profile"
	}
	return updated, http.StatusOK, ""
}

const syncGitHubNameCooldown = 3 * time.Second

func (s *Server) allowSyncGitHubName(userID string) bool {
	s.syncNameMu.Lock()
	defer s.syncNameMu.Unlock()
	now := time.Now()
	if last, ok := s.syncNameLast[userID]; ok && now.Sub(last) < syncGitHubNameCooldown {
		return false
	}
	s.syncNameLast[userID] = now
	return true
}

func (s *Server) handleSyncGitHubName(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.ClaimsFromContext(r.Context())
	if !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	user, err := s.users.GetUserByID(r.Context(), claims.Sub)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "user not found")
		return
	}
	if !user.GitHubConnected || user.GitHubTokenEnc == "" {
		writeErr(w, http.StatusBadRequest, "conecte sua conta GitHub antes de sincronizar o nome")
		return
	}
	if !s.allowSyncGitHubName(user.ID) {
		writeErr(w, http.StatusTooManyRequests, "aguarde alguns segundos antes de sincronizar o nome novamente")
		return
	}
	token, err := s.sealer.Decrypt(user.GitHubTokenEnc)
	if err != nil || strings.TrimSpace(token) == "" {
		writeErr(w, http.StatusUnauthorized, "sua conexão com o GitHub expirou ou ficou inválida. Reconecte sua conta no Perfil")
		return
	}
	ghUser, err := s.fetchGitHubProfile(r.Context(), token)
	if errors.Is(err, errGitHubTokenUnauthorized) {
		writeErr(w, http.StatusUnauthorized, "sua conexão com o GitHub expirou ou foi revogada. Reconecte sua conta no Perfil")
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, "não foi possível consultar seu perfil no GitHub")
		return
	}
	if ghUser.RawName == "" {
		writeErr(w, http.StatusUnprocessableEntity, "seu perfil público no GitHub não possui um nome configurado")
		return
	}
	updated, err := s.users.UpdateUserProfile(r.Context(), storage.ProfileUpdate{
		UserID: user.ID, Name: ghUser.RawName, AvatarDataURL: nil, GitHubUsername: user.GitHubUsername,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to update profile")
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) rotatePassword(ctx context.Context, user storage.UserRecord, current, next string) (int, string) {
	if !auth.VerifyPassword(user.PasswordHash, current) {
		return http.StatusUnauthorized, "current password is incorrect"
	}
	newHash, err := auth.HashPassword(next)
	if err != nil {
		return http.StatusBadRequest, err.Error()
	}
	if err := s.users.UpdateUserPassword(ctx, user.ID, newHash); err != nil {
		return http.StatusInternalServerError, "failed to update password"
	}
	return http.StatusOK, ""
}

func (s *Server) handleListMembers(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	// GF-01: strict project-scoped authorization (blocks cross-project IDOR)
	if _, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub); err != nil {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	members, err := s.users.ListProjectMembers(r.Context(), projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to list members")
		return
	}
	type memberResp struct {
		storage.ProjectMember
		IsRepoOwner bool `json:"is_repo_owner"`
	}
	cfg, hasGH := s.projectGitHubConfig(r.Context(), projectID)
	out := make([]memberResp, 0, len(members))
	for _, m := range members {
		owner := hasGH && cfg.RepoOwner != "" && m.GitHubUsername != "" && strings.EqualFold(m.GitHubUsername, cfg.RepoOwner)
		out = append(out, memberResp{ProjectMember: m, IsRepoOwner: owner})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleInviteMember(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	// GF-01: only MANAGER of this specific project may invite members
	role, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub)
	if err != nil || role != auth.RoleManager {
		writeErr(w, http.StatusForbidden, "only project MANAGER can invite members")
		return
	}
	var req inviteMemberReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid invite payload")
		return
	}
	if req.Role != auth.RoleManager && req.Role != auth.RoleDeveloper && req.Role != auth.RoleAuditor {
		writeErr(w, http.StatusBadRequest, "invalid role")
		return
	}
	var target storage.UserRecord
	if strings.TrimSpace(req.Email) != "" {
		email, err := auth.NormalizeEmail(req.Email)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		target, err = s.users.GetUserByEmail(r.Context(), email)
		if err != nil {
			writeErr(w, http.StatusNotFound, "user not found")
			return
		}
	} else if strings.TrimSpace(req.GitHubUsername) != "" {
		login, err := auth.ValidateGitHubUsername(req.GitHubUsername)
		if err != nil || login == "" {
			writeErr(w, http.StatusBadRequest, "invalid github_username")
			return
		}
		// Prefer existing member linked to this GitHub login, else lookup/pre-provision noreply user.
		var found bool
		if members, err := s.users.ListProjectMembers(r.Context(), projectID); err == nil {
			for _, m := range members {
				if strings.EqualFold(m.GitHubUsername, login) {
					if u, uErr := s.users.GetUserByID(r.Context(), m.UserID); uErr == nil {
						target = u
						found = true
						break
					}
				}
			}
		}
		if !found {
			noreply := strings.ToLower(login) + "@users.noreply.github.com"
			if u, uErr := s.users.GetUserByEmail(r.Context(), noreply); uErr == nil {
				target = u
			} else {
				created, cErr := s.users.CreateUser(r.Context(), storage.UserRecord{
					Name:           "@" + login,
					Email:          noreply,
					PasswordHash:   oauthOnlyPasswordSentinel,
					Role:           auth.RoleAuditor,
					GitHubUsername: login,
				})
				if cErr != nil {
					writeErr(w, http.StatusInternalServerError, "failed to provision github collaborator")
					return
				}
				target = created
			}
		}
	} else {
		writeErr(w, http.StatusBadRequest, "email or github_username is required")
		return
	}
	if req.Role != auth.RoleManager && s.isRepoOwner(r.Context(), projectID, target.ID) && claims.Sub != target.ID {
		writeErr(w, http.StatusForbidden, "cannot demote the GitHub repository owner; ownership can only be transferred on GitHub")
		return
	}
	if req.Role != auth.RoleManager {
		if members, err := s.users.ListProjectMembers(r.Context(), projectID); err == nil {
			mgrCount := 0
			targetIsMgr := false
			for _, m := range members {
				if m.Role == auth.RoleManager {
					mgrCount++
					if m.UserID == target.ID {
						targetIsMgr = true
					}
				}
			}
			if targetIsMgr && mgrCount <= 1 {
				writeErr(w, http.StatusBadRequest, "cannot demote the last project MANAGER")
				return
			}
		}
	}
	member := storage.ProjectMember{
		ProjectID: projectID, UserID: target.ID, Name: target.Name, Email: target.Email, Role: req.Role, GitHubUsername: target.GitHubUsername,
	}
	if err := s.users.UpsertProjectMember(r.Context(), member, claims.Sub); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to add member")
		return
	}
	writeJSON(w, http.StatusCreated, member)
}

func (s *Server) respondWithSession(w http.ResponseWriter, status int, user storage.UserRecord) {
	token, err := s.verifier.SignHS256(auth.Claims{
		Sub:  user.ID,
		Role: user.Role,
		Exp:  time.Now().Add(12 * time.Hour).Unix(),
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to sign jwt")
		return
	}
	writeJSON(w, status, map[string]any{"token": token, "user": user})
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"message": msg})
}

// MemoryUserStore provides a thread-safe in-memory UserStore for unit tests and local dev without PG.
type MemoryUserStore struct {
	mu      sync.RWMutex
	byID    map[string]storage.UserRecord
	byEmail map[string]string
	members map[string]map[string]storage.ProjectMember
}

// NewMemoryUserStore initializes an empty in-memory UserStore.
func NewMemoryUserStore() *MemoryUserStore {
	return &MemoryUserStore{
		byID:    make(map[string]storage.UserRecord),
		byEmail: make(map[string]string),
		members: make(map[string]map[string]storage.ProjectMember),
	}
}

func newRandomID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (m *MemoryUserStore) CreateUser(_ context.Context, u storage.UserRecord) (storage.UserRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.byEmail[u.Email]; exists {
		return storage.UserRecord{}, storage.ErrConflict
	}
	u.ID = newRandomID()
	u.CreatedAt = time.Now().UTC()
	u.GitHubConnected = u.GitHubTokenEnc != ""
	m.byID[u.ID] = u
	m.byEmail[u.Email] = u.ID
	return u, nil
}

func (m *MemoryUserStore) GetUserByOAuth(_ context.Context, provider, subject string) (storage.UserRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, u := range m.byID {
		if provider == "github" && u.GitHubID != "" && u.GitHubID == subject {
			return u, nil
		}
		if provider == "google" && u.GoogleSub != "" && u.GoogleSub == subject {
			return u, nil
		}
	}
	return storage.UserRecord{}, sql.ErrNoRows
}

func (m *MemoryUserStore) LinkGitHubAccount(_ context.Context, userID, githubID, githubLogin, tokenEnc string) (storage.UserRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.byID[userID]
	if !ok {
		return storage.UserRecord{}, sql.ErrNoRows
	}
	for id, other := range m.byID {
		if id != userID && githubID != "" && other.GitHubID == githubID {
			return storage.UserRecord{}, storage.ErrConflict
		}
	}
	u.GitHubID = githubID
	u.GitHubUsername = githubLogin
	u.GitHubTokenEnc = tokenEnc
	u.GitHubConnected = tokenEnc != ""
	m.byID[userID] = u
	return u, nil
}

func (m *MemoryUserStore) LinkGoogleAccount(_ context.Context, userID, googleSub string) (storage.UserRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.byID[userID]
	if !ok {
		return storage.UserRecord{}, sql.ErrNoRows
	}
	for id, other := range m.byID {
		if id != userID && googleSub != "" && other.GoogleSub == googleSub {
			return storage.UserRecord{}, storage.ErrConflict
		}
	}
	u.GoogleSub = googleSub
	m.byID[userID] = u
	return u, nil
}

func (m *MemoryUserStore) GetUserByEmail(_ context.Context, email string) (storage.UserRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	id, ok := m.byEmail[email]
	if !ok {
		return storage.UserRecord{}, sql.ErrNoRows
	}
	return m.byID[id], nil
}

func (m *MemoryUserStore) GetUserByID(_ context.Context, userID string) (storage.UserRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	u, ok := m.byID[userID]
	if !ok {
		return storage.UserRecord{}, sql.ErrNoRows
	}
	return u, nil
}

func (m *MemoryUserStore) GetUserByGitHubUsername(_ context.Context, username string) (storage.UserRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, u := range m.byID {
		if strings.EqualFold(u.GitHubUsername, username) && u.GitHubUsername != "" {
			return u, nil
		}
	}
	return storage.UserRecord{}, sql.ErrNoRows
}

func (m *MemoryUserStore) UpdateUserProfile(_ context.Context, up storage.ProfileUpdate) (storage.UserRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.byID[up.UserID]
	if !ok {
		return storage.UserRecord{}, sql.ErrNoRows
	}
	u.Name = up.Name
	if !u.GitHubConnected {
		u.GitHubUsername = up.GitHubUsername
	}
	if up.AvatarDataURL != nil {
		u.AvatarDataURL = *up.AvatarDataURL
	}
	m.byID[up.UserID] = u
	return u, nil
}

func (m *MemoryUserStore) UpdateUserPassword(_ context.Context, userID, newHash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.byID[userID]
	if !ok {
		return sql.ErrNoRows
	}
	u.PasswordHash = newHash
	m.byID[userID] = u
	return nil
}

func (m *MemoryUserStore) UpsertProjectMember(_ context.Context, pm storage.ProjectMember, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.members[pm.ProjectID] == nil {
		m.members[pm.ProjectID] = make(map[string]storage.ProjectMember)
	}
	m.members[pm.ProjectID][pm.UserID] = pm
	return nil
}

func (m *MemoryUserStore) GetMemberRole(_ context.Context, projectID, userID string) (auth.Role, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	pm, ok := m.members[projectID][userID]
	if !ok {
		return "", sql.ErrNoRows
	}
	return pm.Role, nil
}

func (m *MemoryUserStore) ListProjectMembers(_ context.Context, projectID string) ([]storage.ProjectMember, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]storage.ProjectMember, 0, len(m.members[projectID]))
	for _, pm := range m.members[projectID] {
		out = append(out, pm)
	}
	return out, nil
}
