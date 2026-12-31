package api

import (
	"context"
	"crypto/rand"
	"fmt"

	"github.com/carlinn1/tcc-sistema/internal/audit"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

// WorkspacePersister abstracts PostgreSQL 16 persistence for projects, tasks, dependencies, GitHub links and audit trails.
type WorkspacePersister interface {
	UpsertProject(ctx context.Context, p domain.Project) error
	ArchiveProject(ctx context.Context, projectID string) error
	ListProjectsByUser(ctx context.Context, userID string) ([]domain.Project, error)
	UpsertTask(ctx context.Context, t domain.Task) error
	ListTasks(ctx context.Context, projectID string) ([]domain.Task, error)
	AddDependency(ctx context.Context, d domain.Dependency) error
	ListDependencies(ctx context.Context, projectID string) ([]domain.Dependency, error)
	UpsertGitHubIntegration(ctx context.Context, rec storage.GitHubIntegrationRecord) error
	GetGitHubIntegration(ctx context.Context, projectID string) (storage.GitHubIntegrationRecord, error)
	ListAuditLogs(ctx context.Context, q storage.AuditLogQuery) ([]audit.LogEntry, error)
	ListAuditAnchors(ctx context.Context, projectID string) ([]storage.AnchorRecord, error)
	InsertAuditLog(ctx context.Context, in storage.AuditLogInput) error
	InsertProjectEvent(ctx context.Context, ev storage.ProjectEventRecord) error
	ListProjectEvents(ctx context.Context, projectID string) ([]storage.ProjectEventRecord, error)
}

type projectByIDPersister interface {
	GetProject(ctx context.Context, projectID string) (domain.Project, error)
}

type taskByIDPersister interface {
	GetTaskByID(ctx context.Context, projectID, taskID string) (domain.Task, error)
}

type projectEventIfNewPersister interface {
	InsertProjectEventIfNew(ctx context.Context, ev storage.ProjectEventRecord) (bool, error)
}

type projectEventFilterReader interface {
	ListProjectEventsByType(ctx context.Context, q storage.ProjectEventQuery) ([]storage.ProjectEventRecord, error)
}

type prTaskLookup interface {
	LookupPRTaskID(ctx context.Context, projectID string, prNumber int) (string, error)
}

type webhookTxPersister interface {
	ApplyWebhookEventTx(ctx context.Context, in storage.WebhookTxInput) (storage.WebhookTxResult, error)
}

type simulationQueuePersister interface {
	EnqueueSimulationJob(ctx context.Context, in storage.EnqueueJobInput) (storage.SimulationJobRecord, bool, error)
	GetSimulationJob(ctx context.Context, projectID, jobID string) (storage.SimulationJobRecord, error)
}

type auditAppender interface {
	AppendAuditLog(ctx context.Context, entry audit.LogEntry) (int64, string, error)
}

type governancePersister interface {
	RecordSimulationResult(ctx context.Context, in storage.SimulationPersistInput) error
	ListSimulationHistory(ctx context.Context, projectID string) ([]storage.SimulationHistoryRow, error)
	LatestBaselineScenarioID(ctx context.Context, projectID string) (string, error)
	LatestBaselineScenario(ctx context.Context, projectID string) (storage.BaselineScenarioRecord, error)
	ListActiveRisksByProject(ctx context.Context, projectID string) ([]domain.Risk, error)
	ListAllRisksByProject(ctx context.Context, projectID string) ([]domain.Risk, error)
	CountActiveDraftRisks(ctx context.Context, projectID string, baseStateVersion int64) (int, error)
	HasRecentEmpiricalEvent(ctx context.Context, q storage.EmpiricalEventQuery) (bool, error)
	InsertAIProposal(ctx context.Context, p storage.AIProposalStorageRecord) (storage.AIProposalStorageRecord, error)
	ListAIProposals(ctx context.Context, projectID string) ([]storage.AIProposalStorageRecord, error)
	DecideAIProposal(ctx context.Context, in storage.ProposalDecisionInput) (storage.AIProposalStorageRecord, error)
	ApplyApprovedProposalTx(ctx context.Context, in storage.ApplyProposalInput) (storage.AIProposalStorageRecord, error)
	InsertDraftRisk(ctx context.Context, d storage.DraftRiskStorageRecord) (storage.DraftRiskStorageRecord, error)
	InsertDraftRiskWithQuota(ctx context.Context, d storage.DraftRiskStorageRecord, maxQuota int) (storage.DraftRiskStorageRecord, error)
	ListDraftRisks(ctx context.Context, projectID string) ([]storage.DraftRiskStorageRecord, error)
	DecideDraftRisk(ctx context.Context, in storage.DraftDecisionInput) (storage.DraftRiskStorageRecord, error)
	PromoteDraftRiskToProposalTx(ctx context.Context, in storage.PromoteDraftInput) (storage.AIProposalStorageRecord, storage.DraftRiskStorageRecord, error)
	ExpireStaleGovernance(ctx context.Context, projectID string, currentVersion int64) error
	BumpProjectStateVersion(ctx context.Context, projectID string) error
}

// newUUIDv4 generates an RFC-4122 UUID v4 compatible with PostgreSQL 16 UUID columns (GF-02).
func newUUIDv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
