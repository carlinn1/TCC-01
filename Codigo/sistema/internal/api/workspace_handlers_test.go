package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/carlinn1/tcc-sistema/internal/domain"
)

func TestWorkspaceEndpointsEnforceMemberIsolationAntiIDOR(t *testing.T) {
	srv, _, _ := setupTestServer(t)

	regA := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"UserA","email":"a@unb.br","password":"password123"}`})
	regB := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"UserB","email":"b@unb.br","password":"password123"}`})
	var sessA, sessB struct{ Token string `json:"token"` }
	_ = json.Unmarshal(regA.Body.Bytes(), &sessA)
	_ = json.Unmarshal(regB.Body.Bytes(), &sessB)

	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", sessA.Token, `{"id":"pA","name":"Projeto A","target_days":12}`})

	// UserA sees Projeto A with project-scoped MANAGER role; UserB sees empty list
	listA := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects", sessA.Token, ""})
	var projsA []projectListItem
	_ = json.Unmarshal(listA.Body.Bytes(), &projsA)
	if len(projsA) != 1 || projsA[0].ID != "pA" || projsA[0].Role != "MANAGER" {
		t.Fatalf("expected UserA to see pA as MANAGER, got %+v", projsA)
	}

	listB := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects", sessB.Token, ""})
	var projsB []domain.Project
	_ = json.Unmarshal(listB.Body.Bytes(), &projsB)
	if len(projsB) != 0 {
		t.Fatalf("expected UserB to see 0 projects, got %+v", projsB)
	}

	// UserB blocked (403) on pA dependencies and audit-logs
	if rec := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/pA/dependencies", sessB.Token, ""}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for UserB on pA dependencies, got %d", rec.Code)
	}
	if rec := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/pA/audit-logs", sessB.Token, ""}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for UserB on pA audit-logs, got %d", rec.Code)
	}
	if rec := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/pA/audit-logs", sessA.Token, ""}); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for UserA on pA audit-logs, got %d", rec.Code)
	}
}
