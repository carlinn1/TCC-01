package githubsync

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func newMockEntitiesServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		now := time.Now().UTC()
		switch r.URL.Path {
		case "/repos/org/repo/issues":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"number": 1, "title": "Real issue", "state": "open", "body": "- [ ] step", "user": map[string]string{"login": "alice"}, "html_url": "https://github.com/org/repo/issues/1"},
				{"number": 2, "title": "PR disguised", "state": "open", "pull_request": map[string]string{"url": "https://api.github.com/repos/org/repo/pulls/2"}},
			})
		case "/repos/org/repo/pulls":
			w.Header().Set("X-RateLimit-Remaining", "4500")
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"number": 2, "title": "feat: PR #1", "body": "Closes #1", "state": "closed", "merged_at": now, "user": map[string]string{"login": "bob"}, "created_at": now, "updated_at": now},
			})
		case "/repos/org/repo/pulls/2":
			_ = json.NewEncoder(w).Encode(map[string]any{"merged_by": map[string]string{"login": "carol"}})
		case "/repos/org/repo/pulls/2/reviews":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"user": map[string]string{"login": "dave"}}})
		case "/repos/org/repo/commits":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"sha": "sha1", "html_url": "https://github.com/org/repo/commit/sha1", "author": map[string]string{"login": "bob"}, "commit": map[string]any{"message": "fix: bug #1\nCo-authored-by: Evil <evil@corp.test>\nSigned-off-by: Bob <bob@corp.test>", "author": map[string]any{"date": now}}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestFetchTasksFiltersOutPullRequests(t *testing.T) {
	srv := newMockEntitiesServer(t)
	defer srv.Close()
	cli, _ := NewClient(srv.URL, 5*time.Second)
	tasks, err := cli.FetchTasks(context.Background(), FetchParams{ProjectID: "p1", Repo: RepoRef{Owner: "org", Name: "repo"}})
	if err != nil || len(tasks) != 1 {
		t.Fatalf("expected 1 issue (PR filtered), got err=%v len=%d", err, len(tasks))
	}
	if !tasks[0].NeedsEstimate || tasks[0].OpenedByLogin != "alice" {
		t.Fatalf("unexpected task metadata: %+v", tasks[0])
	}
}

func TestFetchPullRequestsEnriched(t *testing.T) {
	srv := newMockEntitiesServer(t)
	defer srv.Close()
	cli, _ := NewClient(srv.URL, 5*time.Second)
	prs, err := cli.FetchPullRequests(context.Background(), FetchParams{ProjectID: "p1", Repo: RepoRef{Owner: "org", Name: "repo"}}, PageOptions{EnrichDetails: true})
	if err != nil || len(prs.Items) != 1 {
		t.Fatalf("fetch PRs failed: err=%v len=%d", err, len(prs.Items))
	}
	pr := prs.Items[0]
	if pr.MergedByLogin != "carol" || len(pr.Reviewers) != 1 || pr.Reviewers[0] != "dave" {
		t.Fatalf("unexpected PR enrichment: %+v", pr)
	}
	if pr.LinkedIssueNumber == nil || *pr.LinkedIssueNumber != 1 {
		t.Fatalf("expected linked issue #1, got %v", pr.LinkedIssueNumber)
	}
}

func TestFetchCommitsSanitized(t *testing.T) {
	srv := newMockEntitiesServer(t)
	defer srv.Close()
	cli, _ := NewClient(srv.URL, 5*time.Second)
	cms, err := cli.FetchCommitsByBranch(context.Background(), FetchParams{ProjectID: "p1", Repo: RepoRef{Owner: "org", Name: "repo"}}, PageOptions{Branch: "main"})
	if err != nil || len(cms.Items) != 1 {
		t.Fatalf("fetch commits failed: err=%v len=%d", err, len(cms.Items))
	}
	if cms.Items[0].MessageSanitized != "fix: bug #1" {
		t.Fatalf("expected sanitized commit message, got %q", cms.Items[0].MessageSanitized)
	}
}
