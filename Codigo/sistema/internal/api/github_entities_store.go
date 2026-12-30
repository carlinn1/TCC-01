package api

import (
	"context"
	"errors"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/githubsync"
	"github.com/carlinn1/tcc-sistema/internal/simulation"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

type githubEntitiesPersister interface {
	UpsertGitHubPullRequest(ctx context.Context, pr storage.GitHubPRRecord) error
	ListGitHubPullRequests(ctx context.Context, projectID string) ([]storage.GitHubPRRecord, error)
	UpsertGitHubCommit(ctx context.Context, cm storage.GitHubCommitRecord) error
	ListGitHubCommits(ctx context.Context, projectID string) ([]storage.GitHubCommitRecord, error)
	UpsertCIRun(ctx context.Context, run storage.CIRunStorageRecord) error
	ListCIRuns(ctx context.Context, projectID string) ([]storage.CIRunStorageRecord, error)
}

// StoredPullRequest holds a PR with its optional task link (isolated authorship).
type StoredPullRequest struct {
	githubsync.PullRequestRecord
	TaskID string `json:"task_id,omitempty"`
}

// StoredCommit holds a sanitized commit with its optional task link.
type StoredCommit struct {
	githubsync.CommitRecord
	TaskID string `json:"task_id,omitempty"`
}

// SimulationHistoryEntry powers the Previsto x Real chart (non-partial BASELINE runs only).
type SimulationHistoryEntry = storage.SimulationHistoryRow

// ActivityItem is a unified entry for the project timeline screen.
type ActivityItem struct {
	ID         string    `json:"id"`
	Type       string    `json:"type"`
	Title      string    `json:"title"`
	ActorLogin string    `json:"actor_login"`
	TaskID     string    `json:"task_id,omitempty"`
	State      string    `json:"state,omitempty"`
	HTMLURL    string    `json:"html_url,omitempty"`
	ObservedAt time.Time `json:"observed_at"`
}

func mapPGPRs(rows []storage.GitHubPRRecord) []StoredPullRequest {
	out := make([]StoredPullRequest, 0, len(rows))
	for _, r := range rows {
		out = append(out, StoredPullRequest{
			PullRequestRecord: githubsync.PullRequestRecord{
				Number: r.Number, Title: r.Title, State: r.State,
				AuthorLogin: r.AuthorLogin, Reviewers: r.Reviewers,
				MergedByLogin: r.MergedByLogin, LinkedIssueNumber: r.LinkedIssueNumber,
				HTMLURL: r.HTMLURL, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, MergedAt: r.MergedAt,
			},
			TaskID: r.TaskID,
		})
	}
	return out
}

func mapPGCommits(rows []storage.GitHubCommitRecord) []StoredCommit {
	out := make([]StoredCommit, 0, len(rows))
	for _, r := range rows {
		out = append(out, StoredCommit{
			CommitRecord: githubsync.CommitRecord{
				SHA: r.SHA, AuthorLogin: r.AuthorLogin, MessageSanitized: r.MessageSanitized,
				Branch: r.Branch, CommittedAt: r.CommittedAt, HTMLURL: r.HTMLURL,
			},
			TaskID: r.TaskID,
		})
	}
	return out
}

func mapPGCIRuns(rows []storage.CIRunStorageRecord) []githubsync.CIRunRecord {
	out := make([]githubsync.CIRunRecord, 0, len(rows))
	for _, r := range rows {
		out = append(out, githubsync.CIRunRecord{
			RunID: r.RunID, PRNumber: r.PRNumber, WorkflowName: r.WorkflowName,
			Conclusion: r.Conclusion, Attempt: r.Attempt, HTMLURL: r.HTMLURL,
			StartedAt: r.StartedAt, CompletedAt: r.CompletedAt,
		})
	}
	return out
}

func (s *Server) loadProjectGitHubEntitiesPG(ctx context.Context, ep githubEntitiesPersister, projectID string) ([]StoredPullRequest, []StoredCommit, []githubsync.CIRunRecord, error) {
	prRows, err := ep.ListGitHubPullRequests(ctx, projectID)
	if err != nil {
		return nil, nil, nil, err
	}
	cmRows, err := ep.ListGitHubCommits(ctx, projectID)
	if err != nil {
		return nil, nil, nil, err
	}
	ciRows, err := ep.ListCIRuns(ctx, projectID)
	if err != nil {
		return nil, nil, nil, err
	}
	return mapPGPRs(prRows), mapPGCommits(cmRows), mapPGCIRuns(ciRows), nil
}

func (s *Server) loadProjectGitHubEntities(ctx context.Context, projectID string) ([]StoredPullRequest, []StoredCommit, []githubsync.CIRunRecord, error) {
	if s.pg != nil {
		ep, ok := s.pg.(githubEntitiesPersister)
		if !ok {
			return nil, nil, nil, errors.New("github entities persistence unavailable")
		}
		return s.loadProjectGitHubEntitiesPG(ctx, ep, projectID)
	}
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	return append([]StoredPullRequest(nil), s.store.pullRequests[projectID]...),
		append([]StoredCommit(nil), s.store.commits[projectID]...),
		append([]githubsync.CIRunRecord(nil), s.store.ciRuns[projectID]...),
		nil
}

type simHistoryInput struct {
	projectID      string
	proj           domain.Project
	res            simulation.Result
	seed           int64
	iterations     int
	correlationRho float64
	distribution   []int
	isPartial      bool
}

func metricsFromSimResult(res simulation.Result, rho float64) storage.ScenarioMetrics {
	return storage.ScenarioMetrics{
		TCPM: res.TCPM, MeanF: res.MeanF, MCSEMean: res.MCSEMean,
		P50: res.P50, P85: res.P85, P95: res.P95, ProbTarget: res.ProbTarget,
		CorrelationRho: rho,
	}
}

func (s *Server) recordSimulationHistory(ctx context.Context, in simHistoryInput) error {
	metrics := metricsFromSimResult(in.res, in.correlationRho)
	if s.pg != nil {
		gp, ok := s.pg.(governancePersister)
		if !ok {
			return errors.New("governance persistence unavailable")
		}
		return gp.RecordSimulationResult(ctx, storage.SimulationPersistInput{
			JobID: newUUIDv4(), ScenarioID: newUUIDv4(), ProjectID: in.projectID,
			BaseStateVersion: max(in.proj.StateVersion, 1), Seed: in.seed, Iterations: in.iterations,
			IsPartial: in.isPartial, ScenarioMetrics: metrics,
			Distribution: in.distribution, CritIndices: in.res.CritIndices,
		})
	}
	entry := SimulationHistoryEntry{
		ID: newUUIDv4(), ProjectID: in.projectID, BaseStateVersion: max(in.proj.StateVersion, 1),
		Seed: in.seed, Iterations: in.iterations, TargetDays: in.proj.TargetDays,
		ScenarioMetrics: metrics, Distribution: in.distribution,
		IsPartial: in.isPartial, CreatedAt: time.Now().UTC(),
	}
	s.store.mu.Lock()
	s.store.simHistory[in.projectID] = append(s.store.simHistory[in.projectID], entry)
	s.store.mu.Unlock()
	return nil
}

func nonNilSlice[T any](in []T) []T {
	if in == nil {
		return []T{}
	}
	return in
}

func timeOrNow(t *time.Time) time.Time {
	if t != nil {
		return *t
	}
	return time.Now().UTC()
}
