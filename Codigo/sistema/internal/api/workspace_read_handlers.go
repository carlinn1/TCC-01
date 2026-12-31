package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/carlinn1/tcc-sistema/internal/audit"
	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

func (s *Server) handleListDependencies(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	if s.pg != nil {
		deps, err := s.pg.ListDependencies(r.Context(), projectID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to load dependencies")
			return
		}
		writeJSON(w, http.StatusOK, deps)
		return
	}
	s.store.mu.RLock()
	deps := append([]domain.Dependency(nil), s.store.deps[projectID]...)
	s.store.mu.RUnlock()
	writeJSON(w, http.StatusOK, nonNilSlice(deps))
}

func (s *Server) handleListAuditLogs(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	if s.pg != nil {
		logs, err := s.pg.ListAuditLogs(r.Context(), storage.AuditLogQuery{ProjectID: projectID, Limit: 50, Offset: 0})
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to load audit logs")
			return
		}
		writeJSON(w, http.StatusOK, logs)
		return
	}
	s.store.mu.RLock()
	logs := append([]audit.LogEntry(nil), s.store.auditLogs[projectID]...)
	s.store.mu.RUnlock()
	writeJSON(w, http.StatusOK, nonNilSlice(logs))
}

var allowedEventTypes = map[string]bool{
	"CI_FAILURE":          true,
	"CI_SUCCESS":          true,
	"ISSUE_UPDATED":       true,
	"PR_READY_FOR_REVIEW": true,
	"PR_REVIEW_SUBMITTED": true,
	"PUSH":                true,
	"MEMBER_UPDATED":      true,
	"github.sync":         true,
}

func parseEventFilterParams(r *http.Request) (string, int, string) {
	evType := strings.TrimSpace(r.URL.Query().Get("event_type"))
	if evType != "" && !allowedEventTypes[evType] {
		return "", 0, "invalid event_type filter"
	}
	limit := 20
	if rawLim := strings.TrimSpace(r.URL.Query().Get("limit")); rawLim != "" {
		n, err := strconv.Atoi(rawLim)
		if err != nil {
			return "", 0, "invalid limit parameter"
		}
		if n < 1 {
			limit = 1
		} else if n > 50 {
			limit = 50
		} else {
			limit = n
		}
	}
	return evType, limit, ""
}

func (s *Server) handleListProjectEvents(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	evType, limit, errMsg := parseEventFilterParams(r)
	if errMsg != "" {
		writeErr(w, http.StatusBadRequest, errMsg)
		return
	}
	if s.pg != nil {
		events, err := s.listProjectEventsPG(r.Context(), storage.ProjectEventQuery{ProjectID: projectID, EventType: evType, Limit: limit})
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to load project events")
			return
		}
		writeJSON(w, http.StatusOK, events)
		return
	}
	writeJSON(w, http.StatusOK, s.listProjectEventsMemory(projectID, evType, limit))
}

func (s *Server) listProjectEventsPG(ctx context.Context, q storage.ProjectEventQuery) ([]storage.ProjectEventRecord, error) {
	if fr, ok := s.pg.(projectEventFilterReader); ok {
		return fr.ListProjectEventsByType(ctx, q)
	}
	all, err := s.pg.ListProjectEvents(ctx, q.ProjectID)
	if err != nil {
		return nil, err
	}
	return filterAndClampEvents(all, q.EventType, q.Limit), nil
}

func (s *Server) listProjectEventsMemory(projectID, evType string, limit int) []storage.ProjectEventRecord {
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	return filterAndClampEvents(s.store.projectEvents[projectID], evType, limit)
}

func filterAndClampEvents(in []storage.ProjectEventRecord, evType string, limit int) []storage.ProjectEventRecord {
	out := make([]storage.ProjectEventRecord, 0, min(len(in), limit))
	for _, ev := range in {
		if evType != "" && ev.EventType != evType {
			continue
		}
		out = append(out, ev)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func (s *Server) handleListAuditAnchors(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	if s.pg != nil {
		anchors, err := s.pg.ListAuditAnchors(r.Context(), projectID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to load audit anchors")
			return
		}
		writeJSON(w, http.StatusOK, anchors)
		return
	}
	writeJSON(w, http.StatusOK, []storage.AnchorRecord{})
}

func (s *Server) isProjectMember(r *http.Request, projectID string) bool {
	claims, ok := auth.ClaimsFromContext(r.Context())
	if !ok {
		return false
	}
	_, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub)
	return err == nil
}
