package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/governance"
)

type parsedWebhookPayload struct {
	ignored      bool
	eventType    string
	bumpVersion  bool
	isCIFailure  bool
	issueNumber  int
	prNumber     int
	workflowName string
	conclusion   string
	runID        int64
	htmlURL      string
	repoFullName string
	gitEvent     domain.GitEventInput
	memberLogin  string
	memberAction string
	meta         map[string]any
}

type rawWebhookBody struct {
	Action     string `json:"action"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
	Issue struct {
		Number      int    `json:"number"`
		StateReason string `json:"state_reason"`
	} `json:"issue"`
	PullRequest struct {
		Number int  `json:"number"`
		Draft  bool `json:"draft"`
		Merged bool `json:"merged"`
	} `json:"pull_request"`
	WorkflowRun struct {
		ID           int64  `json:"id"`
		Name         string `json:"name"`
		Conclusion   string `json:"conclusion"`
		HTMLURL      string `json:"html_url"`
		PullRequests []struct {
			Number int `json:"number"`
		} `json:"pull_requests"`
	} `json:"workflow_run"`
	CheckSuite struct {
		ID           int64  `json:"id"`
		Conclusion   string `json:"conclusion"`
		PullRequests []struct {
			Number int `json:"number"`
		} `json:"pull_requests"`
	} `json:"check_suite"`
	Member struct {
		Login string `json:"login"`
	} `json:"member"`
}

func validateGitHubRepoURL(raw, owner, repo string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || owner == "" || repo == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "github.com") || u.User != nil {
		return ""
	}
	expectedPrefix := "/" + strings.ToLower(owner) + "/" + strings.ToLower(repo) + "/"
	if !strings.HasPrefix(strings.ToLower(u.Path), expectedPrefix) {
		return ""
	}
	return u.String()
}

func classifyCIConclusion(action, conclusion string) (string, bool, bool) {
	if action != "completed" {
		return "", false, true // ignore requested/queued/in_progress (GF-02)
	}
	switch strings.ToLower(strings.TrimSpace(conclusion)) {
	case "failure", "timed_out", "action_required", "startup_failure":
		return "CI_FAILURE", true, false
	case "success":
		return "CI_SUCCESS", false, false
	default:
		return "", false, true // ignore null/cancelled/skipped/neutral
	}
}

func sanitizePlainWorkflowName(raw string) string {
	wrapped := governance.SanitizeTitle(raw)
	inner := strings.TrimPrefix(wrapped, "<untrusted_git_metadata>")
	return strings.TrimSuffix(inner, "</untrusted_git_metadata>")
}

func parseCIWebhook(ghEvent string, raw rawWebhookBody, cfg storedGitHubIntegration) parsedWebhookPayload {
	out := parsedWebhookPayload{repoFullName: raw.Repository.FullName}
	conclusion, wfName, runID, htmlURL, prs := raw.WorkflowRun.Conclusion, raw.WorkflowRun.Name, raw.WorkflowRun.ID, raw.WorkflowRun.HTMLURL, raw.WorkflowRun.PullRequests
	if ghEvent == "check_suite" {
		conclusion, wfName, runID, htmlURL, prs = raw.CheckSuite.Conclusion, "check_suite", raw.CheckSuite.ID, "", raw.CheckSuite.PullRequests
	}
	evType, isFail, ignored := classifyCIConclusion(raw.Action, conclusion)
	if ignored {
		out.ignored = true
		return out
	}
	if len(prs) == 1 && prs[0].Number > 0 {
		out.prNumber = prs[0].Number // only unambiguous single PR (GF-03)
	}
	cleanName := sanitizePlainWorkflowName(wfName)
	safeURL := validateGitHubRepoURL(htmlURL, cfg.RepoOwner, cfg.RepoName)
	out.eventType, out.isCIFailure = evType, isFail
	out.workflowName, out.conclusion, out.runID, out.htmlURL = cleanName, strings.ToLower(strings.TrimSpace(conclusion)), runID, safeURL
	out.meta = map[string]any{
		"github_event": ghEvent, "repository": cfg.RepoOwner + "/" + cfg.RepoName,
		"workflow_name": cleanName, "conclusion": out.conclusion, "run_id": runID,
	}
	if out.prNumber > 0 {
		out.meta["pr_number"] = out.prNumber
	}
	if safeURL != "" {
		out.meta["html_url"] = safeURL
	}
	return out
}

func buildParsedWebhookBase(wh webhookAuthResult, raw rawWebhookBody) parsedWebhookPayload {
	repoFull := wh.cfg.RepoOwner + "/" + wh.cfg.RepoName
	return parsedWebhookPayload{repoFullName: raw.Repository.FullName, meta: map[string]any{"github_event": wh.ghEvent, "repository": repoFull}}
}

func applyParsedIssueOrPR(base parsedWebhookPayload, ghEvent string, raw rawWebhookBody) parsedWebhookPayload {
	if ghEvent == "issues" {
		base.eventType, base.issueNumber = "ISSUE_UPDATED", raw.Issue.Number
		base.gitEvent = domain.GitEventInput{EventType: "issues", Action: raw.Action, StateReason: raw.Issue.StateReason, ObservedAt: time.Now().UTC()}
		base.meta["action"] = raw.Action
		return base
	}
	base.eventType, base.prNumber = "PR_READY_FOR_REVIEW", raw.PullRequest.Number
	base.gitEvent = domain.GitEventInput{EventType: "pull_request", Action: raw.Action, IsDraft: raw.PullRequest.Draft, IsMerged: raw.PullRequest.Merged, ObservedAt: time.Now().UTC()}
	base.meta["action"], base.meta["draft"], base.meta["merged"] = raw.Action, raw.PullRequest.Draft, raw.PullRequest.Merged
	return base
}

func parseWebhookPayload(wh webhookAuthResult) (parsedWebhookPayload, error) {
	var raw rawWebhookBody
	if len(strings.TrimSpace(string(wh.body))) > 0 {
		if err := json.Unmarshal(wh.body, &raw); err != nil {
			return parsedWebhookPayload{}, err
		}
	}
	base := buildParsedWebhookBase(wh, raw)
	switch wh.ghEvent {
	case "workflow_run", "check_suite":
		return parseCIWebhook(wh.ghEvent, raw, wh.cfg), nil
	case "issues", "pull_request":
		return applyParsedIssueOrPR(base, wh.ghEvent, raw), nil
	case "pull_request_review":
		base.eventType = "PR_REVIEW_SUBMITTED"
		return base, nil
	case "push":
		base.eventType = "PUSH"
		return base, nil
	case "member":
		base.eventType, base.memberAction, base.memberLogin = "MEMBER_UPDATED", raw.Action, strings.TrimSpace(raw.Member.Login)
		return base, nil
	default:
		base.ignored = true // GF-13: ignore ping/star/unsupported events without polluting project_events
		return base, nil
	}
}

func (s *Server) resolveWebhookTask(ctx context.Context, projectID string, p parsedWebhookPayload) (domain.Task, bool) {
	if p.isCIFailure || p.eventType == "CI_SUCCESS" {
		return s.resolveTaskFromPRNumber(ctx, projectID, p.prNumber)
	}
	if p.issueNumber > 0 {
		return s.findTaskByExternalKey(ctx, projectID, fmt.Sprintf("#%d", p.issueNumber))
	}
	if p.prNumber > 0 {
		return s.resolveTaskFromPRNumber(ctx, projectID, p.prNumber)
	}
	return domain.Task{}, false
}

func (s *Server) resolveTaskFromPRNumber(ctx context.Context, projectID string, prNumber int) (domain.Task, bool) {
	if prNumber <= 0 {
		return domain.Task{}, false
	}
	if s.pg != nil {
		lp, ok := s.pg.(prTaskLookup)
		if !ok {
			return domain.Task{}, false
		}
		taskID, err := lp.LookupPRTaskID(ctx, projectID, prNumber)
		if err != nil || taskID == "" {
			return domain.Task{}, false
		}
		t, err := s.findTaskByID(ctx, projectID, taskID)
		if err != nil || t == nil {
			return domain.Task{}, false
		}
		return *t, true
	}
	return s.findPRTaskMemory(projectID, prNumber)
}

func findTaskInSlice(tasks []domain.Task, match func(domain.Task) bool) (domain.Task, bool) {
	for _, t := range tasks {
		if match(t) {
			return t, true
		}
	}
	return domain.Task{}, false
}

func (s *Server) findPRTaskMemory(projectID string, prNumber int) (domain.Task, bool) {
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	tasks := s.store.tasks[projectID]
	for _, pr := range s.store.pullRequests[projectID] {
		if pr.Number != prNumber {
			continue
		}
		if pr.TaskID != "" {
			return findTaskInSlice(tasks, func(t domain.Task) bool { return t.ID == pr.TaskID })
		}
		if pr.LinkedIssueNumber != nil {
			key := fmt.Sprintf("#%d", *pr.LinkedIssueNumber)
			return findTaskInSlice(tasks, func(t domain.Task) bool { return t.ExternalKey == key })
		}
	}
	return domain.Task{}, false
}

func (s *Server) findTaskByExternalKey(ctx context.Context, projectID, key string) (domain.Task, bool) {
	tasks, err := s.loadProjectTasks(ctx, projectID)
	if err != nil {
		return domain.Task{}, false
	}
	for _, t := range tasks {
		if t.ExternalKey == key {
			return t, true
		}
	}
	return domain.Task{}, false
}
