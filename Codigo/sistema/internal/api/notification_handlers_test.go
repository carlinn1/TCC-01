package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProjectNotificationsInviteDeclineResendAccept(t *testing.T) {
	srv, _, _ := setupTestServer(t)

	regMgr := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"Carlos","email":"carlos@unb.br","password":"strongPassword123"}`})
	regDev := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"Paulo","email":"paulo@unb.br","password":"strongPassword123"}`})
	regOther := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"Intruso","email":"intruso@unb.br","password":"strongPassword123"}`})
	var sMgr, sDev, sOther struct{ Token string `json:"token"` }
	_ = json.Unmarshal(regMgr.Body.Bytes(), &sMgr)
	_ = json.Unmarshal(regDev.Body.Bytes(), &sDev)
	_ = json.Unmarshal(regOther.Body.Bytes(), &sOther)

	doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/users/me", sDev.Token, `{"name":"Paulo","github_username":"paulocerqr"}`})
	doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", sMgr.Token, `{"id":"p1","name":"carlinn1/TCC-01","target_days":30}`})

	// Non-MANAGER blocked on GET/POST invites (403)
	if r := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects/p1/invites", sDev.Token, ""}); r.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-MANAGER GET invites, got %d", r.Code)
	}
	if r := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/invites", sDev.Token, `{"github_username":"paulocerqr","role":"DEVELOPER"}`}); r.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-MANAGER POST invites, got %d", r.Code)
	}

	// Manager sends invite by github_username
	inv1 := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/invites", sMgr.Token, `{"github_username":"paulocerqr","role":"DEVELOPER"}`})
	if inv1.Code != http.StatusCreated {
		t.Fatalf("expected 201 sending invite, got %d: %s", inv1.Code, inv1.Body.String())
	}
	var n1 ProjectNotification
	_ = json.Unmarshal(inv1.Body.Bytes(), &n1)

	// Isolation: unrelated user sees zero notifications
	otherList := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/notifications", sOther.Token, ""})
	if otherList.Code != http.StatusOK || strings.Contains(otherList.Body.String(), n1.ID) {
		t.Fatalf("unrelated user must not see Paulo's notification: %s", otherList.Body.String())
	}

	// Other user cannot respond to Paulo's notification (403 anti-IDOR)
	idor := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/notifications/" + n1.ID + "/respond", sOther.Token, `{"action":"accept"}`})
	if idor.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unrelated user responding to notification, got %d", idor.Code)
	}

	// Paulo declines accidentally
	dec := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/notifications/" + n1.ID + "/respond", sDev.Token, `{"action":"decline"}`})
	if dec.Code != http.StatusOK {
		t.Fatalf("expected 200 declining invite, got %d: %s", dec.Code, dec.Body.String())
	}

	// Duplicate response returns 409 Conflict
	dup := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/notifications/" + n1.ID + "/respond", sDev.Token, `{"action":"accept"}`})
	if dup.Code != http.StatusConflict {
		t.Fatalf("expected 409 responding twice to notification, got %d", dup.Code)
	}

	// Manager resends invite
	inv2 := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/p1/invites", sMgr.Token, `{"github_username":"paulocerqr","role":"DEVELOPER"}`})
	if inv2.Code != http.StatusCreated {
		t.Fatalf("expected 201 resending invite, got %d", inv2.Code)
	}
	var n2 ProjectNotification
	_ = json.Unmarshal(inv2.Body.Bytes(), &n2)

	// Paulo accepts
	acc := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/notifications/" + n2.ID + "/respond", sDev.Token, `{"action":"accept"}`})
	if acc.Code != http.StatusOK {
		t.Fatalf("expected 200 accepting invite, got %d: %s", acc.Code, acc.Body.String())
	}

	// Paulo now sees project p1 in GET /api/v1/projects
	list := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/projects", sDev.Token, ""})
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"p1"`) {
		t.Fatalf("expected Paulo to see p1 after accepting invite, got %d: %s", list.Code, list.Body.String())
	}
}

func TestAutoNotifyCollaboratorsOnGitHubImport(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/carlinn1/TCC-01/collaborators":
			_, _ = w.Write([]byte(`[{"login":"carlinn1","permissions":{"admin":true}},{"login":"paulocerqr","permissions":{"push":true}}]`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	defer gh.Close()

	srv, _, _ := setupTestServer(t)
	srv.oauth.GitHubAPIBaseURL = gh.URL

	regMgr := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"Carlos","email":"carlos@unb.br","password":"strongPassword123"}`})
	regDev := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/auth/register", "", `{"name":"Paulo","email":"paulo@unb.br","password":"strongPassword123"}`})
	var sMgr, sDev struct {
		Token string `json:"token"`
		User  struct {
			ID             string `json:"id"`
			Name           string `json:"name"`
			GitHubUsername string `json:"github_username"`
		} `json:"user"`
	}
	_ = json.Unmarshal(regMgr.Body.Bytes(), &sMgr)
	_ = json.Unmarshal(regDev.Body.Bytes(), &sDev)
	doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/users/me", sMgr.Token, `{"name":"Carlos","github_username":"carlinn1"}`})
	doJSON(srv, jsonReq{http.MethodPatch, "/api/v1/users/me", sDev.Token, `{"name":"Paulo","github_username":"paulocerqr"}`})

	inviter, _ := srv.users.GetUserByID(t.Context(), sMgr.User.ID)
	inviter.GitHubUsername = "carlinn1"
	notified := srv.notifyMatchingGitHubCollaborators(t.Context(), collabNotifyParams{token: "fake-token", projectID: "p-import", projectName: "carlinn1/TCC-01", owner: "carlinn1", repo: "TCC-01", inviter: inviter})
	if notified != 1 {
		t.Fatalf("expected 1 collaborator notified automatically, got %d", notified)
	}
	list := doJSON(srv, jsonReq{http.MethodGet, "/api/v1/notifications", sDev.Token, ""})
	if !strings.Contains(list.Body.String(), `"p-import"`) || !strings.Contains(list.Body.String(), `"DEVELOPER"`) {
		t.Fatalf("expected Paulo to receive DEVELOPER invite for p-import, got %s", list.Body.String())
	}
}
