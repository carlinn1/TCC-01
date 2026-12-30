package api

import (
	"net/http"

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

func (s *Server) handleListProjectEvents(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	if s.pg != nil {
		events, err := s.pg.ListProjectEvents(r.Context(), projectID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to load project events")
			return
		}
		writeJSON(w, http.StatusOK, events)
		return
	}
	writeJSON(w, http.StatusOK, []storage.ProjectEventRecord{})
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
