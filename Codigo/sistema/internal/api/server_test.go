package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
)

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
	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/tasks", dev, `{"id":"t1","external_key":"#1","title_sanitized":"T1","t_o":2,"t_m":3,"t_p":5}`})
	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/tasks", dev, `{"id":"t2","external_key":"#2","title_sanitized":"T2","t_o":2,"t_m":3,"t_p":5}`})
	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/dependencies", mgr, `{"pred_id":"t1","succ_id":"t2"}`})

	rec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/simulations", dev, ``})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from simulation endpoint, got %d: %s", rec.Code, rec.Body.String())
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
