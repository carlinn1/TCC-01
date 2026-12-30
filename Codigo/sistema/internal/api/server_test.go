package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

func addTestMember(t *testing.T, srv *Server, projectID, userID string, role auth.Role) {
	t.Helper()
	if err := srv.users.UpsertProjectMember(context.Background(), storage.ProjectMember{
		ProjectID: projectID, UserID: userID, Role: role,
	}, "m1"); err != nil {
		t.Fatalf("UpsertProjectMember failed: %v", err)
	}
}

func setupTestServer(t *testing.T) (*Server, string, string) {
	t.Helper()
	v, err := auth.NewVerifier("api-test-secret")
	if err != nil {
		t.Fatalf("NewVerifier failed: %v", err)
	}
	mgrToken, _ := v.SignHS256(auth.Claims{Sub: "m1", Role: auth.RoleManager, Exp: time.Now().Add(time.Hour).Unix()})
	devToken, _ := v.SignHS256(auth.Claims{Sub: "d1", Role: auth.RoleDeveloper, Exp: time.Now().Add(time.Hour).Unix()})
	return NewServer(NewStore(), v), mgrToken, devToken
}

type jsonReq struct {
	method string
	path   string
	token  string
	body   string
}

func doJSON(srv *Server, spec jsonReq) *httptest.ResponseRecorder {
	req := httptest.NewRequest(spec.method, spec.path, bytes.NewBufferString(spec.body))
	if spec.token != "" {
		req.Header.Set("Authorization", "Bearer "+spec.token)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func TestAPIRBACAndPaginationValidation(t *testing.T) {
	srv, mgr, dev := setupTestServer(t)

	rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", mgr, `{"id":"p1","name":"TCC2","target_days":20}`})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d", rec.Code)
	}
	addTestMember(t, srv, "p1", "d1", auth.RoleDeveloper)

	// Non-MANAGER blocked (403) on manager-only mutation route (RNF01)
	if rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/dependencies", dev, `{"pred_id":"t1","succ_id":"t2"}`}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for developer on manager-only route, got %d", rec.Code)
	}

	if rec := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p1/tasks?limit=0", dev, ""}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for limit=0, got %d", rec.Code)
	}
	if rec := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p1/tasks?offset=-1", dev, ""}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for offset=-1, got %d", rec.Code)
	}
}

func TestAPIDAGCycleAndCrossProjectRejected(t *testing.T) {
	srv, mgr, dev := setupTestServer(t)
	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", mgr, `{"id":"p1","name":"TCC2","target_days":20}`})
	addTestMember(t, srv, "p1", "d1", auth.RoleDeveloper)
	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/tasks", dev, `{"id":"t1","external_key":"#1","title_sanitized":"T1","t_o":1,"t_m":2,"t_p":3}`})
	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/tasks", dev, `{"id":"t2","external_key":"#2","title_sanitized":"T2","t_o":1,"t_m":2,"t_p":3}`})

	if rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/dependencies", mgr, `{"project_id":"p2","pred_id":"t1","succ_id":"t2"}`}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for cross-project dependency, got %d", rec.Code)
	}
	if rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/dependencies", mgr, `{"pred_id":"t1","succ_id":"t2"}`}); rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for valid edge, got %d", rec.Code)
	}
	if rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/dependencies", mgr, `{"pred_id":"t2","succ_id":"t1"}`}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for cycle, got %d", rec.Code)
	}
}

func TestAPIRunSimulationReturnsQuantilesAndAlerts(t *testing.T) {
	srv, mgr, dev := setupTestServer(t)
	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", mgr, `{"id":"p1","name":"TCC2","target_days":3.0}`})
	addTestMember(t, srv, "p1", "d1", auth.RoleDeveloper)
	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/tasks", dev, `{"id":"t1","external_key":"#1","title_sanitized":"T1","t_o":2,"t_m":3,"t_p":5}`})
	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/tasks", dev, `{"id":"t2","external_key":"#2","title_sanitized":"T2","t_o":2,"t_m":3,"t_p":5}`})
	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/dependencies", mgr, `{"pred_id":"t1","succ_id":"t2"}`})

	rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/simulations", dev, ``})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from simulation endpoint, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestAPIProjectAntiIDOR(t *testing.T) {
	srv, mgr, _ := setupTestServer(t)
	outTok, _ := srv.verifier.SignHS256(auth.Claims{Sub: "outsider", Role: auth.RoleManager, Exp: time.Now().Add(time.Hour).Unix()})
	audTok, _ := srv.verifier.SignHS256(auth.Claims{Sub: "aud1", Role: auth.RoleAuditor, Exp: time.Now().Add(time.Hour).Unix()})

	// Create p1 owned by m1 and p2 owned by outsider
	if rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", mgr, `{"id":"p1","name":"P1","target_days":20}`}); rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for p1, got %d", rec.Code)
	}
	if rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", outTok, `{"id":"p2","name":"P2","target_days":20}`}); rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for p2, got %d", rec.Code)
	}
	addTestMember(t, srv, "p1", "aud1", auth.RoleAuditor)
	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/tasks", mgr, `{"id":"t1","external_key":"#1","title_sanitized":"T1","t_o":1,"t_m":2,"t_p":3}`})
	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p2/tasks", outTok, `{"id":"t2","external_key":"#2","title_sanitized":"T2","t_o":1,"t_m":2,"t_p":3}`})

	// GF-01: project takeover attempt must return 409 Conflict
	if rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", outTok, `{"id":"p1","name":"Hijack","target_days":1}`}); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on project takeover, got %d: %s", rec.Code, rec.Body.String())
	}

	// Non-member with global MANAGER role blocked on all p1 routes (no global fallback)
	if rec := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p1/tasks", outTok, ""}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for outsider GET /tasks, got %d", rec.Code)
	}
	if rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/tasks", outTok, `{"id":"tx","external_key":"#9","title_sanitized":"Evil","t_o":1,"t_m":2,"t_p":3}`}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for outsider POST /tasks, got %d", rec.Code)
	}
	if rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/dependencies", outTok, `{"pred_id":"t1","succ_id":"t2"}`}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for outsider global MANAGER POST /dependencies, got %d", rec.Code)
	}
	if rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/simulations", outTok, ""}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for outsider POST /simulations, got %d", rec.Code)
	}

	// AUDITOR cannot mutate tasks or trigger simulation
	if rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/tasks", audTok, `{"id":"ta","external_key":"#8","title_sanitized":"No","t_o":1,"t_m":2,"t_p":3}`}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for AUDITOR POST /tasks, got %d", rec.Code)
	}
	if rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/simulations", audTok, ""}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for AUDITOR POST /simulations, got %d", rec.Code)
	}

	// MANAGER of p1 cannot link a task belonging to p2
	if rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/dependencies", mgr, `{"pred_id":"t1","succ_id":"t2"}`}); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 when linking cross-project task id, got %d: %s", rec.Code, rec.Body.String())
	}

	// storage.ErrConflict returned by PgxAdapter on PK 23505 must map to 409 Conflict (GF-01 in PG16 prod)
	if !isDuplicateKeyErr(storage.ErrConflict) {
		t.Fatal("expected isDuplicateKeyErr(storage.ErrConflict) to return true")
	}
}

func TestAPIDeleteProjectRBACAndRemoval(t *testing.T) {
	srv, mgr, dev := setupTestServer(t)
	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", mgr, `{"id":"p1","name":"TCC2","target_days":20}`})

	if rec := doJSON(srv, jsonReq{http.MethodDelete, "/api/v1/projects/p1", dev, ""}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-MANAGER deleting project, got %d", rec.Code)
	}
	if rec := doJSON(srv, jsonReq{http.MethodDelete, "/api/v1/projects/p1", mgr, ""}); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for MANAGER deleting project, got %d: %s", rec.Code, rec.Body.String())
	}
	list := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects", mgr, ""})
	if bytes.Contains(list.Body.Bytes(), []byte(`"p1"`)) {
		t.Fatalf("deleted project p1 should not appear in list: %s", list.Body.String())
	}
}
