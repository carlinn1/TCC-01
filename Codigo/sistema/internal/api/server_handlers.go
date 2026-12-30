package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

type projectRoleCheck struct {
	projectID string
	allowed   []auth.Role
}

// requireProjectRole enforces strict project-scoped membership and role (no global fallback, fail-closed).
func (s *Server) requireProjectRole(w http.ResponseWriter, r *http.Request, spec projectRoleCheck) (auth.Claims, bool) {
	claims, ok := auth.ClaimsFromContext(r.Context())
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return auth.Claims{}, false
	}
	memberRole, err := s.users.GetMemberRole(r.Context(), spec.projectID, claims.Sub)
	if err != nil {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return auth.Claims{}, false
	}
	if len(spec.allowed) == 0 || roleAllowed(memberRole, spec.allowed) {
		return claims, true
	}
	writeErr(w, http.StatusForbidden, "insufficient role on this project")
	return auth.Claims{}, false
}

func roleAllowed(memberRole auth.Role, allowed []auth.Role) bool {
	for _, role := range allowed {
		if memberRole == role {
			return true
		}
	}
	return false
}

type projectCreateInput struct {
	project    domain.Project
	creatorID  string
	hasCreator bool
}

func normalizeNewProject(p domain.Project) (domain.Project, error) {
	if strings.TrimSpace(p.ID) == "" {
		p.ID = newUUIDv4()
	}
	if p.CRev == 0 {
		p.CRev = domain.DefaultCRev
	}
	if p.Lambda == 0 {
		p.Lambda = domain.DefaultLambda
	}
	if err := domain.ValidateProject(p); err != nil {
		return domain.Project{}, err
	}
	p.StateVersion = 1
	p.BaselineVersion = 1
	return p, nil
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBodyBytes)
	var raw domain.Project
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	p, err := normalizeNewProject(raw)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	claims, hasClaims := auth.ClaimsFromContext(r.Context())
	in := projectCreateInput{project: p, creatorID: claims.Sub, hasCreator: hasClaims}
	if s.pg != nil {
		s.respondCreateProjectPG(w, r.Context(), in)
		return
	}
	s.respondCreateProjectMemory(w, r.Context(), in)
}

func (s *Server) respondCreateProjectPG(w http.ResponseWriter, ctx context.Context, in projectCreateInput) {
	if err := s.createProjectInPG(ctx, in); err != nil {
		if isDuplicateKeyErr(err) {
			writeErr(w, http.StatusConflict, "project id already exists")
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed to persist project")
		return
	}
	writeJSON(w, http.StatusCreated, in.project)
}

func (s *Server) respondCreateProjectMemory(w http.ResponseWriter, ctx context.Context, in projectCreateInput) {
	s.store.mu.Lock()
	if _, exists := s.store.projects[in.project.ID]; exists {
		s.store.mu.Unlock()
		writeErr(w, http.StatusConflict, "project id already exists")
		return
	}
	s.store.projects[in.project.ID] = in.project
	s.store.mu.Unlock()
	if in.hasCreator && s.users != nil {
		if err := s.users.UpsertProjectMember(ctx, storage.ProjectMember{ProjectID: in.project.ID, UserID: in.creatorID, Role: auth.RoleManager}, in.creatorID); err != nil {
			s.store.mu.Lock()
			delete(s.store.projects, in.project.ID)
			s.store.mu.Unlock()
			writeErr(w, http.StatusInternalServerError, "failed to register project owner")
			return
		}
	}
	writeJSON(w, http.StatusCreated, in.project)
}

func (s *Server) createProjectInPG(ctx context.Context, in projectCreateInput) error {
	if pgRepo, ok := s.pg.(*storage.PostgresRepository); ok {
		return pgRepo.WithTx(ctx, func(tx *storage.PostgresRepository) error {
			if err := tx.InsertProject(ctx, in.project); err != nil {
				return err
			}
			if !in.hasCreator {
				return nil
			}
			return tx.UpsertProjectMember(ctx, storage.ProjectMember{ProjectID: in.project.ID, UserID: in.creatorID, Role: auth.RoleManager}, in.creatorID)
		})
	}
	pc, ok := s.pg.(projectCreator)
	if !ok {
		return errors.New("project store does not support atomic insert")
	}
	if err := pc.InsertProject(ctx, in.project); err != nil {
		return err
	}
	if !in.hasCreator || s.users == nil {
		return nil
	}
	if err := s.users.UpsertProjectMember(ctx, storage.ProjectMember{ProjectID: in.project.ID, UserID: in.creatorID, Role: auth.RoleManager}, in.creatorID); err != nil {
		_ = s.pg.ArchiveProject(ctx, in.project.ID)
		return err
	}
	return nil
}

func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if _, ok := s.requireProjectRole(w, r, projectRoleCheck{projectID: projectID, allowed: []auth.Role{auth.RoleManager, auth.RoleDeveloper}}); !ok {
		return
	}
	t, errMsg := decodeAndValidateTask(w, r, projectID)
	if errMsg != "" {
		http.Error(w, errMsg, http.StatusBadRequest)
		return
	}
	s.persistAndRespondTask(w, r.Context(), t)
}

func decodeAndValidateTask(w http.ResponseWriter, r *http.Request, projectID string) (domain.Task, string) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBodyBytes)
	var t domain.Task
	if err := json.NewDecoder(r.Body).Decode(&t); err != nil {
		return domain.Task{}, "invalid json"
	}
	if t.ProjectID != "" && t.ProjectID != projectID {
		return domain.Task{}, "cross-project task forbidden"
	}
	t.ProjectID = projectID
	t.TitleSanitized = domain.TruncateCodepoints(t.TitleSanitized, domain.MaxTitleCodepoints)
	if err := domain.ValidateTask(t); err != nil {
		return domain.Task{}, err.Error()
	}
	return t, ""
}

func (s *Server) persistAndRespondTask(w http.ResponseWriter, ctx context.Context, t domain.Task) {
	if s.pg != nil {
		if err := s.pg.UpsertTask(ctx, t); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to persist task")
			return
		}
		if err := s.bumpStateVersion(ctx, t.ProjectID); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to advance project state version")
			return
		}
		writeJSON(w, http.StatusCreated, t)
		return
	}
	s.store.mu.Lock()
	s.store.tasks[t.ProjectID] = append(s.store.tasks[t.ProjectID], t)
	if p, ok := s.store.projects[t.ProjectID]; ok {
		p.StateVersion++
		s.store.projects[t.ProjectID] = p
	}
	s.store.mu.Unlock()
	writeJSON(w, http.StatusCreated, t)
}

type depValidationInput struct {
	projectID    string
	tasks        []domain.Task
	existingDeps []domain.Dependency
	dep          domain.Dependency
}

func (s *Server) handleAddDependency(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if _, ok := s.requireProjectRole(w, r, projectRoleCheck{projectID: projectID, allowed: []auth.Role{auth.RoleManager}}); !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBodyBytes)
	var dep domain.Dependency
	if err := json.NewDecoder(r.Body).Decode(&dep); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if dep.ProjectID != "" && dep.ProjectID != projectID {
		http.Error(w, "cross-project dependency forbidden", http.StatusBadRequest)
		return
	}
	dep.ProjectID = projectID
	if s.pg != nil {
		s.addDependencyPG(w, r.Context(), dep)
		return
	}
	s.addDependencyMemory(w, projectID, dep)
}

func (s *Server) addDependencyPG(w http.ResponseWriter, ctx context.Context, dep domain.Dependency) {
	tasks, err := s.pg.ListTasks(ctx, dep.ProjectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load project tasks")
		return
	}
	existingDeps, err := s.pg.ListDependencies(ctx, dep.ProjectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load project dependencies")
		return
	}
	if code, msg := validateNewDependency(depValidationInput{projectID: dep.ProjectID, tasks: tasks, existingDeps: existingDeps, dep: dep}); code != 0 {
		writeErr(w, code, msg)
		return
	}
	if err := s.pg.AddDependency(ctx, dep); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to persist dependency")
		return
	}
	if err := s.bumpStateVersion(ctx, dep.ProjectID); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to advance project state version")
		return
	}
	writeJSON(w, http.StatusCreated, dep)
}

func (s *Server) addDependencyMemory(w http.ResponseWriter, projectID string, dep domain.Dependency) {
	s.store.mu.Lock()
	tasks := append([]domain.Task(nil), s.store.tasks[projectID]...)
	existingDeps := append([]domain.Dependency(nil), s.store.deps[projectID]...)
	if code, msg := validateNewDependency(depValidationInput{projectID: projectID, tasks: tasks, existingDeps: existingDeps, dep: dep}); code != 0 {
		s.store.mu.Unlock()
		writeErr(w, code, msg)
		return
	}
	s.store.deps[projectID] = append(existingDeps, dep)
	if p, ok := s.store.projects[projectID]; ok {
		p.StateVersion++
		s.store.projects[projectID] = p
	}
	s.store.mu.Unlock()
	writeJSON(w, http.StatusCreated, dep)
}

func validateNewDependency(in depValidationInput) (int, string) {
	taskByID := make(map[string]domain.Task, len(in.tasks))
	for _, t := range in.tasks {
		taskByID[t.ID] = t
	}
	pred, hasPred := taskByID[in.dep.PredID]
	succ, hasSucc := taskByID[in.dep.SuccID]
	if !hasPred || pred.ProjectID != in.projectID || !hasSucc || succ.ProjectID != in.projectID {
		return http.StatusNotFound, "predecessor or successor task not found in this project"
	}
	candidate := append(append([]domain.Dependency(nil), in.existingDeps...), in.dep)
	if err := domain.ValidateDAG(in.projectID, in.tasks, candidate); err != nil {
		return http.StatusBadRequest, err.Error()
	}
	return 0, ""
}

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if _, ok := s.requireProjectRole(w, r, projectRoleCheck{projectID: projectID}); !ok {
		return
	}
	limit, offset, ok := parsePagination(r)
	if !ok {
		http.Error(w, "invalid pagination parameters", http.StatusBadRequest)
		return
	}
	s.touchProjectSync(r, projectID)
	all, err := s.loadProjectTasks(r.Context(), projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load tasks")
		return
	}
	if offset >= len(all) {
		writeJSON(w, http.StatusOK, []domain.Task{})
		return
	}
	end := min(offset+limit, len(all))
	writeJSON(w, http.StatusOK, all[offset:end])
}
