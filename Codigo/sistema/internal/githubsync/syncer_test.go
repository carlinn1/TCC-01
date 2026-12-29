package githubsync

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/carlinn1/tcc-sistema/internal/domain"
)

func fetchTasksFromFixture(t *testing.T, body string, cRev float64) []domain.Task {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	cli, err := NewClient(srv.URL, 0)
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}
	tasks, err := cli.FetchTasks(context.Background(), FetchParams{
		ProjectID: "p1", Repo: RepoRef{Owner: "carlinn1", Name: "TCC-01"}, CRev: cRev,
	})
	if err != nil {
		t.Fatalf("FetchTasks failed: %v", err)
	}
	return tasks
}

func assertTaskState(t *testing.T, got domain.Task, wantStatus domain.TaskStatus, wantProg float64) {
	t.Helper()
	if got.Status != wantStatus || math.Abs(got.ProgressC-wantProg) > 1e-9 {
		t.Fatalf("issue %s: expected %s/%.2f, got %s/%.4f", got.ExternalKey, wantStatus, wantProg, got.Status, got.ProgressC)
	}
}

func TestGitHubSyncerExtractsCheckboxesAndNotPlanned(t *testing.T) {
	tasks := fetchTasksFromFixture(t, `[
		{"number":10,"title":"Implementar API","state":"open","body":"- [x] A\n- [x] B\n- [x] C\n- [ ] D"},
		{"number":11,"title":"Descartada","state":"closed","state_reason":"not_planned","body":""},
		{"number":12,"title":"Concluida","state":"closed","state_reason":"completed","body":""}
	]`, 0)
	if len(tasks) != 3 {
		t.Fatalf("expected 3 tasks, got %d", len(tasks))
	}
	assertTaskState(t, tasks[0], domain.StatusInProgress, 0.75)
	assertTaskState(t, tasks[1], domain.StatusCancelled, 0.0)
	assertTaskState(t, tasks[2], domain.StatusDone, 1.0)
	if len(tasks[0].ID) != 36 || tasks[0].ID != deterministicTaskUUID("p1", 10) {
		t.Fatalf("expected deterministic 36-char UUID for PG16 tasks.id, got %q", tasks[0].ID)
	}
}

func TestFetchTasksNativeStatusTodoBacklogDraft(t *testing.T) {
	tasks := fetchTasksFromFixture(t, `[
		{"number":1,"title":"Backlog","state":"open","body":"- [ ] Critério 1\n- [ ] Critério 2","status":{"id":2,"name":"Backlog","category":"backlog"}},
		{"number":2,"title":"Todo","state":"open","body":"- [ ] Item","status":{"id":3,"name":"Todo","category":"unstarted"}},
		{"number":3,"title":"Draft","state":"open","body":"- [ ] Rascunho","status":{"id":1,"name":"Draft","category":"backlog"}}
	]`, 0)
	if len(tasks) != 3 {
		t.Fatalf("expected 3 tasks, got %d", len(tasks))
	}
	for _, tk := range tasks {
		assertTaskState(t, tk, domain.StatusTodo, 0.0)
	}
}

func TestFetchTasksNativeStatusInProgressAndSubIssues(t *testing.T) {
	tasks := fetchTasksFromFixture(t, `[
		{"number":20,"title":"Floor","state":"open","body":"","status":{"id":4,"name":"In progress","category":"started"}},
		{"number":21,"title":"Checkboxes","state":"open","body":"- [x] A\n- [x] B\n- [x] C\n- [ ] D","status":{"id":4,"name":"In progress","category":"started"}},
		{"number":22,"title":"SubIssues","state":"open","body":"","status":{"id":4,"name":"In progress","category":"started"},"sub_issues_summary":{"completed":2,"total":4,"percent_completed":50}}
	]`, 0)
	if len(tasks) != 3 {
		t.Fatalf("expected 3 tasks, got %d", len(tasks))
	}
	assertTaskState(t, tasks[0], domain.StatusInProgress, DefaultInProgressFloor)
	assertTaskState(t, tasks[1], domain.StatusInProgress, 0.75)
	assertTaskState(t, tasks[2], domain.StatusInProgress, 0.50)
}

func TestFetchTasksNativeStatusInReviewUsesCRev(t *testing.T) {
	tasks := fetchTasksFromFixture(t, `[
		{"number":30,"title":"PR em revisao","state":"open","body":"- [x] A\n- [ ] B","status":{"id":5,"name":"In review","category":"started"}}
	]`, 0.85)
	if len(tasks) != 1 {
		t.Fatalf("expected 1 task, got %d", len(tasks))
	}
	assertTaskState(t, tasks[0], domain.StatusInReview, 0.85)
}

func TestFetchTasksFallbackWithoutStatusAndClosedStates(t *testing.T) {
	tasks := fetchTasksFromFixture(t, `[
		{"number":40,"title":"Sem status 3/4","state":"open","body":"- [x] A\n- [x] B\n- [x] C\n- [ ] D"},
		{"number":41,"title":"Sem status 0/2","state":"open","body":"- [ ] A\n- [ ] B"},
		{"number":42,"title":"Closed completed","state":"closed","state_reason":"completed","body":""},
		{"number":43,"title":"Closed not planned","state":"closed","state_reason":"not_planned","body":""}
	]`, 0)
	if len(tasks) != 4 {
		t.Fatalf("expected 4 tasks, got %d", len(tasks))
	}
	assertTaskState(t, tasks[0], domain.StatusInProgress, 0.75)
	assertTaskState(t, tasks[1], domain.StatusTodo, 0.0)
	assertTaskState(t, tasks[2], domain.StatusDone, 1.0)
	assertTaskState(t, tasks[3], domain.StatusCancelled, 0.0)
}

func TestFetchTasksFailClosedEdges(t *testing.T) {
	tasks := fetchTasksFromFixture(t, `[
		{"number":50,"title":"Not planned precedence","state":"open","status":{"id":9,"name":"Not planned","category":"completed"}},
		{"number":51,"title":"Open done","state":"open","status":{"id":6,"name":"Done","category":"completed"}},
		{"number":52,"title":"Unknown status fallback","state":"open","body":"- [ ] A\n- [ ] B","status":{"id":99,"name":"Custom X","category":"custom"}},
		{"number":53,"title":"SubIssues overflow","state":"open","status":{"id":4,"name":"In progress","category":"started"},"sub_issues_summary":{"completed":10,"total":4,"percent_completed":250}},
		{"number":54,"title":"SubIssues negative","state":"open","status":{"id":4,"name":"In progress","category":"started"},"sub_issues_summary":{"completed":-3,"total":4,"percent_completed":-75}},
		{"number":55,"title":"4/4 capped","state":"open","body":"- [x] A\n- [x] B\n- [x] C\n- [x] D","status":{"id":4,"name":"In progress","category":"started"}}
	]`, 0)
	if len(tasks) != 6 {
		t.Fatalf("expected 6 tasks, got %d", len(tasks))
	}
	assertTaskState(t, tasks[0], domain.StatusCancelled, 0.0)
	assertTaskState(t, tasks[1], domain.StatusDone, 1.0)
	assertTaskState(t, tasks[2], domain.StatusTodo, 0.0)
	assertTaskState(t, tasks[3], domain.StatusInProgress, MaxWorkProgressRatio)
	assertTaskState(t, tasks[4], domain.StatusInProgress, DefaultInProgressFloor)
	assertTaskState(t, tasks[5], domain.StatusInProgress, MaxWorkProgressRatio)
}

func TestFetchTasksInvalidCRevFallsBackToDefault(t *testing.T) {
	fixture := `[{"number":60,"title":"In review","state":"open","status":{"id":5,"name":"In review","category":"started"}}]`
	for _, badCRev := range []float64{math.NaN(), math.Inf(1), 0.10, 0.99} {
		tasks := fetchTasksFromFixture(t, fixture, badCRev)
		assertTaskState(t, tasks[0], domain.StatusInReview, domain.DefaultCRev)
	}
}

func TestValidateRepoRefRejectsPathTraversal(t *testing.T) {
	if err := ValidateRepoRef(RepoRef{Owner: "../etc", Name: "passwd"}); err == nil {
		t.Fatal("path traversal must be rejected (CWE-22)")
	}
	if _, err := NewClient("http://evil.example.com", 0); err == nil {
		t.Fatal("non-github non-loopback baseURL must be rejected (CWE-918)")
	}
}
