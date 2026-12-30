package githubsync

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/domain"
)

const (
	DefaultGitHubAPIBase   = "https://api.github.com"
	MaxGitHubBodyBytes     = 2 << 20 // 2 MiB
	DefaultSyncTimeout     = 15 * time.Second
	DefaultInProgressFloor = 0.25
	MaxWorkProgressRatio   = 0.75
	MinCRev                = 0.50
	MaxCRev                = 0.95
)

var (
	reSafeSegment         = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,100}$`)
	reCheckedBox          = regexp.MustCompile(`(?m)^\s*[-*]\s*\[[xX]\]`)
	reUnchecked           = regexp.MustCompile(`(?m)^\s*[-*]\s*\[\s\]`)
	cancelledStatusCats   = map[string]struct{}{"canceled": {}, "cancelled": {}}
	cancelledStatusNames  = map[string]struct{}{"not planned": {}, "duplicate": {}, "cancelled": {}, "canceled": {}}
	inReviewStatusNames   = map[string]struct{}{"in review": {}, "review": {}, "code review": {}, "qa": {}, "testing": {}}
	inProgressStatusNames = map[string]struct{}{"in progress": {}, "doing": {}, "active": {}}
	todoStatusCats        = map[string]struct{}{"backlog": {}, "unstarted": {}}
	todoStatusNames       = map[string]struct{}{"draft": {}, "backlog": {}, "todo": {}, "to do": {}, "triage": {}, "not started": {}}
)

// RepoRef identifies a validated GitHub repository (anti-path-traversal CWE-22).
type RepoRef struct {
	Owner string
	Name  string
}

// ValidateRepoRef enforces safe owner/repo segments.
func ValidateRepoRef(ref RepoRef) error {
	if !reSafeSegment.MatchString(ref.Owner) || !reSafeSegment.MatchString(ref.Name) {
		return errors.New("invalid github repo owner or name")
	}
	if strings.Contains(ref.Owner, "..") || strings.Contains(ref.Name, "..") {
		return errors.New("path traversal forbidden in repo reference")
	}
	return nil
}

// Client fetches issues from GitHub REST API with SSRF and size protections.
type Client struct {
	baseURL string
	httpCli *http.Client
}

// NewClient constructs a hardened GitHub sync client (anti-SSRF CWE-918).
func NewClient(baseURL string, timeout time.Duration) (*Client, error) {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultGitHubAPIBase
	}
	if err := validateGitHubBaseURL(baseURL); err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = DefaultSyncTimeout
	}
	cli := &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 0 && req.URL.Host != via[0].URL.Host {
				return errors.New("cross-host redirect blocked")
			}
			return nil
		},
	}
	return &Client{baseURL: strings.TrimRight(baseURL, "/"), httpCli: cli}, nil
}

func validateGitHubBaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return errors.New("invalid github api base url")
	}
	if u.Scheme == "https" && u.Hostname() == "api.github.com" {
		return nil
	}
	if u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost") {
		return nil
	}
	return errors.New("github base url must be https://api.github.com (or loopback for tests)")
}

type ghIssueStatusDTO struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Category string `json:"category"`
}

type ghSubIssuesSummaryDTO struct {
	Completed        int     `json:"completed"`
	Total            int     `json:"total"`
	PercentCompleted float64 `json:"percent_completed"`
}

type ghIssueDTO struct {
	Number           int                    `json:"number"`
	Title            string                 `json:"title"`
	State            string                 `json:"state"`
	StateReason      string                 `json:"state_reason"`
	Body             string                 `json:"body"`
	HTMLURL          string                 `json:"html_url"`
	CreatedAt        *time.Time             `json:"created_at"`
	ClosedAt         *time.Time             `json:"closed_at"`
	Status           *ghIssueStatusDTO      `json:"status"`
	SubIssuesSummary *ghSubIssuesSummaryDTO `json:"sub_issues_summary"`
	PullRequest      *struct {
		URL string `json:"url"`
	} `json:"pull_request"`
	User struct {
		Login string `json:"login"`
	} `json:"user"`
	Milestone *struct {
		Title string `json:"title"`
	} `json:"milestone"`
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`
	Assignees []struct {
		Login string `json:"login"`
	} `json:"assignees"`
}

// FetchParams groups arguments for FetchTasks (<= 3 params R15).
type FetchParams struct {
	ProjectID string
	Repo      RepoRef
	Token     string
	CRev      float64
}

// HTTPError carries structured status and rate-limit metadata from GitHub REST responses.
type HTTPError struct {
	StatusCode         int
	RateLimitRemaining int
	RateLimitResetAt   time.Time
	RetryAfter         time.Duration
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("github api status %d", e.StatusCode)
}

// IsRateLimit reports whether the error is a primary/secondary rate limit rather than auth/scope.
func (e *HTTPError) IsRateLimit() bool {
	if e.StatusCode == http.StatusTooManyRequests {
		return true
	}
	return e.StatusCode == http.StatusForbidden && (e.RateLimitRemaining == 0 || e.RetryAfter > 0)
}

func parseGitHubHTTPError(resp *http.Response) *HTTPError {
	he := &HTTPError{StatusCode: resp.StatusCode, RateLimitRemaining: -1}
	if rem := strings.TrimSpace(resp.Header.Get("X-RateLimit-Remaining")); rem != "" {
		if v, err := strconv.Atoi(rem); err == nil {
			he.RateLimitRemaining = v
		}
	}
	if rst := strings.TrimSpace(resp.Header.Get("X-RateLimit-Reset")); rst != "" {
		if sec, err := strconv.ParseInt(rst, 10, 64); err == nil && sec > 0 {
			he.RateLimitResetAt = time.Unix(sec, 0).UTC()
		}
	}
	if ra := strings.TrimSpace(resp.Header.Get("Retry-After")); ra != "" {
		if sec, err := strconv.Atoi(ra); err == nil && sec > 0 {
			he.RetryAfter = time.Duration(sec) * time.Second
		}
	}
	return he
}

// FetchTasks retrieves GitHub issues and maps them to sanitized domain.Task entries (zero PII).
func (c *Client) FetchTasks(ctx context.Context, p FetchParams) ([]domain.Task, error) {
	tasks, _, _, err := c.FetchTasksWithETag(ctx, p, "")
	return tasks, err
}

// FetchTasksWithETag performs a conditional GET using If-None-Match (304 Not Modified saves rate limit).
func (c *Client) FetchTasksWithETag(ctx context.Context, p FetchParams, etag string) ([]domain.Task, string, bool, error) {
	if err := ValidateRepoRef(p.Repo); err != nil {
		return nil, "", false, err
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues?state=all&per_page=50", c.baseURL, p.Repo.Owner, p.Repo.Name)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "", false, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "gdg-tcc2-syncer")
	if strings.TrimSpace(p.Token) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(p.Token))
	}
	if strings.TrimSpace(etag) != "" {
		req.Header.Set("If-None-Match", strings.TrimSpace(etag))
	}
	resp, err := c.httpCli.Do(req)
	if err != nil {
		return nil, "", false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		return nil, strings.TrimSpace(etag), true, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", false, parseGitHubHTTPError(resp)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxGitHubBodyBytes))
	if err != nil {
		return nil, "", false, err
	}
	tasks, err := mapIssuesToTasks(p.ProjectID, p.CRev, raw)
	if err != nil {
		return nil, "", false, err
	}
	return tasks, strings.TrimSpace(resp.Header.Get("ETag")), false, nil
}

func (c *Client) doGet(req *http.Request) ([]byte, error) {
	resp, err := c.httpCli.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseGitHubHTTPError(resp)
	}
	return io.ReadAll(io.LimitReader(resp.Body, MaxGitHubBodyBytes))
}

// TaskUUIDForIssue returns the deterministic RFC 4122 UUID v5 used for synced GitHub issues.
func TaskUUIDForIssue(projectID string, issueNum int) string {
	return deterministicTaskUUID(projectID, issueNum)
}

func deterministicTaskUUID(projectID string, issueNum int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:gh-issue:%d", projectID, issueNum)))
	sum[6] = (sum[6] & 0x0f) | 0x50 // version 5
	sum[8] = (sum[8] & 0x3f) | 0x80 // RFC 4122 variant
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

func mapIssuesToTasks(projectID string, cRev float64, raw []byte) ([]domain.Task, error) {
	var issues []ghIssueDTO
	if err := json.Unmarshal(raw, &issues); err != nil {
		return nil, err
	}
	out := make([]domain.Task, 0, len(issues))
	for _, iss := range issues {
		// GitHub /issues endpoint returns PRs as well; always filter them out.
		if iss.PullRequest != nil {
			continue
		}
		out = append(out, mapIssueToTask(projectID, cRev, iss))
	}
	return out, nil
}

func mapIssueToTask(projectID string, cRev float64, iss ghIssueDTO) domain.Task {
	status, prog := deriveStatusAndProgress(iss, cRev)
	labels := make([]string, 0, len(iss.Labels))
	for _, lb := range iss.Labels {
		if lb.Name != "" {
			labels = append(labels, lb.Name)
		}
	}
	assignees := make([]string, 0, len(iss.Assignees))
	for _, a := range iss.Assignees {
		if a.Login != "" {
			assignees = append(assignees, a.Login)
		}
	}
	milestone := ""
	if iss.Milestone != nil {
		milestone = iss.Milestone.Title
	}
	return domain.Task{
		ID:             deterministicTaskUUID(projectID, iss.Number),
		ProjectID:      projectID,
		ExternalKey:    fmt.Sprintf("#%d", iss.Number),
		TitleSanitized: domain.TruncateCodepoints(strings.TrimSpace(iss.Title), domain.MaxTitleCodepoints),
		TO:             1.0,
		TM:             2.0,
		TP:             4.0,
		ProgressC:      prog,
		Status:         status,
		NeedsEstimate:  true,
		Labels:         labels,
		Milestone:      milestone,
		OpenedByLogin:  iss.User.Login,
		Assignees:      assignees,
		GitHubURL:      iss.HTMLURL,
		OpenedAt:       iss.CreatedAt,
		ClosedAt:       iss.ClosedAt,
	}
}

func normalizeCRev(cRev float64) float64 {
	if !(cRev >= MinCRev && cRev <= MaxCRev) {
		return domain.DefaultCRev
	}
	return cRev
}

func computeWorkProgress(iss ghIssueDTO) (float64, int) {
	done := len(reCheckedBox.FindAllString(iss.Body, -1))
	total := done + len(reUnchecked.FindAllString(iss.Body, -1))
	if iss.SubIssuesSummary != nil && iss.SubIssuesSummary.Total > 0 {
		subDone := iss.SubIssuesSummary.Completed
		if subDone < 0 {
			subDone = 0
		} else if subDone > iss.SubIssuesSummary.Total {
			subDone = iss.SubIssuesSummary.Total
		}
		done += subDone
		total += iss.SubIssuesSummary.Total
	}
	if total == 0 {
		return 0.0, 0
	}
	ratio := float64(done) / float64(total)
	if ratio > MaxWorkProgressRatio {
		ratio = MaxWorkProgressRatio
	}
	return ratio, done
}

func hasStatusKey(m map[string]struct{}, key string) bool {
	_, ok := m[key]
	return ok
}

func mapNativeStatus(st *ghIssueStatusDTO, workRatio, cRev float64) (domain.TaskStatus, float64, bool) {
	if st == nil {
		return "", 0, false
	}
	cat := strings.ToLower(strings.TrimSpace(st.Category))
	name := strings.ToLower(strings.TrimSpace(st.Name))
	switch {
	case hasStatusKey(cancelledStatusCats, cat) || hasStatusKey(cancelledStatusNames, name):
		return domain.StatusCancelled, 0.0, true
	case cat == "completed" || name == "done":
		return domain.StatusDone, 1.0, true
	case hasStatusKey(inReviewStatusNames, name):
		return domain.StatusInReview, math.Max(workRatio, cRev), true
	case cat == "started" || hasStatusKey(inProgressStatusNames, name):
		return domain.StatusInProgress, math.Max(DefaultInProgressFloor, workRatio), true
	case hasStatusKey(todoStatusCats, cat) || hasStatusKey(todoStatusNames, name):
		return domain.StatusTodo, 0.0, true
	default:
		return "", 0, false
	}
}

func deriveStatusAndProgress(iss ghIssueDTO, cRev float64) (domain.TaskStatus, float64) {
	state := strings.ToLower(strings.TrimSpace(iss.State))
	reason := strings.ToLower(strings.TrimSpace(iss.StateReason))
	if state == "closed" {
		if reason == "not_planned" || reason == "duplicate" {
			return domain.StatusCancelled, 0.0
		}
		return domain.StatusDone, 1.0
	}
	effCRev := normalizeCRev(cRev)
	workRatio, done := computeWorkProgress(iss)
	if st, prog, ok := mapNativeStatus(iss.Status, workRatio, effCRev); ok {
		return st, prog
	}
	if done > 0 {
		return domain.StatusInProgress, workRatio
	}
	return domain.StatusTodo, 0.0
}
