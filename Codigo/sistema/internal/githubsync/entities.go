package githubsync

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/governance"
)

var reIssueLink = regexp.MustCompile(`(?i)(?:closes|fixes|resolves|close|fix|resolve)?\s*#(\d+)`)

// RateLimitInfo holds parsed X-RateLimit-* headers for graceful cursor backoff.
type RateLimitInfo struct {
	Remaining int
	ResetAt   time.Time
}

// PageOptions groups pagination and enrichment options (<= 3 params R15).
type PageOptions struct {
	Page          int
	PerPage       int
	EnrichDetails bool
	Branch        string
	Since         *time.Time
}

// PullRequestRecord holds GitHub PR metadata with isolated authorship.
type PullRequestRecord struct {
	Number            int        `json:"number"`
	Title             string     `json:"title"`
	State             string     `json:"state"`
	AuthorLogin       string     `json:"author_login"`
	Reviewers         []string   `json:"reviewers"`
	MergedByLogin     string     `json:"merged_by_login,omitempty"`
	LinkedIssueNumber *int       `json:"linked_issue_number,omitempty"`
	HTMLURL           string     `json:"html_url"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
	MergedAt          *time.Time `json:"merged_at,omitempty"`
}

// CommitRecord holds sanitized GitHub commit metadata with isolated author login.
type CommitRecord struct {
	SHA               string    `json:"sha"`
	AuthorLogin       string    `json:"author_login"`
	MessageSanitized  string    `json:"message_sanitized"`
	Branch            string    `json:"branch"`
	LinkedIssueNumber *int      `json:"linked_issue_number,omitempty"`
	CommittedAt       time.Time `json:"committed_at"`
	HTMLURL           string    `json:"html_url"`
}

// CIRunRecord holds GitHub Actions run telemetry.
type CIRunRecord struct {
	RunID        int64      `json:"run_id"`
	PRNumber     *int       `json:"pr_number,omitempty"`
	WorkflowName string     `json:"workflow_name"`
	Conclusion   string     `json:"conclusion"`
	Attempt      int        `json:"attempt"`
	HTMLURL      string     `json:"html_url"`
	StartedAt    *time.Time `json:"started_at,omitempty"`
	CompletedAt  *time.Time `json:"completed_at,omitempty"`
}

// PageResult returns fetched items along with pagination and rate limit metadata.
type PageResult[T any] struct {
	Items     []T
	HasMore   bool
	NextPage  int
	RateLimit RateLimitInfo
}

type ghPullDTO struct {
	Number             int        `json:"number"`
	Title              string     `json:"title"`
	Body               string     `json:"body"`
	State              string     `json:"state"`
	Draft              bool       `json:"draft"`
	HTMLURL            string     `json:"html_url"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
	MergedAt           *time.Time `json:"merged_at"`
	User               ghUserDTO  `json:"user"`
	RequestedReviewers []ghUserDTO `json:"requested_reviewers"`
}

type ghUserDTO struct {
	Login string `json:"login"`
}

func normalizePageOpts(opts PageOptions) PageOptions {
	if opts.Page <= 0 {
		opts.Page = 1
	}
	if opts.PerPage <= 0 || opts.PerPage > 100 {
		opts.PerPage = 30
	}
	return opts
}

func parseRateLimit(h http.Header) RateLimitInfo {
	rl := RateLimitInfo{Remaining: -1}
	if v, err := strconv.Atoi(h.Get("X-RateLimit-Remaining")); err == nil {
		rl.Remaining = v
	}
	if v, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil {
		rl.ResetAt = time.Unix(v, 0).UTC()
	}
	return rl
}

func (c *Client) doGetWithMeta(ctx context.Context, endpoint, token string) ([]byte, RateLimitInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, RateLimitInfo{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "gdg-tcc2-syncer")
	if t := strings.TrimSpace(token); t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	}
	resp, err := c.httpCli.Do(req)
	if err != nil {
		return nil, RateLimitInfo{}, err
	}
	defer resp.Body.Close()
	rl := parseRateLimit(resp.Header)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, rl, fmt.Errorf("github api status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxGitHubBodyBytes))
	return body, rl, err
}

func extractFirstIssueNumber(text string) *int {
	m := reIssueLink.FindStringSubmatch(text)
	if len(m) < 2 {
		return nil
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n <= 0 {
		return nil
	}
	return &n
}

// FetchBranches returns branch names for multi-branch commit ingestion.
func (c *Client) FetchBranches(ctx context.Context, p FetchParams) ([]string, RateLimitInfo, error) {
	if err := ValidateRepoRef(p.Repo); err != nil {
		return nil, RateLimitInfo{}, err
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/branches?per_page=30", c.baseURL, p.Repo.Owner, p.Repo.Name)
	raw, rl, err := c.doGetWithMeta(ctx, endpoint, p.Token)
	if err != nil {
		return nil, rl, err
	}
	var dto []struct{ Name string `json:"name"` }
	if err := json.Unmarshal(raw, &dto); err != nil {
		return nil, rl, err
	}
	out := make([]string, 0, len(dto))
	for _, b := range dto {
		if b.Name != "" {
			out = append(out, b.Name)
		}
	}
	return out, rl, nil
}

func derivePRState(pr ghPullDTO) string {
	if pr.MergedAt != nil {
		return "MERGED"
	}
	if strings.EqualFold(pr.State, "closed") {
		return "CLOSED"
	}
	if pr.Draft {
		return "DRAFT"
	}
	return "OPEN_REVIEW"
}

func (c *Client) fetchPRMergedBy(ctx context.Context, p FetchParams, num int) (string, RateLimitInfo) {
	var detail struct {
		MergedBy *ghUserDTO `json:"merged_by"`
	}
	u := fmt.Sprintf("%s/repos/%s/%s/pulls/%d", c.baseURL, p.Repo.Owner, p.Repo.Name, num)
	raw, rl, err := c.doGetWithMeta(ctx, u, p.Token)
	if err != nil || json.Unmarshal(raw, &detail) != nil || detail.MergedBy == nil {
		return "", rl
	}
	return detail.MergedBy.Login, rl
}

func (c *Client) fetchPRReviewers(ctx context.Context, p FetchParams, num int) ([]string, RateLimitInfo) {
	var reviews []struct{ User ghUserDTO `json:"user"` }
	u := fmt.Sprintf("%s/repos/%s/%s/pulls/%d/reviews", c.baseURL, p.Repo.Owner, p.Repo.Name, num)
	raw, rl, err := c.doGetWithMeta(ctx, u, p.Token)
	if err != nil || json.Unmarshal(raw, &reviews) != nil {
		return nil, rl
	}
	out := make([]string, 0, len(reviews))
	for _, rv := range reviews {
		if rv.User.Login != "" {
			out = append(out, rv.User.Login)
		}
	}
	return out, rl
}

func appendUniqueLogins(base []string, extra []string) []string {
	seen := make(map[string]struct{}, len(base))
	out := make([]string, 0, len(base)+len(extra))
	for _, v := range append(base, extra...) {
		k := strings.ToLower(v)
		if k == "" {
			continue
		}
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, v)
	}
	return out
}

func (c *Client) mapPR(ctx context.Context, p FetchParams, pr ghPullDTO, rl RateLimitInfo, enrich bool) (PullRequestRecord, RateLimitInfo) {
	reqRevs := make([]string, 0, len(pr.RequestedReviewers))
	for _, rv := range pr.RequestedReviewers {
		reqRevs = append(reqRevs, rv.Login)
	}
	mergedBy := ""
	var extraRevs []string
	if enrich && (rl.Remaining < 0 || rl.Remaining > 15) {
		if pr.MergedAt != nil {
			mergedBy, rl = c.fetchPRMergedBy(ctx, p, pr.Number)
		}
		extraRevs, rl = c.fetchPRReviewers(ctx, p, pr.Number)
	}
	return PullRequestRecord{
		Number:            pr.Number,
		Title:             strings.TrimSpace(pr.Title),
		State:             derivePRState(pr),
		AuthorLogin:       pr.User.Login,
		Reviewers:         appendUniqueLogins(reqRevs, extraRevs),
		MergedByLogin:     mergedBy,
		LinkedIssueNumber: extractFirstIssueNumber(pr.Title + "\n" + pr.Body),
		HTMLURL:           pr.HTMLURL,
		CreatedAt:         pr.CreatedAt,
		UpdatedAt:         pr.UpdatedAt,
		MergedAt:          pr.MergedAt,
	}, rl
}

// FetchPullRequests retrieves a page of PRs with stable ascending creation order.
func (c *Client) FetchPullRequests(ctx context.Context, p FetchParams, opts PageOptions) (PageResult[PullRequestRecord], error) {
	if err := ValidateRepoRef(p.Repo); err != nil {
		return PageResult[PullRequestRecord]{}, err
	}
	opts = normalizePageOpts(opts)
	endpoint := fmt.Sprintf("%s/repos/%s/%s/pulls?state=all&sort=created&direction=asc&per_page=%d&page=%d", c.baseURL, p.Repo.Owner, p.Repo.Name, opts.PerPage, opts.Page)
	raw, rl, err := c.doGetWithMeta(ctx, endpoint, p.Token)
	if err != nil {
		return PageResult[PullRequestRecord]{RateLimit: rl}, err
	}
	var dto []ghPullDTO
	if err := json.Unmarshal(raw, &dto); err != nil {
		return PageResult[PullRequestRecord]{RateLimit: rl}, err
	}
	out := make([]PullRequestRecord, 0, len(dto))
	for _, pr := range dto {
		var rec PullRequestRecord
		rec, rl = c.mapPR(ctx, p, pr, rl, opts.EnrichDetails)
		out = append(out, rec)
	}
	return PageResult[PullRequestRecord]{Items: out, HasMore: len(dto) == opts.PerPage, NextPage: opts.Page + 1, RateLimit: rl}, nil
}

type ghCommitDTO struct {
	SHA     string     `json:"sha"`
	HTMLURL string     `json:"html_url"`
	Author  *ghUserDTO `json:"author"`
	Commit  struct {
		Message string `json:"message"`
		Author  struct{ Date time.Time `json:"date"` } `json:"author"`
	} `json:"commit"`
}

func mapCommitDTO(cm ghCommitDTO, branch string) CommitRecord {
	login := ""
	if cm.Author != nil {
		login = cm.Author.Login
	}
	sanitized := governance.SanitizeCommitMessage(cm.Commit.Message, 280)
	return CommitRecord{
		SHA:               cm.SHA,
		AuthorLogin:       login,
		MessageSanitized:  sanitized,
		Branch:            branch,
		LinkedIssueNumber: extractFirstIssueNumber(sanitized),
		CommittedAt:       cm.Commit.Author.Date.UTC(),
		HTMLURL:           cm.HTMLURL,
	}
}

// FetchCommitsByBranch retrieves sanitized commits for a specific branch with optional `since` cursor.
func (c *Client) FetchCommitsByBranch(ctx context.Context, p FetchParams, opts PageOptions) (PageResult[CommitRecord], error) {
	if err := ValidateRepoRef(p.Repo); err != nil {
		return PageResult[CommitRecord]{}, err
	}
	opts = normalizePageOpts(opts)
	q := url.Values{"per_page": {strconv.Itoa(opts.PerPage)}, "page": {strconv.Itoa(opts.Page)}}
	if opts.Branch != "" {
		q.Set("sha", opts.Branch)
	}
	if opts.Since != nil {
		q.Set("since", opts.Since.UTC().Format(time.RFC3339))
	}
	raw, rl, err := c.doGetWithMeta(ctx, fmt.Sprintf("%s/repos/%s/%s/commits?%s", c.baseURL, p.Repo.Owner, p.Repo.Name, q.Encode()), p.Token)
	if err != nil {
		return PageResult[CommitRecord]{RateLimit: rl}, err
	}
	var dto []ghCommitDTO
	if err := json.Unmarshal(raw, &dto); err != nil {
		return PageResult[CommitRecord]{RateLimit: rl}, err
	}
	out := make([]CommitRecord, 0, len(dto))
	for _, cm := range dto {
		out = append(out, mapCommitDTO(cm, opts.Branch))
	}
	return PageResult[CommitRecord]{Items: out, HasMore: len(dto) == opts.PerPage, NextPage: opts.Page + 1, RateLimit: rl}, nil
}

type ghRunDTO struct {
	ID           int64      `json:"id"`
	Name         string     `json:"name"`
	Conclusion   string     `json:"conclusion"`
	RunAttempt   int        `json:"run_attempt"`
	HTMLURL      string     `json:"html_url"`
	RunStartedAt *time.Time `json:"run_started_at"`
	UpdatedAt    *time.Time `json:"updated_at"`
	PullRequests []struct{ Number int `json:"number"` } `json:"pull_requests"`
}

func mapCIRunDTO(r ghRunDTO) CIRunRecord {
	attempt := max(r.RunAttempt, 1)
	var prNum *int
	if len(r.PullRequests) > 0 {
		n := r.PullRequests[0].Number
		prNum = &n
	}
	return CIRunRecord{
		RunID: r.ID, PRNumber: prNum, WorkflowName: r.Name, Conclusion: r.Conclusion,
		Attempt: attempt, HTMLURL: r.HTMLURL, StartedAt: r.RunStartedAt, CompletedAt: r.UpdatedAt,
	}
}

// FetchCIRuns retrieves GitHub Actions workflow runs.
func (c *Client) FetchCIRuns(ctx context.Context, p FetchParams, opts PageOptions) (PageResult[CIRunRecord], error) {
	if err := ValidateRepoRef(p.Repo); err != nil {
		return PageResult[CIRunRecord]{}, err
	}
	opts = normalizePageOpts(opts)
	endpoint := fmt.Sprintf("%s/repos/%s/%s/actions/runs?per_page=%d&page=%d", c.baseURL, p.Repo.Owner, p.Repo.Name, opts.PerPage, opts.Page)
	raw, rl, err := c.doGetWithMeta(ctx, endpoint, p.Token)
	if err != nil {
		return PageResult[CIRunRecord]{RateLimit: rl}, err
	}
	var dto struct{ WorkflowRuns []ghRunDTO `json:"workflow_runs"` }
	if err := json.Unmarshal(raw, &dto); err != nil {
		return PageResult[CIRunRecord]{RateLimit: rl}, err
	}
	out := make([]CIRunRecord, 0, len(dto.WorkflowRuns))
	for _, r := range dto.WorkflowRuns {
		out = append(out, mapCIRunDTO(r))
	}
	return PageResult[CIRunRecord]{Items: out, HasMore: len(dto.WorkflowRuns) == opts.PerPage, NextPage: opts.Page + 1, RateLimit: rl}, nil
}
