package githubsync

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestProjectsV2CardAndBoardMutations(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-OAuth-Scopes", "repo, project")
		var body struct{ Query string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		seen = append(seen, body.Query)
		writeMockMutationResponse(w, body.Query)
	}))
	defer srv.Close()

	cli, _ := NewProjectsClient(srv.URL, 2*time.Second)
	ctx := context.Background()

	draftBody := "x"
	if title, gotBody, err := cli.UpdateDraftIssue(ctx, UpdateDraftParams{DraftIssueID: "DI_1", Title: "A\u200bB", Body: &draftBody, Token: "t"}); err != nil || title != "AB" || gotBody == nil || *gotBody != "x" {
		t.Fatalf("unexpected draft update: title=%q body=%v err=%v", title, gotBody, err)
	}
	if _, gotBody, err := cli.UpdateIssue(ctx, UpdateIssueParams{IssueNodeID: "I_1", Title: "Fix", Body: nil, Token: "t"}); err != nil || gotBody != nil {
		t.Fatalf("unexpected title-only issue update: body=%v err=%v", gotBody, err)
	}
	if strings.Contains(seen[len(seen)-1], "body:$body") {
		t.Fatalf("title-only UpdateIssue must not send body field: %s", seen[len(seen)-1])
	}
	if err := cli.DeleteItem(ctx, ItemMutationParams{ProjectID: "PVT_1", ItemID: "PVTI_1", Token: "t"}); err != nil {
		t.Fatalf("delete failed: %v", err)
	}
	if err := cli.ArchiveItem(ctx, ItemMutationParams{ProjectID: "PVT_1", ItemID: "PVTI_1", Token: "t"}); err != nil {
		t.Fatalf("archive failed: %v", err)
	}
	conv, err := cli.ConvertDraftToIssue(ctx, ConvertDraftParams{ItemID: "PVTI_1", RepositoryID: "R_1", Token: "t"})
	if err != nil || conv.Number != 99 || conv.IssueNodeID != "I_99" {
		t.Fatalf("unexpected convert result: %+v err=%v", conv, err)
	}
	closed := true
	title := "Renamed"
	shortDesc := "Resumo do quadro"
	if upd, err := cli.UpdateBoard(ctx, UpdateBoardParams{ProjectID: "PVT_1", Title: &title, ShortDescription: &shortDesc, Closed: &closed, Token: "t"}); err != nil || !upd.Closed || upd.ShortDescription != "Resumo do quadro" {
		t.Fatalf("unexpected board update: %+v err=%v", upd, err)
	}
	if err := cli.UnlinkBoard(ctx, LinkProjectParams{ProjectID: "PVT_1", RepositoryID: "R_1", Token: "t"}); err != nil {
		t.Fatalf("unlink failed: %v", err)
	}
	opts, err := cli.UpdateStatusColumns(ctx, UpdateColumnsParams{FieldID: "F_1", FieldName: "Status", Token: "t", Options: []StatusOptionInput{{Name: "A fazer", Color: "BLUE"}, {Name: "Concluído", Color: "INVALID"}}})
	if err != nil || len(opts) != 2 || opts[0].ID != "new_todo" {
		t.Fatalf("unexpected column update: %+v err=%v", opts, err)
	}
	if len(seen) != 8 {
		t.Fatalf("expected 8 graphql mutations, got %d", len(seen))
	}
}

func writeMockMutationResponse(w http.ResponseWriter, query string) {
	switch {
	case strings.Contains(query, "updateProjectV2DraftIssue"):
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"updateProjectV2DraftIssue": map[string]any{"draftIssue": map[string]any{"id": "DI_1"}}}})
	case strings.Contains(query, "updateIssue"):
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"updateIssue": map[string]any{"issue": map[string]any{"id": "I_1", "number": 10}}}})
	case strings.Contains(query, "deleteProjectV2Item"):
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"deleteProjectV2Item": map[string]any{"deletedItemId": "PVTI_1"}}})
	case strings.Contains(query, "archiveProjectV2Item"):
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"archiveProjectV2Item": map[string]any{"item": map[string]any{"id": "PVTI_1"}}}})
	case strings.Contains(query, "convertProjectV2DraftIssueItemToIssue"):
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"convertProjectV2DraftIssueItemToIssue": map[string]any{"item": map[string]any{
			"id":      "PVTI_1",
			"content": map[string]any{"id": "I_99", "number": 99, "title": "Converted", "body": "Body", "state": "OPEN", "url": "https://github.com/o/r/issues/99"},
		}}}})
	case strings.Contains(query, "updateProjectV2Field"):
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"updateProjectV2Field": map[string]any{"projectV2Field": map[string]any{"options": []map[string]any{
			{"id": "new_todo", "name": "A fazer", "color": "BLUE"},
			{"id": "new_done", "name": "Concluído", "color": "GREEN"},
		}}}}})
	case strings.Contains(query, "updateProjectV2"):
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"updateProjectV2": map[string]any{"projectV2": map[string]any{"id": "PVT_1", "number": 1, "title": "Renamed", "shortDescription": "Resumo do quadro", "url": "https://github.com/u/p/1", "closed": true}}}})
	case strings.Contains(query, "unlinkProjectV2FromRepository"):
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"unlinkProjectV2FromRepository": map[string]any{"repository": map[string]any{"id": "R_1"}}}})
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}
