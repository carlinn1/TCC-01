package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

func TestSimulationAsyncEnqueueDedupAndAntiIDOR(t *testing.T) {
	t.Setenv("SIM_EXECUTION_MODE", "async")
	fx := seedPGRestartFixture(t)
	srv := NewServerWithUsers(NewStore(), fx.pg, fx.verifier)

	// First enqueue returns 202 Accepted QUEUED.
	r1 := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/" + fx.projID + "/simulations", fx.tok, `{"iterations":10000,"correlation_rho":0.3}`})
	mustStatus(t, r1, http.StatusAccepted)
	var b1 struct {
		JobID        string `json:"job_id"`
		Status       string `json:"status"`
		Deduplicated bool   `json:"deduplicated"`
	}
	_ = json.Unmarshal(r1.Body.Bytes(), &b1)
	if b1.JobID == "" || b1.Status != "QUEUED" || b1.Deduplicated {
		t.Fatalf("unexpected first enqueue response: %+v %s", b1, r1.Body.String())
	}

	// Second enqueue for same state_version deduplicates to the active job.
	r2 := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/" + fx.projID + "/simulations", fx.tok, `{}`})
	mustStatus(t, r2, http.StatusAccepted)
	var b2 struct {
		JobID        string `json:"job_id"`
		Deduplicated bool   `json:"deduplicated"`
	}
	_ = json.Unmarshal(r2.Body.Bytes(), &b2)
	if !b2.Deduplicated || b2.JobID != b1.JobID {
		t.Fatalf("expected deduplicated job_id=%s, got %+v", b1.JobID, b2)
	}

	// Invalid UUID returns 400 before hitting PG.
	mustStatus(t, doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/" + fx.projID + "/simulations/jobs/not-a-uuid", fx.tok, ""}), http.StatusBadRequest)

	// Member polling valid job returns 200.
	mustStatus(t, doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/" + fx.projID + "/simulations/jobs/" + b1.JobID, fx.tok, ""}), http.StatusOK)

	// AUDITOR cannot POST /simulations (403) and non-member cannot GET job (403).
	aud, _ := fx.pg.CreateUser(context.Background(), storage.UserRecord{Name: "Aud", Email: "aud-sim@unb.br", PasswordHash: "x", Role: auth.RoleAuditor})
	_ = fx.pg.UpsertProjectMember(context.Background(), storage.ProjectMember{ProjectID: fx.projID, UserID: aud.ID, Role: auth.RoleAuditor}, aud.ID)
	audTok, _ := fx.verifier.SignHS256(auth.Claims{Sub: aud.ID, Role: auth.RoleAuditor, Exp: 9999999999})
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/" + fx.projID + "/simulations", audTok, `{}`}), http.StatusForbidden)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/" + fx.projID + "/simulations/jobs/" + b1.JobID, audTok, ""}), http.StatusOK)

	other, _ := fx.pg.CreateUser(context.Background(), storage.UserRecord{Name: "Out", Email: "out-sim@unb.br", PasswordHash: "x", Role: auth.RoleManager})
	outTok, _ := fx.verifier.SignHS256(auth.Claims{Sub: other.ID, Role: auth.RoleManager, Exp: 9999999999})
	mustStatus(t, doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/" + fx.projID + "/simulations/jobs/" + b1.JobID, outTok, ""}), http.StatusForbidden)

	// Cross-project member querying foreign jobID receives 404 (anti-enumeration).
	p2 := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", outTok, `{"name":"Other","target_days":10}`})
	mustStatus(t, p2, http.StatusCreated)
	var otherProj struct{ ID string `json:"id"` }
	_ = json.Unmarshal(p2.Body.Bytes(), &otherProj)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/" + otherProj.ID + "/simulations/jobs/" + b1.JobID, outTok, ""}), http.StatusNotFound)
}

func TestSimulationValidationAndChunkedPartialCap(t *testing.T) {
	srv, tok := setupGovPipelineServer(t)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/simulations", tok, `{"iterations":10}`}), http.StatusBadRequest)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/simulations", tok, `{"iterations":200000}`}), http.StatusBadRequest)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/simulations", tok, `{"correlation_rho":1.0}`}), http.StatusBadRequest)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/simulations", tok, `{"correlation_rho":-0.2}`}), http.StatusBadRequest)

	// Chunked request (ContentLength = -1) with allow_partial=true must succeed and cap iterations <= 2000.
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/tasks", tok, `{"id":"t-un","external_key":"#99","title_sanitized":"Sem estimativa","t_o":1,"t_m":2,"t_p":3,"status":"TODO","needs_estimate":true}`}), http.StatusCreated)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/projects/gp1/simulations", strings.NewReader(`{"allow_partial":true,"iterations":50000}`))
	req.ContentLength = -1
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	mustStatus(t, rec, http.StatusOK)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body["iterations"].(float64) != 2000 || body["is_partial"] != true {
		t.Fatalf("expected partial cap at 2000 iterations, got %+v", body)
	}

	// BDD-08: reject oversized body (MaxBytesReader not masked by LimitReader), NaN/Inf JSON, and invalid SIM_CORRELATION_RHO.
	big := `{"iterations":1000,"pad":"` + strings.Repeat("x", MaxRequestBodyBytes+64) + `"}`
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/simulations", tok, big}), http.StatusBadRequest)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/simulations", tok, `{"correlation_rho":NaN}`}), http.StatusBadRequest)
	t.Setenv("SIM_CORRELATION_RHO", "NaN")
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/simulations", tok, `{}`}), http.StatusBadRequest)
	t.Setenv("SIM_CORRELATION_RHO", "Inf")
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/simulations", tok, `{}`}), http.StatusBadRequest)
	t.Setenv("SIM_CORRELATION_RHO", "1.5")
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/gp1/simulations", tok, `{}`}), http.StatusBadRequest)
}
