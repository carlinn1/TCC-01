package api

import (
	"context"
	"net/http"
	"regexp"
	"strings"

	"github.com/carlinn1/tcc-sistema/internal/githubsync"
)

var (
	reNumericID = regexp.MustCompile(`^\d{1,18}$`)
	reCommitSHA = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)
)

func isValidActivityRef(kind, ref string) bool {
	if kind == "COMMIT" {
		return reCommitSHA.MatchString(ref)
	}
	if kind == "ISSUE" || kind == "PR" || kind == "CI" {
		return reNumericID.MatchString(ref)
	}
	return false
}

func (s *Server) fetchActivityDetailByType(ctx context.Context, ghParams githubsync.FetchParams, kind, ref string) (githubsync.ActivityDetail, error) {
	switch kind {
	case "ISSUE":
		return s.ghSyncer.FetchIssueDetail(ctx, ghParams, ref)
	case "PR":
		return s.ghSyncer.FetchPRDetail(ctx, ghParams, ref)
	case "COMMIT":
		return s.ghSyncer.FetchCommitDetail(ctx, ghParams, ref)
	default:
		return s.ghSyncer.FetchCIRunDetail(ctx, ghParams, ref)
	}
}

func (s *Server) handleGetActivityDetail(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	kind := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("type")))
	ref := strings.TrimSpace(r.URL.Query().Get("id"))
	if !isValidActivityRef(kind, ref) {
		writeErr(w, http.StatusBadRequest, "invalid activity type or id")
		return
	}
	cfg, ok := s.projectGitHubConfig(r.Context(), projectID)
	if !ok {
		writeErr(w, http.StatusNotFound, "github integration not configured for this project")
		return
	}
	token, err := s.sealer.Decrypt(cfg.AccessTokenEnc)
	if err != nil || token == "" {
		writeErr(w, http.StatusInternalServerError, "failed to decrypt project github token")
		return
	}
	ghParams := githubsync.FetchParams{
		ProjectID: projectID,
		Repo:      githubsync.RepoRef{Owner: cfg.RepoOwner, Name: cfg.RepoName},
		Token:     token,
	}
	detail, err := s.fetchActivityDetailByType(r.Context(), ghParams, kind, ref)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "failed to load activity detail from github")
		return
	}
	writeJSON(w, http.StatusOK, detail)
}
