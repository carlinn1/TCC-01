package githubsync

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

const (
	MaxBoardDescRunes = 300

	mutationUpdateDraft          = `mutation UpdateDraft($draftIssueId:ID!,$title:String!,$body:String){updateProjectV2DraftIssue(input:{draftIssueId:$draftIssueId,title:$title,body:$body}){draftIssue{id title body}}}`
	mutationUpdateDraftTitleOnly = `mutation UpdateDraft($draftIssueId:ID!,$title:String!){updateProjectV2DraftIssue(input:{draftIssueId:$draftIssueId,title:$title}){draftIssue{id title body}}}`
	mutationUpdateIssue          = `mutation UpdateIssue($id:ID!,$title:String!,$body:String){updateIssue(input:{id:$id,title:$title,body:$body}){issue{id number title body url}}}`
	mutationUpdateIssueTitleOnly = `mutation UpdateIssue($id:ID!,$title:String!){updateIssue(input:{id:$id,title:$title}){issue{id number title body url}}}`
	mutationDeleteItem  = `mutation DeleteItem($projectId:ID!,$itemId:ID!){deleteProjectV2Item(input:{projectId:$projectId,itemId:$itemId}){deletedItemId}}`
	mutationArchiveItem = `mutation ArchiveItem($projectId:ID!,$itemId:ID!){archiveProjectV2Item(input:{projectId:$projectId,itemId:$itemId}){item{id}}}`
	mutationConvertItem = `mutation ConvertDraft($itemId:ID!,$repositoryId:ID!){convertProjectV2DraftIssueItemToIssue(input:{itemId:$itemId,repositoryId:$repositoryId}){item{id content{__typename ...on Issue{id number title body state url}}}}}`
	mutationUpdateBoard = `mutation UpdateBoard($projectId:ID!,$title:String,$shortDescription:String,$closed:Boolean){updateProjectV2(input:{projectId:$projectId,title:$title,shortDescription:$shortDescription,closed:$closed}){projectV2{id number title url shortDescription closed}}}`
	mutationUnlinkBoard = `mutation UnlinkBoard($projectId:ID!,$repositoryId:ID!){unlinkProjectV2FromRepository(input:{projectId:$projectId,repositoryId:$repositoryId}){repository{id}}}`
	mutationUpdateField = `mutation UpdateStatusField($fieldId:ID!,$name:String!,$options:[ProjectV2SingleSelectFieldOptionInput!]!){updateProjectV2Field(input:{fieldId:$fieldId,name:$name,singleSelectOptions:$options}){projectV2Field{...on ProjectV2SingleSelectField{id name options{id name color description}}}}}`
)

var validOptionColors = map[string]struct{}{
	"GRAY": {}, "BLUE": {}, "GREEN": {}, "YELLOW": {},
	"ORANGE": {}, "RED": {}, "PINK": {}, "PURPLE": {},
}

// isValidStatusColor checks whether color is accepted by GitHub Projects v2 single-select options.
func isValidStatusColor(color string) bool {
	_, ok := validOptionColors[strings.ToUpper(strings.TrimSpace(color))]
	return ok
}

// UpdateDraftParams groups inputs for editing a DraftIssue card (nil Body preserves existing body).
type UpdateDraftParams struct {
	DraftIssueID, Title, Token string
	Body                       *string
}

// UpdateIssueParams groups inputs for editing a repository Issue (nil Body preserves existing body).
type UpdateIssueParams struct {
	IssueNodeID, Title, Token string
	Body                      *string
}

// ItemMutationParams groups inputs for delete/archive card operations.
type ItemMutationParams struct{ ProjectID, ItemID, Token string }

// ConvertDraftParams groups inputs for converting a DraftIssue item into a real repository Issue.
type ConvertDraftParams struct{ ItemID, RepositoryID, Token string }

// ConvertedIssue describes the repository Issue produced by converting a DraftIssue.
type ConvertedIssue struct {
	ItemID, IssueNodeID, Title, Body, State, URL string
	Number                                       int
}

// UpdateBoardParams groups inputs for editing board metadata or closing a board.
type UpdateBoardParams struct {
	ProjectID, Token string
	Title            *string
	ShortDescription *string
	Closed           *bool
}

// StatusOptionInput describes a Status column sent to updateProjectV2Field (never includes option ID).
type StatusOptionInput struct {
	Name        string `json:"name"`
	Color       string `json:"color"`
	Description string `json:"description"`
}

// UpdateColumnsParams groups inputs for updating Status single-select columns.
type UpdateColumnsParams struct {
	FieldID, FieldName, Token string
	Options                   []StatusOptionInput
}

// UpdateDraftIssue updates a DraftIssue title and optional body with control/bidi sanitization.
func (c *ProjectsClient) UpdateDraftIssue(ctx context.Context, p UpdateDraftParams) (string, *string, error) {
	title := SanitizeDraftText(p.Title, MaxBoardTitleRunes)
	if title == "" {
		return "", nil, errors.New("title is required")
	}
	query, vars := mutationUpdateDraftTitleOnly, map[string]any{"draftIssueId": p.DraftIssueID, "title": title}
	var outBody *string
	if p.Body != nil {
		clean := SanitizeDraftText(*p.Body, MaxDraftBodyRunes)
		query = mutationUpdateDraft
		vars["body"] = clean
		outBody = &clean
	}
	_, err := c.doGraphQL(ctx, gqlCall{Token: p.Token, Query: query, Vars: vars})
	return title, outBody, err
}

// UpdateIssue updates a repository Issue title and optional body with control/bidi sanitization.
func (c *ProjectsClient) UpdateIssue(ctx context.Context, p UpdateIssueParams) (string, *string, error) {
	title := SanitizeDraftText(p.Title, MaxBoardTitleRunes)
	if title == "" {
		return "", nil, errors.New("title is required")
	}
	query, vars := mutationUpdateIssueTitleOnly, map[string]any{"id": p.IssueNodeID, "title": title}
	var outBody *string
	if p.Body != nil {
		clean := SanitizeDraftText(*p.Body, MaxDraftBodyRunes)
		query = mutationUpdateIssue
		vars["body"] = clean
		outBody = &clean
	}
	_, err := c.doGraphQL(ctx, gqlCall{Token: p.Token, Query: query, Vars: vars})
	return title, outBody, err
}

// DeleteItem removes a card from a GitHub Project v2 board (deletes DraftIssue permanently).
func (c *ProjectsClient) DeleteItem(ctx context.Context, p ItemMutationParams) error {
	_, err := c.doGraphQL(ctx, gqlCall{Token: p.Token, Query: mutationDeleteItem, Vars: map[string]any{"projectId": p.ProjectID, "itemId": p.ItemID}})
	return err
}

// ArchiveItem archives a completed card on a GitHub Project v2 board.
func (c *ProjectsClient) ArchiveItem(ctx context.Context, p ItemMutationParams) error {
	_, err := c.doGraphQL(ctx, gqlCall{Token: p.Token, Query: mutationArchiveItem, Vars: map[string]any{"projectId": p.ProjectID, "itemId": p.ItemID}})
	return err
}

// ConvertDraftToIssue promotes a DraftIssue board item into a real repository Issue.
func (c *ProjectsClient) ConvertDraftToIssue(ctx context.Context, p ConvertDraftParams) (ConvertedIssue, error) {
	res, err := c.doGraphQL(ctx, gqlCall{Token: p.Token, Query: mutationConvertItem, Vars: map[string]any{"itemId": p.ItemID, "repositoryId": p.RepositoryID}})
	if err != nil {
		return ConvertedIssue{}, err
	}
	var parsed struct {
		ConvertProjectV2DraftIssueItemToIssue struct {
			Item struct {
				ID      string
				Content struct {
					ID, Title, Body, State, URL string
					Number                      int
				}
			}
		}
	}
	if err := json.Unmarshal(res.data, &parsed); err != nil {
		return ConvertedIssue{}, err
	}
	item := parsed.ConvertProjectV2DraftIssueItemToIssue.Item
	if item.Content.Number <= 0 {
		return ConvertedIssue{}, errors.New("failed to parse converted issue metadata")
	}
	return ConvertedIssue{
		ItemID: item.ID, IssueNodeID: item.Content.ID, Number: item.Content.Number,
		Title: item.Content.Title, Body: item.Content.Body, State: item.Content.State, URL: item.Content.URL,
	}, nil
}

// UpdateBoard updates board title, short description, or closed state.
func (c *ProjectsClient) UpdateBoard(ctx context.Context, p UpdateBoardParams) (AvailableBoard, error) {
	vars, err := buildUpdateBoardVars(p)
	if err != nil {
		return AvailableBoard{}, err
	}
	res, err := c.doGraphQL(ctx, gqlCall{Token: p.Token, Query: mutationUpdateBoard, Vars: vars})
	if err != nil {
		return AvailableBoard{}, err
	}
	var parsed struct {
		UpdateProjectV2 struct {
			ProjectV2 struct {
				ID               string `json:"id"`
				Number           int    `json:"number"`
				Title            string `json:"title"`
				URL              string `json:"url"`
				ShortDescription string `json:"shortDescription"`
				Closed           bool   `json:"closed"`
			} `json:"projectV2"`
		} `json:"updateProjectV2"`
	}
	if err := json.Unmarshal(res.data, &parsed); err != nil || parsed.UpdateProjectV2.ProjectV2.ID == "" {
		return AvailableBoard{}, errors.New("failed to parse updated project")
	}
	b := parsed.UpdateProjectV2.ProjectV2
	return AvailableBoard{ID: b.ID, Number: b.Number, Title: b.Title, ShortDescription: b.ShortDescription, URL: b.URL, Closed: b.Closed}, nil
}

func buildUpdateBoardVars(p UpdateBoardParams) (map[string]any, error) {
	vars := map[string]any{"projectId": p.ProjectID}
	if p.Title != nil {
		clean := SanitizeDraftText(*p.Title, MaxBoardTitleRunes)
		if clean == "" {
			return nil, errors.New("board title is required")
		}
		vars["title"] = clean
	}
	if p.ShortDescription != nil {
		vars["shortDescription"] = SanitizeDraftText(*p.ShortDescription, MaxBoardDescRunes)
	}
	if p.Closed != nil {
		vars["closed"] = *p.Closed
	}
	return vars, nil
}

// UnlinkBoard disconnects a GitHub Project v2 board from a repository.
func (c *ProjectsClient) UnlinkBoard(ctx context.Context, p LinkProjectParams) error {
	_, err := c.doGraphQL(ctx, gqlCall{Token: p.Token, Query: mutationUnlinkBoard, Vars: map[string]any{"projectId": p.ProjectID, "repositoryId": p.RepositoryID}})
	return err
}

// UpdateStatusColumns replaces single-select options on the Status field and returns newly assigned option IDs.
func (c *ProjectsClient) UpdateStatusColumns(ctx context.Context, p UpdateColumnsParams) ([]StatusOption, error) {
	sanitized, err := sanitizeColumnInputs(p.Options)
	if err != nil {
		return nil, err
	}
	fieldName := SanitizeDraftText(p.FieldName, 50)
	if fieldName == "" {
		fieldName = "Status"
	}
	res, err := c.doGraphQL(ctx, gqlCall{Token: p.Token, Query: mutationUpdateField, Vars: map[string]any{"fieldId": p.FieldID, "name": fieldName, "options": sanitized}})
	if err != nil {
		return nil, err
	}
	var parsed struct {
		UpdateProjectV2Field struct {
			ProjectV2Field struct{ Options []StatusOption }
		}
	}
	if err := json.Unmarshal(res.data, &parsed); err != nil {
		return nil, err
	}
	return parsed.UpdateProjectV2Field.ProjectV2Field.Options, nil
}

func sanitizeColumnInputs(opts []StatusOptionInput) ([]StatusOptionInput, error) {
	if len(opts) == 0 {
		return nil, errors.New("at least one status column is required")
	}
	out := make([]StatusOptionInput, 0, len(opts))
	for _, opt := range opts {
		name := SanitizeDraftText(opt.Name, 50)
		if name == "" {
			return nil, errors.New("column name is required")
		}
		color := strings.ToUpper(strings.TrimSpace(opt.Color))
		if !isValidStatusColor(color) {
			color = "GRAY"
		}
		out = append(out, StatusOptionInput{Name: name, Color: color, Description: SanitizeDraftText(opt.Description, 120)})
	}
	return out, nil
}
