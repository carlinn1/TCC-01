package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/githubsync"
)

type enrichedBoardItem struct {
	githubsync.BoardItem
	TaskID        string  `json:"task_id,omitempty"`
	Progress      float64 `json:"progress,omitempty"`
	TO            float64 `json:"t_o,omitempty"`
	TM            float64 `json:"t_m,omitempty"`
	TP            float64 `json:"t_p,omitempty"`
	NeedsEstimate bool    `json:"needs_estimate,omitempty"`
	HasTask       bool    `json:"has_task"`
}

type enrichedBoard struct {
	githubsync.BoardSummary
	Items []enrichedBoardItem `json:"items"`
}

func (s *Server) taskIndexByNumber(ctx context.Context, projectID string) (map[string]domain.Task, error) {
	out := make(map[string]domain.Task)
	if s.pg != nil {
		if err := s.mergePGTasks(ctx, projectID, out); err != nil {
			return nil, err
		}
		return out, nil
	}
	s.store.mu.RLock()
	for _, t := range s.store.tasks[projectID] {
		k := strings.TrimSpace(t.ExternalKey)
		if _, exists := out[k]; !exists {
			out[k] = t
		}
	}
	s.store.mu.RUnlock()
	return out, nil
}

func (s *Server) mergePGTasks(ctx context.Context, projectID string, dst map[string]domain.Task) error {
	rows, err := s.pg.ListTasks(ctx, projectID)
	if err != nil {
		return err
	}
	for _, t := range rows {
		dst[strings.TrimSpace(t.ExternalKey)] = t
	}
	return nil
}

func enrichBoards(boards []githubsync.BoardSummary, tasksByKey map[string]domain.Task) []enrichedBoard {
	out := make([]enrichedBoard, 0, len(boards))
	for _, b := range boards {
		items := make([]enrichedBoardItem, 0, len(b.Items))
		for _, it := range b.Items {
			items = append(items, enrichBoardItem(it, tasksByKey))
		}
		out = append(out, enrichedBoard{BoardSummary: b, Items: items})
	}
	return out
}

func enrichBoardItem(it githubsync.BoardItem, tasksByKey map[string]domain.Task) enrichedBoardItem {
	ei := enrichedBoardItem{BoardItem: it}
	if it.ContentType != "Issue" || it.ContentNumber <= 0 {
		return ei
	}
	t, ok := tasksByKey[fmt.Sprintf("#%d", it.ContentNumber)]
	if !ok {
		return ei
	}
	ei.HasTask, ei.TaskID, ei.Progress = true, t.ID, t.ProgressC
	ei.TO, ei.TM, ei.TP, ei.NeedsEstimate = t.TO, t.TM, t.TP, t.NeedsEstimate
	return ei
}

func writeProjectsError(w http.ResponseWriter, err error) {
	var pe *githubsync.ProjectsError
	if !errors.As(err, &pe) {
		writeErr(w, http.StatusBadGateway, "failed to communicate with github projects")
		return
	}
	status := pe.StatusCode
	if status < 400 || status > 599 {
		status = http.StatusBadGateway
	}
	payload := map[string]any{"code": pe.Code, "error": pe.Message}
	if pe.BoardID != "" {
		payload["board_id"], payload["board_number"], payload["board_url"] = pe.BoardID, pe.BoardNumber, pe.BoardURL
	}
	writeJSON(w, status, payload)
}
