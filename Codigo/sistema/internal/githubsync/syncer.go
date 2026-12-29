package githubsync

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/domain"
)

const (
	DefaultGitHubAPIBase = "https://api.github.com"
	MaxGitHubBodyBytes   = 2 << 20 // 2 MiB
	DefaultSyncTimeout   = 15 * time.Second
)

var (
	reSafeSegment = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,100}$`)
	reCheckedBox  = regexp.MustCompile(`(?m)^\s*[-*]\s*\[[xX]\]`)
	reUnchecked   = regexp.MustCompile(`(?m)^\s*[-*]\s*\[\s\]`)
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

type ghIssueDTO struct {
	Number      int    `json:"number"`
	Title       string `json:"title"`
	State       string `json:"state"`
	StateReason string `json:"state_reason"`
	Body        string `json:"body"`
	HTMLURL     string `json:"html_url"`
	CreatedAt   *time.Time `json:"created_at"`
	ClosedAt    *time.Time `json:"closed_at"`
	PullRequest *struct {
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
}

// FetchTasks retrieves GitHub issues and maps them to sanitized domain.Task entries (zero PII).
func (c *Client) FetchTasks(ctx context.Context, p FetchParams) ([]domain.Task, error) {
	if err := ValidateRepoRef(p.Repo); err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues?state=all&per_page=50", c.baseURL, p.Repo.Owner, p.Repo.Name)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "gdg-tcc2-syncer")
	if strings.TrimSpace(p.Token) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(p.Token))
	}
	raw, err := c.doGet(req)
	if err != nil {
		return nil, err
	}
	return mapIssuesToTasks(p.ProjectID, raw)
}

func (c *Client) doGet(req *http.Request) ([]byte, error) {
	resp, err := c.httpCli.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("github api status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, MaxGitHubBodyBytes))
}

func deterministicTaskUUID(projectID string, issueNum int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:gh-issue:%d", projectID, issueNum)))
	sum[6] = (sum[6] & 0x0f) | 0x50 // version 5
	sum[8] = (sum[8] & 0x3f) | 0x80 // RFC 4122 variant
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

func mapIssuesToTasks(projectID string, raw []byte) ([]domain.Task, error) {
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
		status, prog := deriveStatusAndProgress(iss)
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
		out = append(out, domain.Task{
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
		})
	}
	return out, nil
}

func deriveStatusAndProgress(iss ghIssueDTO) (domain.TaskStatus, float64) {
	if iss.State == "closed" {
		if iss.StateReason == "not_planned" || iss.StateReason == "duplicate" {
			return domain.StatusCancelled, 0.0
		}
		return domain.StatusDone, 1.0
	}
	checked := len(reCheckedBox.FindAllString(iss.Body, -1))
	unchecked := len(reUnchecked.FindAllString(iss.Body, -1))
	total := checked + unchecked
	if total == 0 {
		return domain.StatusTodo, 0.0
	}
	ratio := float64(checked) / float64(total)
	if ratio > 0.75 {
		ratio = 0.75
	}
	return domain.StatusInProgress, ratio
}
