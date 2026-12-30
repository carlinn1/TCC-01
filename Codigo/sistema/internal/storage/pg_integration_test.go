package storage

import (
	"context"
	"errors"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/carlinn1/tcc-sistema/internal/audit"
	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/domain"
)

type pgIntEnv struct {
	ctx        context.Context
	appAdapter *PgxAdapter
	repo       *PostgresRepository
	projID     string
}

func assertSQLState(t *testing.T, err error, wantCode string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected SQLSTATE %s error, got nil", wantCode)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != wantCode {
		t.Fatalf("expected SQLSTATE %s, got %v", wantCode, err)
	}
}

func seedCoreAndAudit(t *testing.T, env pgIntEnv) UserRecord {
	t.Helper()
	user, err := env.repo.CreateUser(env.ctx, UserRecord{Name: "PG Integration", Email: "pg-int@unb.br", PasswordHash: "hash", Role: auth.RoleManager})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := env.repo.UpsertProject(env.ctx, domain.Project{ID: env.projID, Name: "PG16 Test", TargetDays: 10, StateVersion: 1, BaselineVersion: 1, CRev: 0.8, Lambda: 4}); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}
	if err := env.repo.UpsertTask(env.ctx, domain.Task{ID: "22222222-2222-4222-8222-222222222222", ProjectID: env.projID, ExternalKey: "#1", TitleSanitized: "T1", TO: 1, TM: 2, TP: 3, Status: domain.StatusTodo, Labels: []string{"p0"}, Milestone: "m1"}); err != nil {
		t.Fatalf("UpsertTask: %v", err)
	}
	if seq, hash, err := env.repo.AppendAuditLog(env.ctx, audit.LogEntry{ProjectID: env.projID, ActorID: user.ID, ActionType: "PG_TEST", PayloadCanonical: `{"ok":true}`}); err != nil || seq < 1 || len(hash) != 64 {
		t.Fatalf("AppendAuditLog failed: seq=%d hash=%s err=%v", seq, hash, err)
	}
	return user
}

func seedGitHubAndNotif(t *testing.T, env pgIntEnv, user UserRecord) {
	t.Helper()
	now := time.Now().UTC()
	if _, err := env.repo.UpsertNotification(env.ctx, NotificationRecord{ID: "33333333-3333-4333-8333-333333333333", ProjectID: env.projID, ProjectName: "PG16 Test", Repository: "o/r", RecipientID: user.ID, InvitedByID: user.ID, InvitedByName: user.Name, Role: auth.RoleAuditor, Status: "PENDING", CreatedAt: now}); err != nil {
		t.Fatalf("UpsertNotification (006): %v", err)
	}
	if err := env.repo.UpsertGitHubPullRequest(env.ctx, GitHubPRRecord{ID: "44444444-4444-4444-8444-444444444444", ProjectID: env.projID, Number: 1, Title: "PR1", State: "OPEN_REVIEW", Reviewers: []string{"bob"}, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("UpsertGitHubPullRequest (007): %v", err)
	}
	if err := env.repo.UpsertGitHubCommit(env.ctx, GitHubCommitRecord{ProjectID: env.projID, SHA: "abcdef1234", MessageSanitized: "init", Branch: "main", CommittedAt: now}); err != nil {
		t.Fatalf("UpsertGitHubCommit (007): %v", err)
	}
	if err := env.repo.UpsertCIRun(env.ctx, CIRunStorageRecord{ID: "55555555-5555-4555-8555-555555555555", ProjectID: env.projID, RunID: 99, WorkflowName: "CI", Conclusion: "success", Attempt: 1}); err != nil {
		t.Fatalf("UpsertCIRun (007): %v", err)
	}
}

func verifyRestrictedDenials(t *testing.T, env pgIntEnv) {
	t.Helper()
	t.Run("UPDATE audit_logs", func(t *testing.T) {
		_, err := env.appAdapter.ExecContext(env.ctx, `UPDATE audit_logs SET action_type = 'TAMPER' WHERE project_id = $1`, env.projID)
		assertSQLState(t, err, "42501")
	})
	t.Run("DELETE audit_logs", func(t *testing.T) {
		_, err := env.appAdapter.ExecContext(env.ctx, `DELETE FROM audit_logs WHERE project_id = $1`, env.projID)
		assertSQLState(t, err, "42501")
	})
	t.Run("TRUNCATE audit_logs", func(t *testing.T) {
		_, err := env.appAdapter.ExecContext(env.ctx, `TRUNCATE TABLE audit_logs`)
		assertSQLState(t, err, "42501")
	})
	t.Run("SELECT schema_migrations", func(t *testing.T) {
		var ver string
		assertSQLState(t, env.appAdapter.QueryRowContext(env.ctx, `SELECT version FROM schema_migrations LIMIT 1`).Scan(&ver), "42501")
	})
}

func setupMigratedAppEnv(t *testing.T, ctx context.Context, adminURL string) (pgIntEnv, func()) {
	t.Helper()
	adminPool, err := pgxpool.New(ctx, adminURL)
	if err != nil {
		t.Fatalf("admin pgxpool.New: %v", err)
	}
	adminAdapter, _ := NewPgxAdapter(adminPool)
	migFS := os.DirFS("../../migrations")
	if _, err := RunMigrations(ctx, adminAdapter, migFS); err != nil {
		adminPool.Close()
		t.Fatalf("RunMigrations #1: %v", err)
	}
	if rep2, err := RunMigrations(ctx, adminAdapter, migFS); err != nil || len(rep2.Applied) != 0 {
		adminPool.Close()
		t.Fatalf("RunMigrations #2 idempotency: rep=%+v err=%v", rep2, err)
	}
	const appPass = "integration-test-app-pass-2026"
	if err := ConfigureAppRolePassword(ctx, adminAdapter, AppRoleOptions{RoleName: "gdg_app_login", Password: appPass, EnforceStrong: true}); err != nil {
		adminPool.Close()
		t.Fatalf("ConfigureAppRolePassword: %v", err)
	}
	parsed, err := url.Parse(adminURL)
	if err != nil {
		adminPool.Close()
		t.Fatalf("parse admin URL: %v", err)
	}
	parsed.User = url.UserPassword("gdg_app_login", appPass)
	appPool, err := pgxpool.New(ctx, parsed.String())
	if err != nil {
		adminPool.Close()
		t.Fatalf("app pgxpool.New: %v", err)
	}
	appAdapter, _ := NewPgxAdapter(appPool)
	repo, _ := NewPostgresRepository(appAdapter)
	return pgIntEnv{ctx: ctx, appAdapter: appAdapter, repo: repo, projID: "11111111-1111-4111-8111-111111111111"}, func() {
		appPool.Close()
		adminPool.Close()
	}
}

// BDD-02: TestPostgres16MigrationAndRestrictedRole runs against a real PostgreSQL 16 instance when
// DATABASE_TEST_ADMIN_URL is set (skipped cleanly offline).
func TestPostgres16MigrationAndRestrictedRole(t *testing.T) {
	adminURL := os.Getenv("DATABASE_TEST_ADMIN_URL")
	if adminURL == "" {
		t.Skip("DATABASE_TEST_ADMIN_URL not set; skipping real PG16 integration test") // aegis-allow-skip: requires live PostgreSQL 16 (DATABASE_TEST_ADMIN_URL)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	env, cleanup := setupMigratedAppEnv(t, ctx, adminURL)
	defer cleanup()

	user := seedCoreAndAudit(t, env)
	seedGitHubAndNotif(t, env, user)
	verifyRestrictedDenials(t, env)
}
