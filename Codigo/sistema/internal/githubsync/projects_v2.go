package githubsync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
)

const (
	ErrCodeInsufficientScopes  = "INSUFFICIENT_SCOPES"
	ErrCodeOrgPolicyBlocked    = "GITHUB_ORG_POLICY_BLOCKED"
	ErrCodePermissionDenied    = "GITHUB_PERMISSION_DENIED"
	ErrCodeNotConnected        = "GITHUB_NOT_CONNECTED"
	ErrCodeRateLimited         = "RATE_LIMITED"
	ErrCodePartialBoardCreated = "PARTIAL_BOARD_CREATED"
	MaxBoardTitleRunes         = 120
	MaxDraftBodyRunes          = 4000
)

var reGraphQLID = regexp.MustCompile(`^[A-Za-z0-9_=-]{1,128}$`)

// ProjectsError represents a structured error from GitHub GraphQL Projects v2 operations.
type ProjectsError struct {
	Code, Message, BoardID, BoardURL string
	StatusCode, BoardNumber          int
	OAuthScopes                      []string
}

func (e *ProjectsError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Message)
	}
	return e.Code
}

// ValidateGraphQLID ensures opaque node/field/option IDs contain only safe characters.
func ValidateGraphQLID(id string) bool { return reGraphQLID.MatchString(strings.TrimSpace(id)) }

// SanitizeDraftText strips ASCII control chars (except \n/\t) and Unicode invisible/bidi controls.
func SanitizeDraftText(raw string, maxRunes int) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if !isDisallowedControlRune(r) {
			b.WriteRune(r)
		}
	}
	cleaned := strings.TrimSpace(b.String())
	if maxRunes <= 0 {
		return cleaned
	}
	runes := []rune(cleaned)
	if len(runes) > maxRunes {
		return strings.TrimSpace(string(runes[:maxRunes]))
	}
	return cleaned
}

func isDisallowedControlRune(r rune) bool {
	if r == '\n' || r == '\t' {
		return false
	}
	if r < 0x20 || r == 0x7f {
		return true
	}
	return isBidiOrFormatRune(r)
}

func isBidiOrFormatRune(r rune) bool {
	inBidi := (r >= 0x200B && r <= 0x200F) || (r >= 0x202A && r <= 0x202E)
	inIsolate := (r >= 0x2066 && r <= 0x2069) || r == 0xFEFF
	return inBidi || inIsolate || unicode.Is(unicode.Cf, r)
}

// ParseOAuthScopes parses GitHub's X-OAuth-Scopes header into normalized lowercase tokens.
func ParseOAuthScopes(hdr string) []string {
	if strings.TrimSpace(hdr) == "" {
		return nil
	}
	parts := strings.Split(hdr, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(strings.ToLower(p)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// HasScope returns true if scopes contains target (case-insensitive).
func HasScope(scopes []string, target string) bool {
	t := strings.ToLower(strings.TrimSpace(target))
	for _, s := range scopes {
		if strings.ToLower(strings.TrimSpace(s)) == t {
			return true
		}
	}
	return false
}

// StatusOption represents a single column option in a Projects v2 Status field.
type StatusOption struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Color       string `json:"color,omitempty"`
	Description string `json:"description,omitempty"`
}

// BoardItem represents an Issue, PullRequest, or DraftIssue card on a board.
type BoardItem struct {
	ID             string   `json:"id"`
	Type           string   `json:"type"`
	UpdatedAt      string   `json:"updated_at,omitempty"`
	StatusOptionID string   `json:"status_option_id,omitempty"`
	StatusName     string   `json:"status_name,omitempty"`
	ContentID      string   `json:"content_id,omitempty"`
	ContentType    string   `json:"content_type"`
	ContentNumber  int      `json:"content_number,omitempty"`
	Title          string   `json:"title"`
	Body           string   `json:"body,omitempty"`
	State          string   `json:"state,omitempty"`
	HTMLURL        string   `json:"html_url,omitempty"`
	Labels         []string `json:"labels,omitempty"`
	Assignees      []string `json:"assignees,omitempty"`
	IsDraft        bool     `json:"is_draft,omitempty"`
	Merged         bool     `json:"merged,omitempty"`
}

// BoardSummary describes a linked GitHub Project v2 with columns and cards.
type BoardSummary struct {
	ID               string         `json:"id"`
	Number           int            `json:"number"`
	Title            string         `json:"title"`
	URL              string         `json:"url"`
	Closed           bool           `json:"closed"`
	ShortDescription string         `json:"short_description,omitempty"`
	StatusFieldID    string         `json:"status_field_id,omitempty"`
	StatusFieldName  string         `json:"status_field_name,omitempty"`
	Columns          []StatusOption `json:"columns"`
	Items            []BoardItem    `json:"items"`
	HasNextItems     bool           `json:"has_next_items"`
}

// RepoProjectsResult contains repository ownership metadata and linked boards.
type RepoProjectsResult struct {
	RepositoryID    string         `json:"repository_id"`
	NameWithOwner   string         `json:"name_with_owner"`
	OwnerType       string         `json:"owner_type"`
	OwnerID         string         `json:"owner_id"`
	OwnerLogin      string         `json:"owner_login"`
	HasNextProjects bool           `json:"has_next_projects"`
	Projects        []BoardSummary `json:"boards"`
	OAuthScopes     []string       `json:"-"`
	HasScopesHeader bool           `json:"-"`
}

// AvailableBoard describes an owner/viewer project eligible to link.
type AvailableBoard struct {
	ID               string `json:"id"`
	Number           int    `json:"number"`
	Title            string `json:"title"`
	ShortDescription string `json:"short_description,omitempty"`
	URL              string `json:"url"`
	Closed           bool   `json:"closed"`
}

// CreateProjectParams groups inputs for creating and linking a project board.
type CreateProjectParams struct{ OwnerID, RepositoryID, Title, Token string }

// LinkProjectParams groups inputs for linking an existing board to a repository.
type LinkProjectParams struct{ ProjectID, RepositoryID, Token string }

// AvailableQueryParams groups inputs for listing unlinked owner/viewer boards.
type AvailableQueryParams struct{ OwnerType, OwnerLogin, Token string }

// AddIssueParams groups inputs for adding an existing Issue or PR to a board.
type AddIssueParams struct {
	Repo      RepoRef
	ProjectID string
	Number    int
	Token     string
}

// AddDraftParams groups inputs for adding a DraftIssue card to a board.
type AddDraftParams struct{ ProjectID, Title, Body, Token string }

// MoveItemParams groups inputs for moving a card between Status columns.
type MoveItemParams struct{ ProjectID, ItemID, FieldID, OptionID, Token string }

type gqlCall struct {
	Token, Query string
	Vars         map[string]any
}

type gqlExecResult struct {
	data            json.RawMessage
	scopes          []string
	hasScopesHeader bool
}

// ProjectsClient executes hardened GraphQL requests against GitHub Projects v2.
type ProjectsClient struct {
	baseURL string
	httpCli *http.Client
}

// NewProjectsClient constructs a GraphQL client enforcing anti-SSRF and no cross-host redirects.
func NewProjectsClient(baseURL string, timeout time.Duration) (*ProjectsClient, error) {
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
	return &ProjectsClient{baseURL: strings.TrimRight(baseURL, "/"), httpCli: cli}, nil
}

func (c *ProjectsClient) doGraphQL(ctx context.Context, call gqlCall) (gqlExecResult, error) {
	payload, err := json.Marshal(map[string]any{"query": call.Query, "variables": call.Vars})
	if err != nil {
		return gqlExecResult{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/graphql", bytes.NewReader(payload))
	if err != nil {
		return gqlExecResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+call.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "tatica-projects-v2/1.0")
	resp, err := c.httpCli.Do(req)
	if err != nil {
		return gqlExecResult{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	return parseGraphQLResponse(resp)
}

func parseGraphQLResponse(resp *http.Response) (gqlExecResult, error) {
	hasScopes := resp.Header.Values("X-OAuth-Scopes") != nil
	scopes := ParseOAuthScopes(resp.Header.Get("X-OAuth-Scopes"))
	out := gqlExecResult{scopes: scopes, hasScopesHeader: hasScopes}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxGitHubBodyBytes+1))
	if err != nil {
		return out, err
	}
	if len(raw) > MaxGitHubBodyBytes {
		return out, errors.New("github graphql response exceeded max allowed bytes")
	}
	if statusErr := checkHTTPStatus(resp, scopes, hasScopes); statusErr != nil {
		return out, statusErr
	}
	var env struct {
		Data   json.RawMessage `json:"data"`
		Errors []gqlError      `json:"errors"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return out, fmt.Errorf("invalid github graphql json (status %d)", resp.StatusCode)
	}
	if len(env.Errors) > 0 {
		return out, classifyGraphQLErrors(env.Errors, scopes, hasScopes)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return out, fmt.Errorf("github graphql status %d", resp.StatusCode)
	}
	out.data = env.Data
	return out, nil
}

type gqlError struct{ Type, Message string }

func checkHTTPStatus(resp *http.Response, scopes []string, hasScopes bool) error {
	switch resp.StatusCode {
	case http.StatusTooManyRequests:
		return &ProjectsError{Code: ErrCodeRateLimited, Message: "github rate limit exceeded", StatusCode: resp.StatusCode, OAuthScopes: scopes}
	case http.StatusUnauthorized:
		return &ProjectsError{Code: ErrCodeInsufficientScopes, Message: "github token rejected or expired", StatusCode: resp.StatusCode, OAuthScopes: scopes}
	case http.StatusForbidden:
		if resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != "" {
			return &ProjectsError{Code: ErrCodeRateLimited, Message: "github rate limit exceeded", StatusCode: http.StatusTooManyRequests, OAuthScopes: scopes}
		}
		if hasScopes && !HasScope(scopes, "project") && !HasScope(scopes, "read:project") {
			return &ProjectsError{Code: ErrCodeInsufficientScopes, Message: "missing project scope", StatusCode: http.StatusForbidden, OAuthScopes: scopes}
		}
		return &ProjectsError{Code: ErrCodePermissionDenied, Message: "github access forbidden", StatusCode: http.StatusForbidden, OAuthScopes: scopes}
	}
	return nil
}

func classifyGraphQLErrors(errs []gqlError, scopes []string, hasScopes bool) error {
	first := errs[0]
	msgLower := strings.ToLower(first.Message)
	errType := strings.ToUpper(strings.TrimSpace(first.Type))
	if errType == "RATE_LIMITED" || strings.Contains(msgLower, "rate limit") {
		return &ProjectsError{Code: ErrCodeRateLimited, Message: "github graphql rate limit exceeded", StatusCode: http.StatusTooManyRequests, OAuthScopes: scopes}
	}
	if strings.Contains(msgLower, "saml") || strings.Contains(msgLower, "oauth app access restrictions") {
		return &ProjectsError{Code: ErrCodeOrgPolicyBlocked, Message: "organization SAML or OAuth policy blocked access", StatusCode: http.StatusForbidden, OAuthScopes: scopes}
	}
	if errType == "INSUFFICIENT_SCOPES" {
		return &ProjectsError{Code: ErrCodeInsufficientScopes, Message: "github token lacks project scope", StatusCode: http.StatusForbidden, OAuthScopes: scopes}
	}
	if errType == "FORBIDDEN" {
		if hasScopes && HasScope(scopes, "project") {
			return &ProjectsError{Code: ErrCodePermissionDenied, Message: "github permission denied for this resource", StatusCode: http.StatusForbidden, OAuthScopes: scopes}
		}
		return &ProjectsError{Code: ErrCodeInsufficientScopes, Message: "github token lacks required project scope", StatusCode: http.StatusForbidden, OAuthScopes: scopes}
	}
	return fmt.Errorf("github graphql error (%s): %s", errType, first.Message)
}

const (
	queryRepoProjects       = `query RepoProjects($owner:String!,$name:String!,$firstProjects:Int=10,$firstItems:Int=100){repository(owner:$owner,name:$name){id nameWithOwner owner{__typename id login} projectsV2(first:$firstProjects){pageInfo{hasNextPage} nodes{id number title url closed shortDescription fields(first:20){nodes{...on ProjectV2SingleSelectField{id name options{id name color description}}}} items(first:$firstItems){pageInfo{hasNextPage} nodes{id type updatedAt statusValue:fieldValueByName(name:"Status"){...on ProjectV2ItemFieldSingleSelectValue{field{...on ProjectV2SingleSelectField{id name}} optionId name}} fieldValues(first:10){nodes{...on ProjectV2ItemFieldSingleSelectValue{field{...on ProjectV2SingleSelectField{id name}} optionId name}}} content{__typename ...on Issue{id number title body state url labels(first:10){nodes{name}} assignees(first:5){nodes{login}}} ...on PullRequest{id number title state url isDraft merged} ...on DraftIssue{id title body}}}}}}} rateLimit{cost remaining resetAt}}`
	queryOrgProjects        = `query OrgProjects($login:String!){organization(login:$login){projectsV2(first:20){nodes{id number title url closed}}}}`
	queryViewerProjects     = `query ViewerProjects{viewer{projectsV2(first:20){nodes{id number title url closed}}}}`
	queryResolveContentNode = `query ResolveContentNode($owner:String!,$name:String!,$number:Int!){repository(owner:$owner,name:$name){issueOrPullRequest(number:$number){__typename ...on Issue{id} ...on PullRequest{id}}}}`
	mutationCreateProject   = `mutation CreateProject($ownerId:ID!,$title:String!){createProjectV2(input:{ownerId:$ownerId,title:$title}){projectV2{id number title url}}}`
	mutationLinkProject     = `mutation LinkProject($projectId:ID!,$repositoryId:ID!){linkProjectV2ToRepository(input:{projectId:$projectId,repositoryId:$repositoryId}){repository{id nameWithOwner}}}`
	mutationAddItem         = `mutation AddItem($projectId:ID!,$contentId:ID!){addProjectV2ItemById(input:{projectId:$projectId,contentId:$contentId}){item{id}}}`
	mutationAddDraft        = `mutation AddDraft($projectId:ID!,$title:String!,$body:String){addProjectV2DraftIssue(input:{projectId:$projectId,title:$title,body:$body}){projectItem{id}}}`
	mutationMoveItem        = `mutation MoveItem($projectId:ID!,$itemId:ID!,$fieldId:ID!,$optionId:String!){updateProjectV2ItemFieldValue(input:{projectId:$projectId,itemId:$itemId,fieldId:$fieldId,value:{singleSelectOptionId:$optionId}}){projectV2Item{id}}}`
)

type rawSelectVal struct {
	Field    *struct{ ID, Name string } `json:"field"`
	OptionID string                     `json:"optionId"`
	Name     string                     `json:"name"`
}

type rawItemContent struct {
	TypeName  string `json:"__typename"`
	ID        string `json:"id"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	State     string `json:"state"`
	URL       string `json:"url"`
	Number    int    `json:"number"`
	IsDraft   bool   `json:"isDraft"`
	Merged    bool   `json:"merged"`
	Labels    struct{ Nodes []struct{ Name string } }
	Assignees struct{ Nodes []struct{ Login string } }
}

type rawProjectItem struct {
	ID          string          `json:"id"`
	Type        string          `json:"type"`
	UpdatedAt   string          `json:"updatedAt"`
	StatusValue *rawSelectVal   `json:"statusValue"`
	FieldValues struct{ Nodes []rawSelectVal }
	Content     *rawItemContent `json:"content"`
}

type rawProjectNode struct {
	ID, Title, URL, ShortDescription string
	Number                           int
	Closed                           bool
	Fields                           struct {
		Nodes []struct {
			ID, Name string
			Options  []StatusOption
		}
	}
	Items struct {
		PageInfo struct{ HasNextPage bool }
		Nodes    []rawProjectItem
	}
}

// ListRepoProjects resolves repository owner metadata and linked Projects v2 boards.
func (c *ProjectsClient) ListRepoProjects(ctx context.Context, repo RepoRef, token string) (RepoProjectsResult, error) {
	if err := ValidateRepoRef(repo); err != nil {
		return RepoProjectsResult{}, err
	}
	res, err := c.doGraphQL(ctx, gqlCall{Token: token, Query: queryRepoProjects, Vars: map[string]any{"owner": repo.Owner, "name": repo.Name, "firstProjects": 10, "firstItems": 100}})
	out := RepoProjectsResult{OAuthScopes: res.scopes, HasScopesHeader: res.hasScopesHeader}
	if err != nil {
		return out, err
	}
	var parsed struct {
		Repository *struct {
			ID, NameWithOwner string
			Owner             struct {
				TypeName string `json:"__typename"`
				ID       string `json:"id"`
				Login    string `json:"login"`
			}
			ProjectsV2 struct {
				PageInfo struct{ HasNextPage bool }
				Nodes    []rawProjectNode
			}
		}
	}
	if err := json.Unmarshal(res.data, &parsed); err != nil {
		return out, err
	}
	if parsed.Repository == nil {
		return out, errors.New("repository not found on github")
	}
	return buildRepoProjectsResult(parsed.Repository.ID, parsed.Repository.NameWithOwner, parsed.Repository.Owner.TypeName, parsed.Repository.Owner.ID, parsed.Repository.Owner.Login, parsed.Repository.ProjectsV2.PageInfo.HasNextPage, parsed.Repository.ProjectsV2.Nodes, res), nil
}

func buildRepoProjectsResult(repoID, nameWithOwner, ownerType, ownerID, ownerLogin string, hasNext bool, nodes []rawProjectNode, res gqlExecResult) RepoProjectsResult {
	out := RepoProjectsResult{
		RepositoryID: repoID, NameWithOwner: nameWithOwner, OwnerType: ownerType, OwnerID: ownerID, OwnerLogin: ownerLogin,
		HasNextProjects: hasNext, Projects: make([]BoardSummary, 0, len(nodes)), OAuthScopes: res.scopes, HasScopesHeader: res.hasScopesHeader,
	}
	for _, n := range nodes {
		if n.ID != "" {
			out.Projects = append(out.Projects, mapProjectNode(n))
		}
	}
	return out
}

func mapProjectNode(n rawProjectNode) BoardSummary {
	statusID, statusName, cols := pickStatusField(n)
	items := make([]BoardItem, 0, len(n.Items.Nodes))
	for _, it := range n.Items.Nodes {
		if it.ID != "" {
			items = append(items, mapProjectItem(it, statusID))
		}
	}
	return BoardSummary{ID: n.ID, Number: n.Number, Title: n.Title, URL: n.URL, Closed: n.Closed, ShortDescription: n.ShortDescription, StatusFieldID: statusID, StatusFieldName: statusName, Columns: cols, Items: items, HasNextItems: n.Items.PageInfo.HasNextPage}
}

func pickStatusField(n rawProjectNode) (string, string, []StatusOption) {
	var fallbackID, fallbackName string
	var fallbackCols []StatusOption
	for _, f := range n.Fields.Nodes {
		if f.ID == "" || len(f.Options) == 0 {
			continue
		}
		if strings.EqualFold(f.Name, "Status") {
			return f.ID, f.Name, f.Options
		}
		if fallbackID == "" {
			fallbackID, fallbackName, fallbackCols = f.ID, f.Name, f.Options
		}
	}
	if fallbackCols == nil {
		fallbackCols = []StatusOption{}
	}
	return fallbackID, fallbackName, fallbackCols
}

func mapProjectItem(it rawProjectItem, statusFieldID string) BoardItem {
	optID, optName := resolveItemStatus(it, statusFieldID)
	bi := BoardItem{ID: it.ID, Type: it.Type, UpdatedAt: it.UpdatedAt, StatusOptionID: optID, StatusName: optName, ContentType: it.Type}
	if it.Content == nil {
		return bi
	}
	c := it.Content
	bi.ContentID, bi.ContentType, bi.ContentNumber = c.ID, c.TypeName, c.Number
	bi.Title, bi.Body, bi.State, bi.HTMLURL = c.Title, c.Body, c.State, c.URL
	bi.IsDraft, bi.Merged = c.IsDraft, c.Merged
	for _, lb := range c.Labels.Nodes {
		bi.Labels = append(bi.Labels, lb.Name)
	}
	for _, as := range c.Assignees.Nodes {
		bi.Assignees = append(bi.Assignees, as.Login)
	}
	return bi
}

func resolveItemStatus(it rawProjectItem, statusFieldID string) (string, string) {
	if it.StatusValue != nil && it.StatusValue.OptionID != "" {
		return it.StatusValue.OptionID, it.StatusValue.Name
	}
	for _, fv := range it.FieldValues.Nodes {
		if statusFieldID != "" && fv.Field != nil && fv.Field.ID == statusFieldID && fv.OptionID != "" {
			return fv.OptionID, fv.Name
		}
	}
	return "", ""
}

// CreateAndLinkProject creates a new GitHub Project v2 and links it to the repository.
func (c *ProjectsClient) CreateAndLinkProject(ctx context.Context, p CreateProjectParams) (AvailableBoard, error) {
	title := SanitizeDraftText(p.Title, MaxBoardTitleRunes)
	if title == "" {
		return AvailableBoard{}, errors.New("board title is required")
	}
	res, err := c.doGraphQL(ctx, gqlCall{Token: p.Token, Query: mutationCreateProject, Vars: map[string]any{"ownerId": p.OwnerID, "title": title}})
	if err != nil {
		return AvailableBoard{}, err
	}
	var created struct {
		CreateProjectV2 struct{ ProjectV2 AvailableBoard }
	}
	if err := json.Unmarshal(res.data, &created); err != nil || created.CreateProjectV2.ProjectV2.ID == "" {
		return AvailableBoard{}, errors.New("failed to parse created project")
	}
	board := created.CreateProjectV2.ProjectV2
	if err := c.LinkProjectToRepo(ctx, LinkProjectParams{ProjectID: board.ID, RepositoryID: p.RepositoryID, Token: p.Token}); err != nil {
		return board, &ProjectsError{Code: ErrCodePartialBoardCreated, Message: "board created on github but failed to link to repository", StatusCode: http.StatusBadGateway, BoardID: board.ID, BoardNumber: board.Number, BoardURL: board.URL}
	}
	return board, nil
}

// LinkProjectToRepo links an existing GitHub Project v2 to a repository node ID.
func (c *ProjectsClient) LinkProjectToRepo(ctx context.Context, p LinkProjectParams) error {
	_, err := c.doGraphQL(ctx, gqlCall{Token: p.Token, Query: mutationLinkProject, Vars: map[string]any{"projectId": p.ProjectID, "repositoryId": p.RepositoryID}})
	return err
}

// AvailableBoardsResult carries unlinked boards along with observed OAuth scope metadata.
type AvailableBoardsResult struct {
	Boards          []AvailableBoard
	OAuthScopes     []string
	HasScopesHeader bool
}

// ListAvailableProjects lists owner/viewer projects eligible to link (never cached per project).
func (c *ProjectsClient) ListAvailableProjects(ctx context.Context, p AvailableQueryParams) (AvailableBoardsResult, error) {
	query, vars := queryViewerProjects, map[string]any{}
	if p.OwnerType == "Organization" {
		query, vars = queryOrgProjects, map[string]any{"login": p.OwnerLogin}
	}
	res, err := c.doGraphQL(ctx, gqlCall{Token: p.Token, Query: query, Vars: vars})
	out := AvailableBoardsResult{Boards: []AvailableBoard{}, OAuthScopes: res.scopes, HasScopesHeader: res.hasScopesHeader}
	if err != nil {
		return out, err
	}
	if p.OwnerType == "Organization" {
		var parsed struct{ Organization *struct{ ProjectsV2 struct{ Nodes []AvailableBoard } } }
		if json.Unmarshal(res.data, &parsed) == nil && parsed.Organization != nil {
			out.Boards = parsed.Organization.ProjectsV2.Nodes
		}
		return out, nil
	}
	var parsed struct{ Viewer struct{ ProjectsV2 struct{ Nodes []AvailableBoard } } }
	if json.Unmarshal(res.data, &parsed) == nil {
		out.Boards = parsed.Viewer.ProjectsV2.Nodes
	}
	return out, nil
}

// AddIssueOrPRItem resolves a repository Issue/PR number to its node ID and adds it to the board.
func (c *ProjectsClient) AddIssueOrPRItem(ctx context.Context, p AddIssueParams) (string, error) {
	if err := ValidateRepoRef(p.Repo); err != nil {
		return "", err
	}
	nodeRes, err := c.doGraphQL(ctx, gqlCall{Token: p.Token, Query: queryResolveContentNode, Vars: map[string]any{"owner": p.Repo.Owner, "name": p.Repo.Name, "number": p.Number}})
	if err != nil {
		return "", err
	}
	var nodeData struct{ Repository *struct{ IssueOrPullRequest *struct{ ID string } } }
	if json.Unmarshal(nodeRes.data, &nodeData) != nil || nodeData.Repository == nil || nodeData.Repository.IssueOrPullRequest == nil || nodeData.Repository.IssueOrPullRequest.ID == "" {
		return "", errors.New("issue or pull request not found")
	}
	addRes, err := c.doGraphQL(ctx, gqlCall{Token: p.Token, Query: mutationAddItem, Vars: map[string]any{"projectId": p.ProjectID, "contentId": nodeData.Repository.IssueOrPullRequest.ID}})
	if err != nil {
		return "", err
	}
	var addData struct{ AddProjectV2ItemByID struct{ Item struct{ ID string } } }
	if json.Unmarshal(addRes.data, &addData) != nil || addData.AddProjectV2ItemByID.Item.ID == "" {
		return "", errors.New("failed to add item to project")
	}
	return addData.AddProjectV2ItemByID.Item.ID, nil
}

// AddDraftItem adds a sanitized DraftIssue directly to a GitHub Project v2 board.
func (c *ProjectsClient) AddDraftItem(ctx context.Context, p AddDraftParams) (string, error) {
	cleanTitle := SanitizeDraftText(p.Title, MaxBoardTitleRunes)
	if cleanTitle == "" {
		return "", errors.New("draft title is required")
	}
	cleanBody := SanitizeDraftText(p.Body, MaxDraftBodyRunes)
	addRes, err := c.doGraphQL(ctx, gqlCall{Token: p.Token, Query: mutationAddDraft, Vars: map[string]any{"projectId": p.ProjectID, "title": cleanTitle, "body": cleanBody}})
	if err != nil {
		return "", err
	}
	var addData struct{ AddProjectV2DraftIssue struct{ ProjectItem struct{ ID string } } }
	if json.Unmarshal(addRes.data, &addData) != nil || addData.AddProjectV2DraftIssue.ProjectItem.ID == "" {
		return "", errors.New("failed to create draft issue on project")
	}
	return addData.AddProjectV2DraftIssue.ProjectItem.ID, nil
}

// UpdateItemStatus moves a board item to another Status single-select option.
func (c *ProjectsClient) UpdateItemStatus(ctx context.Context, p MoveItemParams) error {
	_, err := c.doGraphQL(ctx, gqlCall{Token: p.Token, Query: mutationMoveItem, Vars: map[string]any{"projectId": p.ProjectID, "itemId": p.ItemID, "fieldId": p.FieldID, "optionId": p.OptionID}})
	return err
}
