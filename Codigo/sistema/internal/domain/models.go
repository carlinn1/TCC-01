package domain

import (
	"errors"
	"fmt"
	"math"
	"time"
)

// TaskStatus represents the lifecycle state of a schedule task.
type TaskStatus string

const (
	StatusTodo       TaskStatus = "TODO"
	StatusInProgress TaskStatus = "IN_PROGRESS"
	StatusInReview   TaskStatus = "IN_REVIEW"
	StatusDone       TaskStatus = "DONE"
	StatusCancelled  TaskStatus = "CANCELLED"

	MaxTitleCodepoints = 120
	DefaultCRev        = 0.80
	DefaultLambda      = 4.0
)

// Project holds tactical schedule parameters and monotonic state version.
type Project struct {
	ID              string  `json:"id"`
	Name            string  `json:"name"`
	TargetDays      float64 `json:"target_days"`
	StateVersion    int64   `json:"state_version"`
	BaselineVersion int64   `json:"baseline_version"`
	CRev            float64 `json:"c_rev"`
	Lambda          float64 `json:"lambda"`
	IconDataURL     string  `json:"icon_data_url,omitempty"`
}

// Task represents a WBS activity with three-point PERT estimates.
type Task struct {
	ID             string     `json:"id"`
	ProjectID      string     `json:"project_id"`
	ExternalKey    string     `json:"external_key"`
	TitleSanitized string     `json:"title_sanitized"`
	TO             float64    `json:"t_o"`
	TM             float64    `json:"t_m"`
	TP             float64    `json:"t_p"`
	ProgressC      float64    `json:"progress_c"`
	Status         TaskStatus `json:"status"`
	NeedsEstimate  bool       `json:"needs_estimate"`
	Labels         []string   `json:"labels,omitempty"`
	Milestone      string     `json:"milestone,omitempty"`
	OpenedByLogin  string     `json:"opened_by_login,omitempty"`
	ClosedByLogin  string     `json:"closed_by_login,omitempty"`
	Assignees      []string   `json:"assignees,omitempty"`
	GitHubURL      string     `json:"github_url,omitempty"`
	OpenedAt       *time.Time `json:"opened_at,omitempty"`
	ClosedAt       *time.Time `json:"closed_at,omitempty"`
	StartedAt      *time.Time `json:"started_at,omitempty"`
	CompletedAt    *time.Time `json:"completed_at,omitempty"`
	ActualDays     *float64   `json:"actual_days,omitempty"`
}

// Dependency represents a Finish-to-Start (FS) edge within a single project.
type Dependency struct {
	ProjectID string `json:"project_id"`
	PredID    string `json:"pred_id"`
	SuccID    string `json:"succ_id"`
}

// Risk represents a discrete Bernoulli risk attached to a task.
type Risk struct {
	ID              string  `json:"id"`
	ProjectID       string  `json:"project_id"`
	TaskID          string  `json:"task_id"`
	ProbP           float64 `json:"prob_p"`
	ImpactDays      float64 `json:"impact_days"`
	IsActive        bool    `json:"is_active"`
	EvidenceEventID string  `json:"evidence_event_id,omitempty"`
}

// ProjectEvent stores minimized, PII-free webhook metadata (RNF02 / GF-07).
type ProjectEvent struct {
	ID          string         `json:"id"`
	ProjectID   string         `json:"project_id"`
	TaskID      string         `json:"task_id,omitempty"`
	DeliveryID  string         `json:"delivery_id"`
	EventType   string         `json:"event_type"`
	PayloadMeta map[string]any `json:"payload_meta"`
	ObservedAt  time.Time      `json:"observed_at"`
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// TruncateCodepoints trims a string to at most maxRunes Unicode codepoints (GF-07).
func TruncateCodepoints(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

func isPositiveFinite(v float64) bool {
	return isFinite(v) && v > 0
}

func isFiniteInRange(v, minVal, maxVal float64) bool {
	return isFinite(v) && v >= minVal && v <= maxVal
}

// ValidateProject enforces domain invariants on project parameters (GF-05).
func ValidateProject(p Project) error {
	nameLen := len([]rune(p.Name))
	if nameLen < 1 || nameLen > 200 {
		return errors.New("project name must have 1..200 characters")
	}
	if !isPositiveFinite(p.TargetDays) {
		return errors.New("target_days must be finite and > 0")
	}
	if !isFiniteInRange(p.CRev, 0.50, 0.95) {
		return errors.New("c_rev must be finite in [0.50, 0.95]")
	}
	if !isPositiveFinite(p.Lambda) {
		return errors.New("lambda must be finite and > 0")
	}
	return nil
}

func validatePERTEstimates(to, tm, tp float64) error {
	if !isPositiveFinite(to) || !isFinite(tm) || !isFinite(tp) {
		return errors.New("PERT estimates must be finite and positive")
	}
	if to > tm || tm > tp {
		return errors.New("PERT estimates must satisfy 0 < t_o <= t_m <= t_p")
	}
	return nil
}

// ValidateTask enforces PERT-Beta invariants including degenerate 0 < t_o == t_m == t_p (GF-05).
func ValidateTask(t Task) error {
	if t.ProjectID == "" || t.ExternalKey == "" {
		return errors.New("task project_id and external_key are required")
	}
	if err := validatePERTEstimates(t.TO, t.TM, t.TP); err != nil {
		return err
	}
	if !isFiniteInRange(t.ProgressC, 0, 1) {
		return errors.New("progress_c must be finite in [0, 1]")
	}
	return nil
}

// ValidateRisk enforces Bernoulli risk invariants (GF-05).
func ValidateRisk(r Risk) error {
	if r.TaskID == "" || r.ProjectID == "" {
		return errors.New("risk project_id and task_id are required")
	}
	if !isFiniteInRange(r.ProbP, 0, 1) {
		return errors.New("prob_p must be finite in [0, 1]")
	}
	if !isFinite(r.ImpactDays) || r.ImpactDays < 0 {
		return errors.New("impact_days must be finite and >= 0")
	}
	return nil
}

// ValidateDAG checks cross-project isolation, self-loops, edge deduplication, and acyclicity via Kahn (GF-03, GF-05).
func ValidateDAG(projectID string, tasks []Task, deps []Dependency) error {
	taskSet, err := buildProjectTaskSet(projectID, tasks)
	if err != nil {
		return err
	}
	adj, inDegree, err := buildDeduplicatedGraph(projectID, taskSet, deps)
	if err != nil {
		return err
	}
	if !isAcyclicKahn(taskSet, adj, inDegree) {
		return errors.New("dependency graph contains a cycle")
	}
	return nil
}

func buildProjectTaskSet(projectID string, tasks []Task) (map[string]struct{}, error) {
	taskSet := make(map[string]struct{}, len(tasks))
	for _, t := range tasks {
		if t.ProjectID != projectID {
			return nil, fmt.Errorf("cross-project task %s detected for project %s", t.ID, projectID)
		}
		taskSet[t.ID] = struct{}{}
	}
	return taskSet, nil
}

func isAcyclicKahn(taskSet map[string]struct{}, adj map[string][]string, inDegree map[string]int) bool {
	queue := collectZeroDegree(taskSet, inDegree)
	visited := 0
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		visited++
		queue = decrementNeighbors(queue, adj[curr], inDegree)
	}
	return visited == len(taskSet)
}

func collectZeroDegree(taskSet map[string]struct{}, inDegree map[string]int) []string {
	queue := make([]string, 0, len(taskSet))
	for id := range taskSet {
		if inDegree[id] == 0 {
			queue = append(queue, id)
		}
	}
	return queue
}

func decrementNeighbors(queue []string, neighbors []string, inDegree map[string]int) []string {
	for _, next := range neighbors {
		inDegree[next]--
		if inDegree[next] == 0 {
			queue = append(queue, next)
		}
	}
	return queue
}

func buildDeduplicatedGraph(projectID string, taskSet map[string]struct{}, deps []Dependency) (map[string][]string, map[string]int, error) {
	adj := make(map[string][]string, len(taskSet))
	inDegree := make(map[string]int, len(taskSet))
	seen := make(map[string]struct{}, len(deps))

	for _, d := range deps {
		if d.ProjectID != projectID {
			return nil, nil, fmt.Errorf("cross-project dependency detected for project %s", projectID)
		}
		if d.PredID == d.SuccID {
			return nil, nil, fmt.Errorf("self-loop dependency on task %s", d.PredID)
		}
		if _, ok := taskSet[d.PredID]; !ok {
			return nil, nil, fmt.Errorf("predecessor task %s not in project %s", d.PredID, projectID)
		}
		if _, ok := taskSet[d.SuccID]; !ok {
			return nil, nil, fmt.Errorf("successor task %s not in project %s", d.SuccID, projectID)
		}
		edgeKey := d.PredID + "->" + d.SuccID
		if _, dup := seen[edgeKey]; dup {
			continue
		}
		seen[edgeKey] = struct{}{}
		adj[d.PredID] = append(adj[d.PredID], d.SuccID)
		inDegree[d.SuccID]++
	}
	return adj, inDegree, nil
}
