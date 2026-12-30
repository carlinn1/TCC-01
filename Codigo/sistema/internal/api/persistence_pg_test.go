package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/audit"
	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/simulation"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

type fakePGStore struct {
	*MemoryUserStore
	projects      map[string]domain.Project
	tasks         map[string][]domain.Task
	deps          map[string][]domain.Dependency
	github        map[string]storage.GitHubIntegrationRecord
	events        map[string]storage.ProjectEventRecord
	audits        map[string][]audit.LogEntry
	simHistory    map[string][]storage.SimulationHistoryRow
	scenarios     map[string]string
	jobs          map[string]storage.SimulationJobRecord
	proposals     map[string][]storage.AIProposalStorageRecord
	drafts        map[string][]storage.DraftRiskStorageRecord
	promotedRisks int
	simRecords    int
	failNextErr   error
	failMemberErr error
	failTasksErr  error
	failRisksErr  error
	failAuditErr  error
}

func newFakePGStore() *fakePGStore {
	return &fakePGStore{
		MemoryUserStore: NewMemoryUserStore(),
		projects:        make(map[string]domain.Project),
		tasks:           make(map[string][]domain.Task),
		deps:            make(map[string][]domain.Dependency),
		github:          make(map[string]storage.GitHubIntegrationRecord),
		events:          make(map[string]storage.ProjectEventRecord),
		audits:          make(map[string][]audit.LogEntry),
		simHistory:      make(map[string][]storage.SimulationHistoryRow),
		scenarios:       make(map[string]string),
		jobs:            make(map[string]storage.SimulationJobRecord),
		proposals:       make(map[string][]storage.AIProposalStorageRecord),
		drafts:          make(map[string][]storage.DraftRiskStorageRecord),
	}
}

func (f *fakePGStore) InsertProject(_ context.Context, p domain.Project) error {
	if f.failNextErr != nil {
		return f.failNextErr
	}
	if _, exists := f.projects[p.ID]; exists {
		return storage.ErrConflict
	}
	f.projects[p.ID] = p
	return nil
}

func (f *fakePGStore) UpsertProject(_ context.Context, p domain.Project) error {
	f.projects[p.ID] = p
	return nil
}

func (f *fakePGStore) GetProject(_ context.Context, id string) (domain.Project, error) {
	if f.failNextErr != nil {
		return domain.Project{}, f.failNextErr
	}
	p, ok := f.projects[id]
	if !ok {
		return domain.Project{}, sql.ErrNoRows
	}
	return p, nil
}

func (f *fakePGStore) ArchiveProject(_ context.Context, id string) error {
	delete(f.projects, id)
	return nil
}

func (f *fakePGStore) ListProjectsByUser(_ context.Context, userID string) ([]domain.Project, error) {
	if f.failNextErr != nil {
		return nil, f.failNextErr
	}
	out := make([]domain.Project, 0)
	for id, p := range f.projects {
		if _, err := f.GetMemberRole(context.Background(), id, userID); err == nil {
			out = append(out, p)
		}
	}
	return out, nil
}

func (f *fakePGStore) UpsertProjectMember(ctx context.Context, m storage.ProjectMember, invitedBy string) error {
	if f.failMemberErr != nil {
		return f.failMemberErr
	}
	return f.MemoryUserStore.UpsertProjectMember(ctx, m, invitedBy)
}

func (f *fakePGStore) UpsertTask(_ context.Context, t domain.Task) error {
	if f.failTasksErr != nil {
		return f.failTasksErr
	}
	list := f.tasks[t.ProjectID]
	for i := range list {
		if list[i].ID == t.ID {
			list[i] = t
			return nil
		}
	}
	f.tasks[t.ProjectID] = append(list, t)
	return nil
}

func (f *fakePGStore) ListTasks(_ context.Context, projectID string) ([]domain.Task, error) {
	if f.failTasksErr != nil {
		return nil, f.failTasksErr
	}
	return append([]domain.Task(nil), f.tasks[projectID]...), nil
}

func (f *fakePGStore) GetTaskByID(_ context.Context, projectID, taskID string) (domain.Task, error) {
	if f.failTasksErr != nil {
		return domain.Task{}, f.failTasksErr
	}
	for _, t := range f.tasks[projectID] {
		if t.ID == taskID {
			return t, nil
		}
	}
	return domain.Task{}, sql.ErrNoRows
}

func (f *fakePGStore) AddDependency(_ context.Context, d domain.Dependency) error {
	f.deps[d.ProjectID] = append(f.deps[d.ProjectID], d)
	return nil
}

func (f *fakePGStore) ListDependencies(_ context.Context, projectID string) ([]domain.Dependency, error) {
	return append([]domain.Dependency(nil), f.deps[projectID]...), nil
}

func (f *fakePGStore) UpsertGitHubIntegration(_ context.Context, rec storage.GitHubIntegrationRecord) error {
	if f.failNextErr != nil {
		return f.failNextErr
	}
	f.github[rec.ProjectID] = rec
	return nil
}

func (f *fakePGStore) GetGitHubIntegration(_ context.Context, projectID string) (storage.GitHubIntegrationRecord, error) {
	rec, ok := f.github[projectID]
	if !ok {
		return storage.GitHubIntegrationRecord{}, sql.ErrNoRows
	}
	return rec, nil
}

func (f *fakePGStore) InsertAuditLog(ctx context.Context, in storage.AuditLogInput) error {
	_, _, err := f.AppendAuditLog(ctx, audit.LogEntry{ProjectID: in.ProjectID, ActorID: in.ActorID, ActionType: in.ActionType, PayloadCanonical: in.PayloadCanonical})
	return err
}

func (f *fakePGStore) RemoveProjectMember(_ context.Context, projectID, userID string) error {
	delete(f.members[projectID], userID)
	return nil
}

func (f *fakePGStore) AppendAuditLog(_ context.Context, e audit.LogEntry) (int64, string, error) {
	if f.failAuditErr != nil {
		return 0, "", f.failAuditErr
	}
	seq := int64(len(f.audits[e.ProjectID]) + 1)
	e.Seq = seq
	e.Timestamp = time.Now().UTC()
	e.PrevHash = audit.GenesisHash
	e.Hash = audit.ComputeEntryHash(e)
	f.audits[e.ProjectID] = append(f.audits[e.ProjectID], e)
	return seq, e.Hash, nil
}

func (f *fakePGStore) ListAuditLogs(_ context.Context, q storage.AuditLogQuery) ([]audit.LogEntry, error) {
	if f.failAuditErr != nil {
		return nil, f.failAuditErr
	}
	return append([]audit.LogEntry(nil), f.audits[q.ProjectID]...), nil
}

func (f *fakePGStore) ListAuditAnchors(_ context.Context, _ string) ([]storage.AnchorRecord, error) {
	return []storage.AnchorRecord{}, nil
}

func (f *fakePGStore) InsertProjectEvent(ctx context.Context, ev storage.ProjectEventRecord) error {
	_, err := f.InsertProjectEventIfNew(ctx, ev)
	return err
}

func (f *fakePGStore) InsertProjectEventIfNew(_ context.Context, ev storage.ProjectEventRecord) (bool, error) {
	if _, dup := f.events[ev.DeliveryID]; dup {
		return false, nil
	}
	f.events[ev.DeliveryID] = ev
	return true, nil
}

func (f *fakePGStore) ListProjectEvents(_ context.Context, projectID string) ([]storage.ProjectEventRecord, error) {
	out := make([]storage.ProjectEventRecord, 0)
	for _, ev := range f.events {
		if ev.ProjectID == projectID {
			out = append(out, ev)
		}
	}
	return out, nil
}

func (f *fakePGStore) RecordSimulationResult(_ context.Context, in storage.SimulationPersistInput) error {
	f.simRecords++
	f.scenarios[in.ProjectID] = in.ScenarioID
	if !in.IsPartial {
		f.simHistory[in.ProjectID] = append(f.simHistory[in.ProjectID], storage.SimulationHistoryRow{
			ID: in.ScenarioID, ProjectID: in.ProjectID, TargetDays: f.projects[in.ProjectID].TargetDays,
			ScenarioMetrics: storage.ScenarioMetrics{TCPM: in.TCPM, P50: in.P50, P85: in.P85, P95: in.P95},
			IsPartial: false, CreatedAt: time.Now().UTC(),
		})
	}
	return nil
}

func (f *fakePGStore) ListSimulationHistory(_ context.Context, projectID string) ([]storage.SimulationHistoryRow, error) {
	return append([]storage.SimulationHistoryRow(nil), f.simHistory[projectID]...), nil
}

func (f *fakePGStore) LatestBaselineScenarioID(_ context.Context, projectID string) (string, error) {
	id, ok := f.scenarios[projectID]
	if !ok {
		return "", sql.ErrNoRows
	}
	return id, nil
}

func (f *fakePGStore) EnqueueSimulationJob(_ context.Context, in storage.EnqueueJobInput) (storage.SimulationJobRecord, bool, error) {
	for _, j := range f.jobs {
		if j.ProjectID == in.ProjectID && j.BaseStateVersion == in.BaseStateVersion && (j.Status == "QUEUED" || j.Status == "RUNNING") {
			return j, true, nil
		}
	}
	rec := storage.SimulationJobRecord{
		ID: in.ID, ProjectID: in.ProjectID, BaseStateVersion: in.BaseStateVersion,
		Seed: in.Seed, Iterations: in.Iterations, CorrelationRho: in.CorrelationRho,
		Status: "QUEUED", CreatedAt: time.Now().UTC(),
	}
	f.jobs[rec.ID] = rec
	return rec, false, nil
}

func (f *fakePGStore) GetSimulationJob(_ context.Context, projectID, jobID string) (storage.SimulationJobRecord, error) {
	rec, ok := f.jobs[jobID]
	if !ok || rec.ProjectID != projectID {
		return storage.SimulationJobRecord{}, sql.ErrNoRows
	}
	return rec, nil
}

func (f *fakePGStore) LatestBaselineScenario(_ context.Context, projectID string) (storage.BaselineScenarioRecord, error) {
	id, ok := f.scenarios[projectID]
	if !ok {
		return storage.BaselineScenarioRecord{}, sql.ErrNoRows
	}
	hist := f.simHistory[projectID]
	if len(hist) == 0 {
		return storage.BaselineScenarioRecord{SimulationHistoryRow: storage.SimulationHistoryRow{ID: id, ProjectID: projectID}, Seed: int64(simulation.DefaultSeed), Iterations: simulation.DefaultIterations}, nil
	}
	last := hist[len(hist)-1]
	return storage.BaselineScenarioRecord{
		SimulationHistoryRow: last, Seed: int64(simulation.DefaultSeed), Iterations: simulation.DefaultIterations,
		BaseStateVersion: f.projects[projectID].StateVersion,
		MeanF: last.P50, ProbTarget: last.ProbTarget, CorrelationRho: last.CorrelationRho, CritIndices: map[string]float64{},
	}, nil
}

func (f *fakePGStore) ListActiveRisksByProject(_ context.Context, _ string) ([]domain.Risk, error) {
	if f.failRisksErr != nil {
		return nil, f.failRisksErr
	}
	return nil, nil
}

func (f *fakePGStore) ListAllRisksByProject(_ context.Context, _ string) ([]domain.Risk, error) {
	return nil, nil
}

func (f *fakePGStore) CountActiveDraftRisks(_ context.Context, projectID string, version int64) (int, error) {
	n := 0
	for _, d := range f.drafts[projectID] {
		if d.Status == "DRAFT" && d.BaseStateVersion == version {
			n++
		}
	}
	return n, nil
}

func (f *fakePGStore) HasRecentEmpiricalEvent(_ context.Context, _ storage.EmpiricalEventQuery) (bool, error) {
	return false, nil
}

func (f *fakePGStore) InsertDraftRiskWithQuota(_ context.Context, d storage.DraftRiskStorageRecord, maxQuota int) (storage.DraftRiskStorageRecord, error) {
	n, _ := f.CountActiveDraftRisks(context.Background(), d.ProjectID, f.projects[d.ProjectID].StateVersion)
	if n >= maxQuota {
		return storage.DraftRiskStorageRecord{}, storage.ErrDraftQuotaExceeded
	}
	d.BaseStateVersion = f.projects[d.ProjectID].StateVersion
	d.CreatedAt = time.Now().UTC()
	f.drafts[d.ProjectID] = append(f.drafts[d.ProjectID], d)
	return d, nil
}

func (f *fakePGStore) PromoteDraftRiskToProposalTx(_ context.Context, in storage.PromoteDraftInput) (storage.AIProposalStorageRecord, storage.DraftRiskStorageRecord, error) {
	list := f.drafts[in.ProjectID]
	for i := range list {
		if list[i].ID == in.DraftID && list[i].Status == "DRAFT" {
			list[i].Status = "PROMOTED"
			p := in.Proposal
			p.CreatedAt = time.Now().UTC()
			f.proposals[in.ProjectID] = append(f.proposals[in.ProjectID], p)
			return p, list[i], nil
		}
	}
	return storage.AIProposalStorageRecord{}, storage.DraftRiskStorageRecord{}, sql.ErrNoRows
}

func (f *fakePGStore) markOtherProposalsStale(projectID string, keepIdx int) {
	list := f.proposals[projectID]
	for j := range list {
		if j != keepIdx && list[j].Status == "PENDING_APPROVAL" {
			list[j].Status = "STALE"
		}
	}
}

func (f *fakePGStore) applyFakeApproved(projectID string, idx int) storage.AIProposalStorageRecord {
	proj := f.projects[projectID]
	item := &f.proposals[projectID][idx]
	item.Status = "APPROVED"
	if item.ActionType == "ACTIVATE_OR_MITIGATE_RISK" {
		f.promotedRisks++
	}
	proj.StateVersion++
	if item.ActionType == "UPDATE_PROJECT_BASELINE" {
		proj.BaselineVersion++
	}
	f.projects[projectID] = proj
	f.markOtherProposalsStale(projectID, idx)
	return *item
}

func (f *fakePGStore) ApplyApprovedProposalTx(_ context.Context, in storage.ApplyProposalInput) (storage.AIProposalStorageRecord, error) {
	proj := f.projects[in.ProjectID]
	for i := range f.proposals[in.ProjectID] {
		item := &f.proposals[in.ProjectID][i]
		if item.ID != in.ProposalID || item.Status != "PENDING_APPROVAL" {
			continue
		}
		if item.BaseStateVersion != proj.StateVersion {
			item.Status = "STALE"
			return storage.AIProposalStorageRecord{}, storage.ErrProposalStale
		}
		return f.applyFakeApproved(in.ProjectID, i), nil
	}
	return storage.AIProposalStorageRecord{}, sql.ErrNoRows
}

func (f *fakePGStore) ExpireStaleGovernance(_ context.Context, projectID string, currentVersion int64) error {
	for i := range f.proposals[projectID] {
		p := &f.proposals[projectID][i]
		if p.Status == "PENDING_APPROVAL" && p.BaseStateVersion < currentVersion {
			p.Status = "STALE"
		}
	}
	return nil
}

func (f *fakePGStore) BumpProjectStateVersion(_ context.Context, projectID string) error {
	if p, ok := f.projects[projectID]; ok {
		p.StateVersion++
		f.projects[projectID] = p
	}
	return nil
}

func (f *fakePGStore) InsertAIProposal(_ context.Context, p storage.AIProposalStorageRecord) (storage.AIProposalStorageRecord, error) {
	p.CreatedAt = time.Now().UTC()
	f.proposals[p.ProjectID] = append(f.proposals[p.ProjectID], p)
	return p, nil
}

func (f *fakePGStore) ListAIProposals(_ context.Context, projectID string) ([]storage.AIProposalStorageRecord, error) {
	return append([]storage.AIProposalStorageRecord(nil), f.proposals[projectID]...), nil
}

func (f *fakePGStore) DecideAIProposal(_ context.Context, in storage.ProposalDecisionInput) (storage.AIProposalStorageRecord, error) {
	list := f.proposals[in.ProjectID]
	for i := range list {
		if list[i].ID == in.ProposalID && list[i].Status == "PENDING_APPROVAL" {
			list[i].Status = in.Decision
			return list[i], nil
		}
	}
	return storage.AIProposalStorageRecord{}, sql.ErrNoRows
}

func (f *fakePGStore) InsertDraftRisk(_ context.Context, d storage.DraftRiskStorageRecord) (storage.DraftRiskStorageRecord, error) {
	d.CreatedAt = time.Now().UTC()
	f.drafts[d.ProjectID] = append(f.drafts[d.ProjectID], d)
	return d, nil
}

func (f *fakePGStore) ListDraftRisks(_ context.Context, projectID string) ([]storage.DraftRiskStorageRecord, error) {
	return append([]storage.DraftRiskStorageRecord(nil), f.drafts[projectID]...), nil
}

func (f *fakePGStore) DecideDraftRisk(_ context.Context, in storage.DraftDecisionInput) (storage.DraftRiskStorageRecord, error) {
	list := f.drafts[in.ProjectID]
	for i := range list {
		if list[i].ID != in.DraftID || list[i].Status != "DRAFT" {
			continue
		}
		list[i].Status = in.Decision
		if in.Decision == "PROMOTED" && in.NewRiskID != "" {
			f.promotedRisks++
		}
		return list[i], nil
	}
	return storage.DraftRiskStorageRecord{}, sql.ErrNoRows
}

type pgRestartFixture struct {
	pg       *fakePGStore
	verifier *auth.Verifier
	tok      string
	projID   string
}

func seedPGRestartFixture(t *testing.T) pgRestartFixture {
	t.Helper()
	pg := newFakePGStore()
	verifier, _ := auth.NewVerifier("0123456789abcdef0123456789abcdef")
	srv := NewServerWithUsers(NewStore(), pg, verifier)
	mgr, _ := pg.CreateUser(context.Background(), storage.UserRecord{Name: "Mgr", Email: "mgr@unb.br", PasswordHash: "x", Role: auth.RoleManager})
	tok, _ := verifier.SignHS256(auth.Claims{Sub: mgr.ID, Role: auth.RoleManager, Exp: time.Now().Add(time.Hour).Unix()})

	res := doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", tok, `{"name":"PG Only","target_days":20}`})
	if res.Code != http.StatusCreated {
		t.Fatalf("create project failed: %d %s", res.Code, res.Body.String())
	}
	var proj domain.Project
	_ = json.Unmarshal(res.Body.Bytes(), &proj)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/" + proj.ID + "/tasks", tok, `{"id":"t1","external_key":"#1","title_sanitized":"A","t_o":1,"t_m":2,"t_p":3,"status":"TODO"}`}), http.StatusCreated)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/" + proj.ID + "/tasks", tok, `{"id":"t2","external_key":"#2","title_sanitized":"B","t_o":1,"t_m":2,"t_p":3,"status":"TODO"}`}), http.StatusCreated)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/" + proj.ID + "/dependencies", tok, `{"pred_id":"t1","succ_id":"t2"}`}), http.StatusCreated)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPut, "/api/v1/projects/" + proj.ID + "/github", tok, `{"repo_owner":"carlinn1","repo_name":"TCC-01","webhook_secret":"whsec-123456"}`}), http.StatusOK)
	return pgRestartFixture{pg: pg, verifier: verifier, tok: tok, projID: proj.ID}
}

func mustStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("expected HTTP %d, got %d: %s", want, rec.Code, rec.Body.String())
	}
}

func assertAIAndDraftAfterRestart(t *testing.T, fx pgRestartFixture) {
	t.Helper()
	srv := NewServerWithUsers(NewStore(), fx.pg, fx.verifier)
	srv.aiClient = staticAIAgent(`{"action_type":"UPDATE_PROJECT_BASELINE","summary_text":"Ajustar t2"}`)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/" + fx.projID + "/ai/analyze", fx.tok, `{"mode":"what_if"}`}), http.StatusUnprocessableEntity)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/" + fx.projID + "/simulations", fx.tok, `{}`}), http.StatusOK)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/" + fx.projID + "/ai/analyze", fx.tok, `{"mode":"what_if"}`}), http.StatusOK)
	srv.aiClient = staticAIAgent(`{"action_type":"CREATE_DRAFT_RISK","summary_text":"Risco de atraso"}`)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects/" + fx.projID + "/ai/analyze", fx.tok, `{"mode":"draft_risk"}`}), http.StatusOK)

	srv3 := NewServerWithUsers(NewStore(), fx.pg, fx.verifier)
	hist := doJSON(srv3, jsonReq{http.MethodGet, "/api/v1/projects/" + fx.projID + "/simulations/history", fx.tok, ""})
	if hist.Code != http.StatusOK || !strings.Contains(hist.Body.String(), `"p85"`) {
		t.Fatalf("expected PG sim history: %d %s", hist.Code, hist.Body.String())
	}
	drafts := doJSON(srv3, jsonReq{http.MethodGet, "/api/v1/projects/" + fx.projID + "/draft-risks", fx.tok, ""})
	var list []DraftRiskRecord
	_ = json.Unmarshal(drafts.Body.Bytes(), &list)
	if len(list) == 0 || list[0].Status != "DRAFT" {
		t.Fatalf("expected canonical DRAFT status: %s", drafts.Body.String())
	}
	promo := doJSON(srv3, jsonReq{http.MethodPost, "/api/v1/projects/" + fx.projID + "/draft-risks/" + list[0].ID + "/decide", fx.tok, `{"decision":"PROMOTED"}`})
	mustStatus(t, promo, http.StatusOK)
	// GF-01 Option A: promoting draft queues Cat. 2 proposal; risks table is only updated after human approval.
	if fx.pg.promotedRisks != 0 {
		t.Fatalf("risks must remain untouched until Cat. 2 proposal is approved")
	}
	var promoBody struct {
		Proposal AIProposalRecord `json:"proposal"`
	}
	_ = json.Unmarshal(promo.Body.Bytes(), &promoBody)
	if promoBody.Proposal.ID == "" || promoBody.Proposal.ActionType != "ACTIVATE_OR_MITIGATE_RISK" {
		t.Fatalf("expected queued Cat. 2 proposal on PROMOTED, got %s", promo.Body.String())
	}
	mustStatus(t, doJSON(srv3, jsonReq{http.MethodPost, "/api/v1/projects/" + fx.projID + "/proposals/" + promoBody.Proposal.ID + "/decide", fx.tok, `{"decision":"APPROVED","confirmed":true,"justification":"Risco revisado e aprovado pelo gestor."}`}), http.StatusOK)
	if fx.pg.promotedRisks != 1 {
		t.Fatalf("expected promoted risk inserted into risks after Cat. 2 approval")
	}
}

// BDD-04/BDD-05: full PG16 persistence across core-pm restart without split-brain.
func TestPGPersistenceSurvivesCorePMRestartWithoutSplitBrain(t *testing.T) {
	t.Setenv("SIM_EXECUTION_MODE", "sync")
	fx := seedPGRestartFixture(t)
	if fx.pg.github[fx.projID].SyncStatus != "PENDING" {
		t.Fatalf("expected sync_status=PENDING")
	}
	srv2 := NewServerWithUsers(NewStore(), fx.pg, fx.verifier)
	mustStatus(t, doJSON(srv2, jsonReq{http.MethodPost, "/api/v1/projects/" + fx.projID + "/dependencies", fx.tok, `{"pred_id":"t2","succ_id":"t1"}`}), http.StatusBadRequest)
	assertAIAndDraftAfterRestart(t, fx)

	srvErr := NewServerWithUsers(NewStore(), fx.pg, fx.verifier)
	srvErr.store.tasks[fx.projID] = []domain.Task{{ID: "stale-ram"}}
	fx.pg.failTasksErr = errors.New("db down")
	mustStatus(t, doJSON(srvErr, jsonReq{http.MethodGet, "/api/v1/projects/" + fx.projID + "/tasks", fx.tok, ""}), http.StatusInternalServerError)
}

func sendSignedMemberWebhook(s *Server, deliveryID string) *httptest.ResponseRecorder {
	payload := []byte(`{"action":"removed","member":{"login":"devlogin"}}`)
	mac := hmac.New(sha256.New, []byte("whsec-xyz"))
	mac.Write(payload)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/github/p-wh", bytes.NewReader(payload))
	req.Header.Set("X-GitHub-Delivery", deliveryID)
	req.Header.Set("X-GitHub-Event", "member")
	req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

// BDD-06: atomic project creation rollback and durable webhook deduplication.
func TestPGCreateProjectRollbackAndWebhookDurableDedup(t *testing.T) {
	pg := newFakePGStore()
	verifier, _ := auth.NewVerifier("0123456789abcdef0123456789abcdef")
	srv := NewServerWithUsers(NewStore(), pg, verifier)
	mgr, _ := pg.CreateUser(context.Background(), storage.UserRecord{Name: "Mgr", Email: "mgr2@unb.br", PasswordHash: "x", Role: auth.RoleManager})
	dev, _ := pg.CreateUser(context.Background(), storage.UserRecord{Name: "Dev", Email: "dev2@unb.br", PasswordHash: "x", Role: auth.RoleDeveloper, GitHubUsername: "devlogin"})
	tok, _ := verifier.SignHS256(auth.Claims{Sub: mgr.ID, Role: auth.RoleManager, Exp: time.Now().Add(time.Hour).Unix()})

	pg.failMemberErr = errors.New("member insert failed")
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", tok, `{"id":"p-roll","name":"Rollback","target_days":10}`}), http.StatusInternalServerError)
	if _, exists := pg.projects["p-roll"]; exists {
		t.Fatalf("expected orphan project p-roll to be rolled back")
	}
	pg.failMemberErr = nil
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPost, "/api/v1/projects", tok, `{"id":"p-wh","name":"WH","target_days":10}`}), http.StatusCreated)
	_ = pg.UpsertProjectMember(context.Background(), storage.ProjectMember{ProjectID: "p-wh", UserID: dev.ID, Role: auth.RoleDeveloper, GitHubUsername: "devlogin"}, mgr.ID)
	mustStatus(t, doJSON(srv, jsonReq{http.MethodPut, "/api/v1/projects/p-wh/github", tok, `{"repo_owner":"carlinn1","repo_name":"TCC-01","webhook_secret":"whsec-xyz"}`}), http.StatusOK)

	mustStatus(t, sendSignedMemberWebhook(srv, "deliv-dup-1"), http.StatusAccepted)
	_ = pg.UpsertProjectMember(context.Background(), storage.ProjectMember{ProjectID: "p-wh", UserID: dev.ID, Role: auth.RoleDeveloper, GitHubUsername: "devlogin"}, mgr.ID)
	restarted := NewServerWithUsers(NewStore(), pg, verifier)
	if r2 := sendSignedMemberWebhook(restarted, "deliv-dup-1"); r2.Code != http.StatusOK || !strings.Contains(r2.Body.String(), "duplicate_ignored") {
		t.Fatalf("expected duplicate_ignored: %d %s", r2.Code, r2.Body.String())
	}
	if _, err := pg.GetMemberRole(context.Background(), "p-wh", dev.ID); err != nil {
		t.Fatalf("duplicate webhook must not remove dev again")
	}
	restarted.store.auditLogs["p-wh"] = []audit.LogEntry{{ProjectID: "p-wh", Seq: 99, ActionType: "STALE_RAM"}}
	delete(pg.audits, "p-wh")
	if aud := doJSON(restarted, jsonReq{http.MethodGet, "/api/v1/projects/p-wh/audit-logs", tok, ""}); aud.Code != http.StatusOK || strings.Contains(aud.Body.String(), "STALE_RAM") {
		t.Fatalf("expected empty PG audit_logs without RAM fallback: %d %s", aud.Code, aud.Body.String())
	}
}

type staticAIAgent string

func (s staticAIAgent) ListModels(_ context.Context) (aiModelsCatalog, error) {
	return aiModelsCatalog{DefaultLabel: "IA de teste", Mode: "stub", Providers: []aiProviderOption{}}, nil
}

func (s staticAIAgent) Propose(_ context.Context, _ aiProposeReq) (string, error) {
	return string(s), nil
}

type forbiddenCheck struct {
	label   string
	content string
	tokens  []string
}

func assertNoForbiddenTokens(t *testing.T, chk forbiddenCheck) {
	t.Helper()
	for _, forbidden := range chk.tokens {
		if strings.Contains(chk.content, forbidden) {
			t.Fatalf("%s must not reference %q", chk.label, forbidden)
		}
	}
}

func isServiceBoundaryLine(ln string) bool {
	if ln == "" || strings.HasPrefix(ln, "    ") || strings.HasPrefix(ln, "#") {
		return false
	}
	return strings.HasPrefix(ln, "  ") || !strings.HasPrefix(ln, " ")
}

func extractComposeServiceBlock(t *testing.T, compose, service string) string {
	t.Helper()
	header := "  " + service + ":"
	lines := strings.Split(strings.ReplaceAll(compose, "\r\n", "\n"), "\n")
	start := -1
	for i, line := range lines {
		if line == header {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatalf("service %q not found in compose file", service)
	}
	for i := start + 1; i < len(lines); i++ {
		if isServiceBoundaryLine(lines[i]) {
			return strings.Join(lines[start:i], "\n")
		}
	}
	return strings.Join(lines[start:], "\n")
}

func assertFileHasNoTokens(t *testing.T, path string, tokens []string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	assertNoForbiddenTokens(t, forbiddenCheck{label: path, content: string(raw), tokens: tokens})
}

// BDD-03: ai-agent and llm-egress-proxy sources stay isolated from SQL drivers and secrets.
func TestAIAgentAndProxySourceIsolation(t *testing.T) {
	sqlTokens := []string{"pgx", "libpq", "database/sql", "internal/storage"}
	assertGoListDepsFree(t, "./cmd/ai-agent", sqlTokens)
	assertGoListDepsFree(t, "./cmd/llm-egress-proxy", sqlTokens)
	envSQL := append(append([]string(nil), sqlTokens...), "DATABASE_URL")
	assertFileHasNoTokens(t, "../../cmd/ai-agent/main.go", envSQL)
	assertFileHasNoTokens(t, "../../cmd/ai-agent/handlers.go", envSQL)
	proxyTokens := append(append([]string(nil), envSQL...), "GEMINI_API_KEY", "NVIDIA_API_KEY", "GROQ_API_KEY", "OPENROUTER_API_KEY")
	assertFileHasNoTokens(t, "../../cmd/llm-egress-proxy/main.go", proxyTokens)
	assertFileHasNoTokens(t, "../../Dockerfile.ai-agent", []string{"internal/governance"})
}

// BDD-03: compose network boundaries isolate ai-agent, llm-egress-proxy, and core-pm.
func TestAIAgentIsolationFromDatabaseAndCoreNet(t *testing.T) {
	composeBytes, err := os.ReadFile("../../docker-compose.yml")
	if err != nil {
		t.Fatalf("read docker-compose.yml: %v", err)
	}
	compose := string(composeBytes)
	aiBlock := extractComposeServiceBlock(t, compose, "ai-agent")
	assertNoForbiddenTokens(t, forbiddenCheck{label: "ai-agent compose", content: aiBlock, tokens: []string{"DATABASE_URL", "core-net", "egress-net", "APP_DB_", "LLM_PROXY_URL"}})
	if !strings.Contains(aiBlock, "ai-isolated-net") || !strings.Contains(aiBlock, "HTTPS_PROXY") {
		t.Fatalf("ai-agent compose must use ai-isolated-net and HTTPS_PROXY")
	}
	proxyBlock := extractComposeServiceBlock(t, compose, "llm-egress-proxy")
	assertNoForbiddenTokens(t, forbiddenCheck{label: "llm-egress-proxy compose", content: proxyBlock, tokens: []string{"DATABASE_URL", "core-net", "APP_DB_", "alpine/socat", "GEMINI_API_KEY"}})
	if !strings.Contains(proxyBlock, "ai-isolated-net") || !strings.Contains(proxyBlock, "egress-net") {
		t.Fatalf("llm-egress-proxy compose must bridge ai-isolated-net and egress-net")
	}
	coreBlock := extractComposeServiceBlock(t, compose, "core-pm")
	assertNoForbiddenTokens(t, forbiddenCheck{label: "core-pm compose", content: coreBlock, tokens: []string{"GEMINI_API_KEY", "GEMINI_API", "NVIDIA_API_KEY", "NVIDIA_BUILD_API", "GROQ_API_KEY", "GROQ", "OPENROUTER_API_KEY", "OPEN_ROUTER", "LLM_PROVIDER", "HTTPS_PROXY", "LLM_PROXY_URL"}})
	prodBytes, err := os.ReadFile("../../docker-compose.production.yml")
	if err != nil {
		t.Fatalf("read docker-compose.production.yml: %v", err)
	}
	for _, svc := range []string{"ai-agent", "llm-egress-proxy"} {
		assertNoForbiddenTokens(t, forbiddenCheck{label: svc + " prod compose", content: extractComposeServiceBlock(t, string(prodBytes), svc), tokens: []string{"ports:", "DATABASE_URL", "core-net"}})
	}
}
