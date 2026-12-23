package domain

import (
	"math"
	"testing"
	"time"
)

func TestValidateTaskAndDegeneratePERT(t *testing.T) {
	valid := Task{ID: "t1", ProjectID: "p1", ExternalKey: "#1", TO: 5, TM: 5, TP: 5, ProgressC: 0}
	if err := ValidateTask(valid); err != nil {
		t.Fatalf("degenerate PERT (5,5,5) must be valid, got: %v", err)
	}
	if err := ValidateTask(Task{ProjectID: "p1", ExternalKey: "#2", TO: math.NaN(), TM: 3, TP: 5}); err == nil {
		t.Fatal("NaN must be rejected")
	}
	if err := ValidateTask(Task{ProjectID: "p1", ExternalKey: "#3", TO: 1, TM: 3, TP: math.Inf(1)}); err == nil {
		t.Fatal("Inf must be rejected")
	}
	if got := TruncateCodepoints("áéíóú12345", 5); got != "áéíóú" {
		t.Fatalf("expected 5 Unicode codepoints, got %q", got)
	}
}

func TestValidateDAGRejectsCycleSelfLoopAndCrossProject(t *testing.T) {
	tasks := []Task{
		{ID: "t1", ProjectID: "p1"},
		{ID: "t2", ProjectID: "p1"},
	}
	// Valid DAG with duplicate edge (GF-05)
	dups := []Dependency{
		{ProjectID: "p1", PredID: "t1", SuccID: "t2"},
		{ProjectID: "p1", PredID: "t1", SuccID: "t2"},
	}
	if err := ValidateDAG("p1", tasks, dups); err != nil {
		t.Fatalf("valid DAG with duplicate edge should pass: %v", err)
	}

	// Cycle
	cyclic := []Dependency{
		{ProjectID: "p1", PredID: "t1", SuccID: "t2"},
		{ProjectID: "p1", PredID: "t2", SuccID: "t1"},
	}
	if err := ValidateDAG("p1", tasks, cyclic); err == nil {
		t.Fatal("expected cycle error")
	}

	// Self-loop
	if err := ValidateDAG("p1", tasks, []Dependency{{ProjectID: "p1", PredID: "t1", SuccID: "t1"}}); err == nil {
		t.Fatal("expected self-loop error")
	}

	// Cross-project dependency (GF-03)
	if err := ValidateDAG("p1", tasks, []Dependency{{ProjectID: "p2", PredID: "t1", SuccID: "t2"}}); err == nil {
		t.Fatal("expected cross-project error")
	}
}

func TestApplyGitEventPRTransitions(t *testing.T) {
	base := Task{ID: "t1", ProjectID: "p1", Status: StatusTodo, ProgressC: 0}
	res := ApplyGitEvent(base, GitEventInput{EventType: "pull_request", Action: "ready_for_review"}, 0.80)
	if res.Task.Status != StatusInReview || res.Task.ProgressC != 0.80 {
		t.Fatalf("expected IN_REVIEW/0.80, got %+v", res.Task)
	}
	res = ApplyGitEvent(res.Task, GitEventInput{EventType: "pull_request", Action: "closed", IsMerged: false}, 0.80)
	if res.Task.Status != StatusInProgress || res.Task.ProgressC > 0.50 || res.RecordedEvent != "PR_ABANDONED" {
		t.Fatalf("unexpected PR_ABANDONED transition: %+v", res)
	}
}

func TestApplyGitEventIssueTransitions(t *testing.T) {
	now := time.Date(2027, 4, 1, 12, 0, 0, 0, time.UTC)
	base := Task{ID: "t1", ProjectID: "p1", Status: StatusTodo, ProgressC: 0}

	res := ApplyGitEvent(base, GitEventInput{EventType: "issues", Action: "edited", TotalCount: 0}, 0.80)
	if res.Task.ProgressC != 0 || res.Task.Status != StatusInProgress {
		t.Fatalf("unexpected result on zero checklist: %+v", res.Task)
	}
	resPending := ApplyGitEvent(res.Task, GitEventInput{EventType: "issues", Action: "closed", StateReason: "completed", HasPendingPR: true, ObservedAt: now}, 0.80)
	if resPending.Task.Status == StatusDone {
		t.Fatal("task with pending PR must not transition to DONE")
	}
	resCancel := ApplyGitEvent(res.Task, GitEventInput{EventType: "issues", Action: "closed", StateReason: "not_planned"}, 0.80)
	if resCancel.Task.Status != StatusCancelled || resCancel.Task.ProgressC == 1.0 {
		t.Fatalf("unexpected CANCELLED transition: %+v", resCancel.Task)
	}
}
