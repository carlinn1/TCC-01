package storage

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/carlinn1/tcc-sistema/internal/domain"
)

type spyWorkspaceDB struct {
	queries []string
}

func (s *spyWorkspaceDB) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	s.queries = append(s.queries, query)
	return nil, nil
}
func (s *spyWorkspaceDB) QueryRowContext(_ context.Context, query string, _ ...any) RowScanner {
	s.queries = append(s.queries, query)
	return spyEmptyRow{}
}
func (s *spyWorkspaceDB) QueryContext(_ context.Context, query string, _ ...any) (RowsScanner, error) {
	s.queries = append(s.queries, query)
	return spyEmptyRows{}, nil
}

type spyEmptyRow struct{}
func (spyEmptyRow) Scan(...any) error { return sql.ErrNoRows }

type spyEmptyRows struct{}
func (spyEmptyRows) Next() bool        { return false }
func (spyEmptyRows) Scan(...any) error { return nil }
func (spyEmptyRows) Close()            {}
func (spyEmptyRows) Err() error        { return nil }

func TestWorkspacePostgresQueriesAreParameterized(t *testing.T) {
	db := &spyWorkspaceDB{}
	repo, err := NewPostgresRepository(db)
	if err != nil {
		t.Fatalf("NewPostgresRepository: %v", err)
	}
	ctx := context.Background()
	_ = repo.UpsertProject(ctx, domain.Project{ID: "p1", Name: "TCC", TargetDays: 20, StateVersion: 1, BaselineVersion: 1, CRev: 0.8, Lambda: 4})
	_ = repo.UpsertTask(ctx, domain.Task{ID: "t1", ProjectID: "p1", ExternalKey: "#1", TitleSanitized: "Task", TO: 1, TM: 2, TP: 3, Status: domain.StatusTodo})
	_, _ = repo.ListTasks(ctx, "p1")
	_ = repo.AddDependency(ctx, domain.Dependency{ProjectID: "p1", PredID: "t1", SuccID: "t2"})
	_ = repo.UpsertGitHubIntegration(ctx, GitHubIntegrationRecord{ProjectID: "p1", RepoOwner: "carlinn1", RepoName: "TCC-01", AccessTokenEnc: "enc"})
	_, _ = repo.GetGitHubIntegration(ctx, "p1")

	if len(db.queries) != 6 {
		t.Fatalf("expected 6 SQL queries, got %d", len(db.queries))
	}
	for _, q := range db.queries {
		if !strings.Contains(q, "$1") {
			t.Fatalf("expected parameterized query with $1, got: %s", q)
		}
	}
}
