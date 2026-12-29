package githubsync

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/governance"
)

var (
	reHTMLComment   = regexp.MustCompile(`(?s)<!--.*?-->`)
	reDetailTrailer = regexp.MustCompile(`(?im)^\s*(co-authored-by|signed-off-by|reviewed-by|acked-by)\s*:.*$`)
	reDetailEmail   = regexp.MustCompile(`(?i)[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}`)
	reDetailJWT     = regexp.MustCompile(`eyJ[a-zA-Z0-9_\-]+\.[a-zA-Z0-9_\-]+\.[a-zA-Z0-9_\-]+`)
)

const (
	MaxPatchLines   = 400
	MaxBodyChars    = 8000
	MaxDetailItems  = 40
)

// DetailComment represents a sanitized issue or PR comment.
type DetailComment struct {
	Author    string    `json:"author"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

// DetailFile represents a single changed file with safely truncated patch.
type DetailFile struct {
	Filename  string `json:"filename"`
	Status    string `json:"status"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Patch     string `json:"patch,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// DetailJob represents a GitHub Actions job summary.
type DetailJob struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
}

// ActivityDetail is the unified read-only payload rendered inside Tática.
type ActivityDetail struct {
	Type        string          `json:"type"`
	ID          string          `json:"id"`
	Title       string          `json:"title"`
	State       string          `json:"state"`
	AuthorLogin string          `json:"author_login"`
	Body        string          `json:"body,omitempty"`
	HTMLURL     string          `json:"html_url,omitempty"`
	CreatedAt   *time.Time      `json:"created_at,omitempty"`
	Labels      []string        `json:"labels,omitempty"`
	Reviewers   []string        `json:"reviewers,omitempty"`
	MergedBy    string          `json:"merged_by,omitempty"`
	Comments    []DetailComment `json:"comments,omitempty"`
	Files       []DetailFile    `json:"files,omitempty"`
	Jobs        []DetailJob     `json:"jobs,omitempty"`
}

func truncatePatch(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	lines := strings.Split(raw, "\n")
	if len(lines) <= MaxPatchLines {
		return raw, false
	}
	return strings.Join(lines[:MaxPatchLines], "\n"), true
}

func sanitizeText(raw string) string {
	return governance.SanitizeCommitMessage(raw, MaxBodyChars)
}

// sanitizeMarkdownBody preserves Markdown newlines/structure while stripping PII trailers,
// emails, tokens, and HTML comments for safe read-only rendering inside Tática.
func sanitizeMarkdownBody(raw string) string {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	s = reHTMLComment.ReplaceAllString(s, "")
	s = reDetailTrailer.ReplaceAllString(s, "")
	s = reDetailEmail.ReplaceAllString(s, "[EMAIL]")
	s = reDetailJWT.ReplaceAllString(s, "[TOKEN]")
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) > MaxBodyChars {
		s = string(runes[:MaxBodyChars])
	}
	return s
}

func mapDetailFiles(raw []struct {
	Filename  string `json:"filename"`
	Status    string `json:"status"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Patch     string `json:"patch"`
}) []DetailFile {
	limit := min(len(raw), MaxDetailItems)
	out := make([]DetailFile, 0, limit)
	for i := 0; i < limit; i++ {
		patch, trunc := truncatePatch(raw[i].Patch)
		out = append(out, DetailFile{
			Filename: raw[i].Filename, Status: raw[i].Status,
			Additions: raw[i].Additions, Deletions: raw[i].Deletions,
			Patch: patch, Truncated: trunc,
		})
	}
	return out
}

func (c *Client) fetchComments(ctx context.Context, p FetchParams, path string) []DetailComment {
	raw, _, err := c.doGetWithMeta(ctx, c.baseURL+path, p.Token)
	if err != nil {
		return nil
	}
	var dto []struct {
		User      ghUserDTO `json:"user"`
		Body      string    `json:"body"`
		CreatedAt time.Time `json:"created_at"`
	}
	if json.Unmarshal(raw, &dto) != nil {
		return nil
	}
	limit := min(len(dto), MaxDetailItems)
	out := make([]DetailComment, 0, limit)
	for i := 0; i < limit; i++ {
		out = append(out, DetailComment{
			Author: dto[i].User.Login, Body: sanitizeMarkdownBody(dto[i].Body), CreatedAt: dto[i].CreatedAt,
		})
	}
	return out
}

// FetchIssueDetail fetches a GitHub issue and its comments for read-only display.
func (c *Client) FetchIssueDetail(ctx context.Context, p FetchParams, number string) (ActivityDetail, error) {
	if err := ValidateRepoRef(p.Repo); err != nil {
		return ActivityDetail{}, err
	}
	path := fmt.Sprintf("/repos/%s/%s/issues/%s", p.Repo.Owner, p.Repo.Name, number)
	raw, _, err := c.doGetWithMeta(ctx, c.baseURL+path, p.Token)
	if err != nil {
		return ActivityDetail{}, err
	}
	var dto struct {
		Title     string     `json:"title"`
		State     string     `json:"state"`
		Body      string     `json:"body"`
		HTMLURL   string     `json:"html_url"`
		CreatedAt *time.Time `json:"created_at"`
		User      ghUserDTO  `json:"user"`
		Labels    []struct{ Name string `json:"name"` } `json:"labels"`
	}
	if err := json.Unmarshal(raw, &dto); err != nil {
		return ActivityDetail{}, err
	}
	labels := make([]string, 0, len(dto.Labels))
	for _, lb := range dto.Labels {
		labels = append(labels, lb.Name)
	}
	return ActivityDetail{
		Type: "ISSUE", ID: number, Title: sanitizeText(dto.Title), State: strings.ToUpper(dto.State),
		AuthorLogin: dto.User.Login, Body: sanitizeMarkdownBody(dto.Body), HTMLURL: dto.HTMLURL,
		CreatedAt: dto.CreatedAt, Labels: labels, Comments: c.fetchComments(ctx, p, path+"/comments?per_page=30"),
	}, nil
}

// FetchPRDetail fetches a GitHub pull request, comments, and changed files.
func (c *Client) FetchPRDetail(ctx context.Context, p FetchParams, number string) (ActivityDetail, error) {
	if err := ValidateRepoRef(p.Repo); err != nil {
		return ActivityDetail{}, err
	}
	path := fmt.Sprintf("/repos/%s/%s/pulls/%s", p.Repo.Owner, p.Repo.Name, number)
	raw, _, err := c.doGetWithMeta(ctx, c.baseURL+path, p.Token)
	if err != nil {
		return ActivityDetail{}, err
	}
	var dto struct {
		Title     string     `json:"title"`
		State     string     `json:"state"`
		Draft     bool       `json:"draft"`
		Body      string     `json:"body"`
		HTMLURL   string     `json:"html_url"`
		CreatedAt *time.Time `json:"created_at"`
		MergedAt  *time.Time `json:"merged_at"`
		User      ghUserDTO  `json:"user"`
		MergedBy  *ghUserDTO `json:"merged_by"`
	}
	if err := json.Unmarshal(raw, &dto); err != nil {
		return ActivityDetail{}, err
	}
	mergedBy := ""
	if dto.MergedBy != nil {
		mergedBy = dto.MergedBy.Login
	}
	var filesDTO []struct {
		Filename  string `json:"filename"`
		Status    string `json:"status"`
		Additions int    `json:"additions"`
		Deletions int    `json:"deletions"`
		Patch     string `json:"patch"`
	}
	if fRaw, _, fErr := c.doGetWithMeta(ctx, c.baseURL+path+"/files?per_page=40", p.Token); fErr == nil {
		_ = json.Unmarshal(fRaw, &filesDTO)
	}
	state := derivePRState(ghPullDTO{State: dto.State, Draft: dto.Draft, MergedAt: dto.MergedAt})
	cPath := fmt.Sprintf("/repos/%s/%s/issues/%s/comments?per_page=30", p.Repo.Owner, p.Repo.Name, number)
	return ActivityDetail{
		Type: "PR", ID: number, Title: sanitizeText(dto.Title), State: state,
		AuthorLogin: dto.User.Login, Body: sanitizeMarkdownBody(dto.Body), HTMLURL: dto.HTMLURL,
		CreatedAt: dto.CreatedAt, MergedBy: mergedBy,
		Comments: c.fetchComments(ctx, p, cPath), Files: mapDetailFiles(filesDTO),
	}, nil
}

// FetchCommitDetail fetches a GitHub commit message and file patches (sanitized).
func (c *Client) FetchCommitDetail(ctx context.Context, p FetchParams, sha string) (ActivityDetail, error) {
	if err := ValidateRepoRef(p.Repo); err != nil {
		return ActivityDetail{}, err
	}
	path := fmt.Sprintf("/repos/%s/%s/commits/%s", p.Repo.Owner, p.Repo.Name, sha)
	raw, _, err := c.doGetWithMeta(ctx, c.baseURL+path, p.Token)
	if err != nil {
		return ActivityDetail{}, err
	}
	var dto struct {
		SHA     string     `json:"sha"`
		HTMLURL string     `json:"html_url"`
		Author  *ghUserDTO `json:"author"`
		Commit  struct {
			Message string `json:"message"`
			Author  struct{ Date *time.Time `json:"date"` } `json:"author"`
		} `json:"commit"`
		Files []struct {
			Filename  string `json:"filename"`
			Status    string `json:"status"`
			Additions int    `json:"additions"`
			Deletions int    `json:"deletions"`
			Patch     string `json:"patch"`
		} `json:"files"`
	}
	if err := json.Unmarshal(raw, &dto); err != nil {
		return ActivityDetail{}, err
	}
	login := ""
	if dto.Author != nil {
		login = dto.Author.Login
	}
	msg := sanitizeMarkdownBody(dto.Commit.Message)
	firstLine := strings.SplitN(msg, "\n", 2)[0]
	short := strings.TrimSpace(firstLine)
	if len([]rune(short)) > 96 {
		short = string([]rune(short)[:96]) + "…"
	}
	return ActivityDetail{
		Type: "COMMIT", ID: dto.SHA, Title: short, State: "COMMIT",
		AuthorLogin: login, Body: msg, HTMLURL: dto.HTMLURL,
		CreatedAt: dto.Commit.Author.Date, Files: mapDetailFiles(dto.Files),
	}, nil
}

// FetchCIRunDetail fetches a GitHub Actions workflow run and its jobs.
func (c *Client) FetchCIRunDetail(ctx context.Context, p FetchParams, runID string) (ActivityDetail, error) {
	if err := ValidateRepoRef(p.Repo); err != nil {
		return ActivityDetail{}, err
	}
	path := fmt.Sprintf("/repos/%s/%s/actions/runs/%s", p.Repo.Owner, p.Repo.Name, runID)
	raw, _, err := c.doGetWithMeta(ctx, c.baseURL+path, p.Token)
	if err != nil {
		return ActivityDetail{}, err
	}
	var dto struct {
		Name         string     `json:"name"`
		Conclusion   string     `json:"conclusion"`
		Status       string     `json:"status"`
		HTMLURL      string     `json:"html_url"`
		RunStartedAt *time.Time `json:"run_started_at"`
	}
	if err := json.Unmarshal(raw, &dto); err != nil {
		return ActivityDetail{}, err
	}
	var jobsDTO struct {
		Jobs []DetailJob `json:"jobs"`
	}
	if jRaw, _, jErr := c.doGetWithMeta(ctx, c.baseURL+path+"/jobs?per_page=30", p.Token); jErr == nil {
		_ = json.Unmarshal(jRaw, &jobsDTO)
	}
	state := dto.Conclusion
	if state == "" {
		state = dto.Status
	}
	return ActivityDetail{
		Type: "CI", ID: runID, Title: sanitizeText(dto.Name), State: strings.ToUpper(state),
		HTMLURL: dto.HTMLURL, CreatedAt: dto.RunStartedAt, Jobs: jobsDTO.Jobs,
	}, nil
}
