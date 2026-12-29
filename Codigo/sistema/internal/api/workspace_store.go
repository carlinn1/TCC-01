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
	ListAuditLogs(ctx context.Context, projectID string, limit, offset int) ([]audit.LogEntry, error)
	ListAuditAnchors(ctx context.Context, projectID string) ([]storage.AnchorRecord, error)
	InsertAuditLog(ctx context.Context, projectID, actorID, actionType, payloadCanonical string) error
	InsertProjectEvent(ctx context.Context, ev storage.ProjectEventRecord) error
	ListProjectEvents(ctx context.Context, projectID string) ([]storage.ProjectEventRecord, error)
}

// newUUIDv4 generates an RFC-4122 UUID v4 compatible with PostgreSQL 16 UUID columns (GF-02).
func newUUIDv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
