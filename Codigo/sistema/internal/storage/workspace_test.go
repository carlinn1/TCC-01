package storage

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/domain"
)

type spyWorkspaceDB struct {
	queries []string
	args    [][]any
}

func (s *spyWorkspaceDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	s.queries = append(s.queries, query)
	s.args = append(s.args, args)
	return spyResult(1), nil
}
func (s *spyWorkspaceDB) QueryRowContext(_ context.Context, query string, args ...any) RowScanner {
	s.queries = append(s.queries, query)
	s.args = append(s.args, args)
	return spyEmptyRow{}
}
func (s *spyWorkspaceDB) QueryContext(_ context.Context, query string, args ...any) (RowsScanner, error) {
	s.queries = append(s.queries, query)
	s.args = append(s.args, args)
	return spyEmptyRows{}, nil
}

type spyResult int64

func (r spyResult) LastInsertId() (int64, error) { return 0, nil }
func (r spyResult) RowsAffected() (int64, error) { return int64(r), nil }

type spyEmptyRow struct{}

func (spyEmptyRow) Scan(...any) error { return sql.ErrNoRows }

type spyEmptyRows struct{}

func (spyEmptyRows) Next() bool        { return false }
func (spyEmptyRows) Scan(...any) error { return nil }
func (spyEmptyRows) Close()            {}
func (spyEmptyRows) Err() error        { return nil }

func assertParameterized007Queries(t *testing.T, db *spyWorkspaceDB) {
	t.Helper()
	if len(db.queries) != 9 {
		t.Fatalf("expected 9 SQL queries, got %d", len(db.queries))
	}
	for _, q := range db.queries {
		if !strings.Contains(q, "$1") {
			t.Fatalf("expected parameterized query with $1, got: %s", q)
		}
	}
	for _, col := range []string{"labels", "milestone", "opened_by_login", "closed_by_login", "assignees", "github_url", "opened_at", "closed_at"} {
		if !strings.Contains(db.queries[1], col) || !strings.Contains(db.queries[2], col) {
			t.Fatalf("task SQL missing column %q", col)
		}
	}
	if db.args[6][5] != "PENDING" {
		t.Fatalf("expected SyncStatus=PENDING passed as $6, got %v", db.args[6][5])
	}
}

// BDD-04: parameterized PG16 queries including 007 columns.
func TestWorkspacePostgresQueriesAreParameterizedAndPersist007Columns(t *testing.T) {
	db := &spyWorkspaceDB{}
	repo, err := NewPostgresRepository(db)
	if err != nil {
		t.Fatalf("NewPostgresRepository: %v", err)
	}
	ctx := context.Background()
	now := time.Now().UTC()
	_ = repo.UpsertProject(ctx, domain.Project{ID: "p1", Name: "TCC", TargetDays: 20, StateVersion: 1, BaselineVersion: 1, CRev: 0.8, Lambda: 4})
	_ = repo.UpsertTask(ctx, domain.Task{
		ID: "t1", ProjectID: "p1", ExternalKey: "#1", TitleSanitized: "Task",
		TO: 1, TM: 2, TP: 3, Status: domain.StatusTodo,
		Labels: []string{"bug"}, Milestone: "v1.0", OpenedByLogin: "alice",
		Assignees: []string{"bob"}, GitHubURL: "https://github.com/o/r/issues/1", OpenedAt: &now,
	})
	_, _ = repo.ListTasks(ctx, "p1")
	_, _ = repo.GetTaskByID(ctx, "p1", "t1")
	_, _ = repo.GetProject(ctx, "p1")
	_ = repo.AddDependency(ctx, domain.Dependency{ProjectID: "p1", PredID: "t1", SuccID: "t2"})
	_ = repo.UpsertGitHubIntegration(ctx, GitHubIntegrationRecord{ProjectID: "p1", RepoOwner: "carlinn1", RepoName: "TCC-01", AccessTokenEnc: "enc", SyncStatus: "PENDING"})
	_, _ = repo.GetGitHubIntegration(ctx, "p1")
	inserted, err := repo.InsertProjectEventIfNew(ctx, ProjectEventRecord{ID: "e1", ProjectID: "p1", DeliveryID: "d1", EventType: "PUSH", PayloadMeta: `{}`, ObservedAt: now})
	if err != nil || !inserted {
		t.Fatalf("InsertProjectEventIfNew: inserted=%v err=%v", inserted, err)
	}
	assertParameterized007Queries(t, db)
}
