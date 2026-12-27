package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/crypto"
	"github.com/carlinn1/tcc-sistema/internal/githubsync"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

type githubConfigReq struct {
	RepoOwner     string `json:"repo_owner"`
	RepoName      string `json:"repo_name"`
	AccessToken   string `json:"access_token"`
	WebhookSecret string `json:"webhook_secret"`
}

type storedGitHubIntegration struct {
	RepoOwner        string
	RepoName         string
	AccessTokenEnc   string
	WebhookSecretEnc string
	LastSyncAt       *time.Time
	SyncStatus       string
}

func (s *Server) handleConfigureGitHub(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	role, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub)
	if err != nil || role != auth.RoleManager {
		writeErr(w, http.StatusForbidden, "only project MANAGER can configure GitHub integration")
		return
	}
	var req githubConfigReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid github config payload")
		return
	}
	if err := githubsync.ValidateRepoRef(githubsync.RepoRef{Owner: req.RepoOwner, Name: req.RepoName}); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	tokEnc, err := s.sealer.Encrypt(req.AccessToken)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to encrypt access token")
		return
	}
	secEnc, err := s.sealer.Encrypt(req.WebhookSecret)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to encrypt webhook secret")
		return
	}
	s.store.mu.Lock()
	s.store.github[projectID] = storedGitHubIntegration{
		RepoOwner: req.RepoOwner, RepoName: req.RepoName,
		AccessTokenEnc: tokEnc, WebhookSecretEnc: secEnc, SyncStatus: "PENDING",
	}
	s.store.mu.Unlock()
	// Never return plaintext secrets in response
	writeJSON(w, http.StatusOK, map[string]any{
		"project_id": projectID, "repo_owner": req.RepoOwner, "repo_name": req.RepoName,
		"has_token": tokEnc != "", "has_webhook_secret": secEnc != "", "sync_status": "PENDING",
	})
}

func (s *Server) handleSyncGitHub(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	s.store.mu.RLock()
	cfg, ok := s.store.github[projectID]
	s.store.mu.RUnlock()
	if !ok && s.pg != nil {
		if pgCfg, err := s.pg.GetGitHubIntegration(r.Context(), projectID); err == nil && pgCfg.RepoOwner != "" && pgCfg.RepoName != "" {
			cfg = storedGitHubIntegration{
				RepoOwner: pgCfg.RepoOwner, RepoName: pgCfg.RepoName,
				AccessTokenEnc: pgCfg.AccessTokenEnc, WebhookSecretEnc: pgCfg.WebhookSecretEnc, SyncStatus: pgCfg.SyncStatus,
			}
			ok = true
		}
	}
	if !ok {
		writeErr(w, http.StatusBadRequest, "github integration not configured for this project")
		return
	}
	token, _ := s.sealer.Decrypt(cfg.AccessTokenEnc)
	tasks, err := s.ghSyncer.FetchTasks(r.Context(), githubsync.FetchParams{
		ProjectID: projectID, Repo: githubsync.RepoRef{Owner: cfg.RepoOwner, Name: cfg.RepoName}, Token: token,
	})
	if err != nil {
		writeErr(w, http.StatusBadGateway, "github sync failed")
		return
	}
	s.store.mu.Lock()
	s.store.tasks[projectID] = tasks
	now := time.Now().UTC()
	cfg.LastSyncAt = &now
	cfg.SyncStatus = "SYNCED"
	s.store.github[projectID] = cfg
	s.store.mu.Unlock()
	if s.pg != nil {
		for _, t := range tasks {
			if err := s.pg.UpsertTask(r.Context(), t); err != nil {
				writeErr(w, http.StatusInternalServerError, "failed to persist synced tasks")
				return
			}
		}
		metaBytes, _ := json.Marshal(map[string]any{
			"repo":         cfg.RepoOwner + "/" + cfg.RepoName,
			"synced_tasks": len(tasks),
			"source":       "manual_sync",
		})
		_ = s.pg.InsertProjectEvent(r.Context(), storage.ProjectEventRecord{
			ID:          newUUIDv4(),
			ProjectID:   projectID,
			DeliveryID:  fmt.Sprintf("sync-%d", now.UnixNano()),
			EventType:   "github.sync",
			PayloadMeta: string(metaBytes),
			ObservedAt:  now,
		})
		if claims, ok := auth.ClaimsFromContext(r.Context()); ok {
			_ = s.pg.InsertAuditLog(r.Context(), projectID, claims.Sub, "GITHUB_SYNC", string(metaBytes))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"synced_tasks": len(tasks), "sync_status": "SYNCED"})
}

func defaultDevSealer() *crypto.Sealer {
	s, _ := crypto.NewSealer([]byte("gdg-dev-local-32-byte-aes256-key"))
	return s
}
