package domain

import (
	"math"
	"time"
)

// GitEventInput carries minimized, PII-free webhook fields for state transitions (GF-06, GF-07).
type GitEventInput struct {
	EventType    string
	Action       string
	StateReason  string
	IsDraft      bool
	IsMerged     bool
	HasPendingPR bool
	CheckedCount int
	TotalCount   int
	ObservedAt   time.Time
}

// TransitionResult summarizes the side effects of applying a GitHub/CI event.
type TransitionResult struct {
	Task           Task
	RecordedEvent  string
	NeedsRecalc    bool
	AlertCandidate bool
}

// ApplyGitEvent applies the hybrid progress and state transition table from DIRETRIZES_DOMINIO.md (GF-06).
func ApplyGitEvent(task Task, ev GitEventInput, cRev float64) TransitionResult {
	if !isFinite(cRev) || cRev < 0.50 || cRev > 0.95 {
		cRev = DefaultCRev
	}
	switch ev.EventType {
	case "issues":
		return applyIssueEvent(task, ev)
	case "pull_request":
		return applyPREvent(task, ev, cRev)
	case "check_suite", "workflow_run":
		if ev.Action == "failure" {
			return TransitionResult{
				Task:           task,
				RecordedEvent:  "CI_FAILURE",
				NeedsRecalc:    true,
				AlertCandidate: true,
			}
		}
	}
	return TransitionResult{Task: task, RecordedEvent: ev.EventType + ":" + ev.Action}
}

func applyIssueEvent(task Task, ev GitEventInput) TransitionResult {
	switch ev.Action {
	case "assigned":
		if task.StartedAt == nil && !ev.ObservedAt.IsZero() {
			ts := ev.ObservedAt.UTC()
			task.StartedAt = &ts
		}
		task.Status = StatusInProgress
		task.ProgressC = computeChecklistProgress(task.ProgressC, ev.CheckedCount, ev.TotalCount)
		return TransitionResult{Task: task, RecordedEvent: "ISSUE_ASSIGNED", NeedsRecalc: true}

	case "edited":
		if task.Status == StatusDone || task.Status == StatusCancelled {
			return TransitionResult{Task: task, RecordedEvent: "ISSUE_EDITED_IGNORED"}
		}
		task.Status = StatusInProgress
		task.ProgressC = computeChecklistProgress(task.ProgressC, ev.CheckedCount, ev.TotalCount)
		return TransitionResult{Task: task, RecordedEvent: "ISSUE_EDITED", NeedsRecalc: true}

	case "closed":
		return applyIssueClosed(task, ev)

	case "reopened":
		task.Status = StatusInProgress
		task.ProgressC = math.Min(task.ProgressC, 0.50)
		task.CompletedAt = nil
		task.ActualDays = nil
		return TransitionResult{Task: task, RecordedEvent: "ISSUE_REOPENED", NeedsRecalc: true}
	}
	return TransitionResult{Task: task, RecordedEvent: "issues:" + ev.Action}
}

func applyIssueClosed(task Task, ev GitEventInput) TransitionResult {
	if ev.StateReason == "not_planned" || ev.StateReason == "duplicate" {
		task.Status = StatusCancelled
		return TransitionResult{Task: task, RecordedEvent: "ISSUE_CANCELLED", NeedsRecalc: true}
	}
	if ev.HasPendingPR {
		return TransitionResult{Task: task, RecordedEvent: "ISSUE_CLOSED_PENDING_PR", NeedsRecalc: false}
	}
	task.Status = StatusDone
	task.ProgressC = 1.0
	consolidateCompletion(&task, ev.ObservedAt)
	return TransitionResult{Task: task, RecordedEvent: "ISSUE_COMPLETED", NeedsRecalc: true}
}

func applyPREvent(task Task, ev GitEventInput, cRev float64) TransitionResult {
	switch ev.Action {
	case "opened":
		if ev.IsDraft {
			task.Status = StatusInProgress
			task.ProgressC = math.Max(task.ProgressC, 0.50)
			return TransitionResult{Task: task, RecordedEvent: "PR_DRAFT_OPENED", NeedsRecalc: true}
		}
		task.Status = StatusInReview
		task.ProgressC = math.Max(task.ProgressC, cRev)
		return TransitionResult{Task: task, RecordedEvent: "PR_READY_FOR_REVIEW", NeedsRecalc: true}

	case "ready_for_review":
		task.Status = StatusInReview
		task.ProgressC = math.Max(task.ProgressC, cRev)
		return TransitionResult{Task: task, RecordedEvent: "PR_READY_FOR_REVIEW", NeedsRecalc: true}

	case "closed":
		if ev.IsMerged {
			task.Status = StatusDone
			task.ProgressC = 1.0
			consolidateCompletion(&task, ev.ObservedAt)
			return TransitionResult{Task: task, RecordedEvent: "PR_MERGED", NeedsRecalc: true}
		}
		task.Status = StatusInProgress
		task.ProgressC = math.Min(task.ProgressC, 0.50)
		return TransitionResult{Task: task, RecordedEvent: "PR_ABANDONED", NeedsRecalc: true, AlertCandidate: true}
	}
	return TransitionResult{Task: task, RecordedEvent: "pull_request:" + ev.Action}
}

func computeChecklistProgress(current float64, checked, total int) float64 {
	if total <= 0 {
		return current
	}
	if checked < 0 {
		checked = 0
	}
	if checked > total {
		checked = total
	}
	ratio := float64(checked) / float64(total)
	if ratio > 0.75 {
		return 0.75
	}
	return ratio
}

func consolidateCompletion(task *Task, observedAt time.Time) {
	if observedAt.IsZero() {
		return
	}
	ts := observedAt.UTC()
	task.CompletedAt = &ts
	if task.StartedAt == nil || ts.Before(*task.StartedAt) {
		return
	}
	days := ts.Sub(*task.StartedAt).Hours() / 24.0
	task.ActualDays = &days
}
