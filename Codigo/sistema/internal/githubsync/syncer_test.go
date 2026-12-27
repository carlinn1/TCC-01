package githubsync

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/carlinn1/tcc-sistema/internal/domain"
)

func TestGitHubSyncerExtractsCheckboxesAndNotPlanned(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"number":10,"title":"Implementar API","state":"open","body":"- [x] A\n- [x] B\n- [x] C\n- [ ] D"},
			{"number":11,"title":"Descartada","state":"closed","state_reason":"not_planned","body":""},
			{"number":12,"title":"Concluida","state":"closed","state_reason":"completed","body":""}
		]`))
	}))
	defer srv.Close()

	cli, err := NewClient(srv.URL, 0)
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}
	tasks, err := cli.FetchTasks(context.Background(), FetchParams{
		ProjectID: "p1", Repo: RepoRef{Owner: "carlinn1", Name: "TCC-01"},
	})
	if err != nil || len(tasks) != 3 {
		t.Fatalf("FetchTasks failed: err=%v len=%d", err, len(tasks))
	}
	if tasks[0].Status != domain.StatusInProgress || tasks[0].ProgressC != 0.75 {
		t.Fatalf("expected IN_PROGRESS/0.75, got %+v", tasks[0])
	}
	if tasks[1].Status != domain.StatusCancelled || tasks[1].ProgressC != 0.0 {
		t.Fatalf("expected CANCELLED/0.0 for not_planned, got %+v", tasks[1])
	}
	if tasks[2].Status != domain.StatusDone || tasks[2].ProgressC != 1.0 {
		t.Fatalf("expected DONE/1.0 for completed, got %+v", tasks[2])
	}
	if len(tasks[0].ID) != 36 || tasks[0].ID != deterministicTaskUUID("p1", 10) {
		t.Fatalf("expected deterministic 36-char UUID for PG16 tasks.id, got %q", tasks[0].ID)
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
