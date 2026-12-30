package storage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/carlinn1/tcc-sistema/internal/audit"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/simulation"
)

type fakeRow struct {
	vals []any
	err  error
}

func (f fakeRow) Scan(dest ...any) error {
	if f.err != nil {
		return f.err
	}
	for i := range dest {
		switch ptr := dest[i].(type) {
		case *string:
			*ptr = f.vals[i].(string)
		case *int64:
			*ptr = f.vals[i].(int64)
		case *int:
			*ptr = f.vals[i].(int)
		}
	}
	return nil
}

type fakeDB struct {
	lastQuery string
	lastArgs  []any
	nextRow   fakeRow
}

func (f *fakeDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.lastQuery = query
	f.lastArgs = args
	return nil, nil
}

func (f *fakeDB) QueryRowContext(_ context.Context, query string, args ...any) RowScanner {
	f.lastQuery = query
	f.lastArgs = args
	return f.nextRow
}

func (f *fakeDB) QueryContext(_ context.Context, query string, args ...any) (RowsScanner, error) {
	f.lastQuery = query
	f.lastArgs = args
	return nil, sql.ErrNoRows
}

func TestPostgresRepositoryAcquireJobSkipLocked(t *testing.T) {
	db := &fakeDB{nextRow: fakeRow{vals: []any{"job-1", "proj-1", int64(3), int64(42), 10000, float64(0.3), 1}}}
	repo, err := NewPostgresRepository(db)
	if err != nil {
		t.Fatalf("NewPostgresRepository failed: %v", err)
	}
	job, err := repo.AcquireNextJob(context.Background())
	if err != nil {
		t.Fatalf("AcquireNextJob failed: %v", err)
	}
	if !strings.Contains(db.lastQuery, "FOR UPDATE SKIP LOCKED") {
		t.Fatalf("expected FOR UPDATE SKIP LOCKED in query: %s", db.lastQuery)
	}
	if job.ID != "job-1" || job.BaseStateVersion != 3 || job.Config.Iterations != 10000 {
		t.Fatalf("unexpected job acquired: %+v", job)
	}

	db.nextRow = fakeRow{err: sql.ErrNoRows}
	if _, err := repo.AcquireNextJob(context.Background()); !errors.Is(err, simulation.ErrNoQueuedJobs) {
		t.Fatalf("expected ErrNoQueuedJobs, got %v", err)
	}
}

func TestPostgresRepositoryParameterizedWritesAndAudit(t *testing.T) {
	db := &fakeDB{}
	repo, _ := NewPostgresRepository(db)

	err := repo.CreateProject(context.Background(), domain.Project{
		ID: "p1", Name: "TCC2", TargetDays: 20, StateVersion: 1, BaselineVersion: 1, CRev: 0.80, Lambda: 4.0,
	})
	if err != nil || !strings.Contains(db.lastQuery, "$1") || len(db.lastArgs) != 7 {
		t.Fatalf("expected parameterized CreateProject, got err=%v args=%d", err, len(db.lastArgs))
	}

	db.nextRow = fakeRow{vals: []any{int64(1), strings.Repeat("a", 64)}}
	seq, hash, err := repo.AppendAuditLog(context.Background(), audit.LogEntry{
		ProjectID: "p1", ActorID: "mgr", ActionType: "APPROVE_CAT2", PayloadCanonical: `{"ok":true}`,
	})
	if err != nil || seq != 1 || len(hash) != 64 {
		t.Fatalf("unexpected AppendAuditLog result: seq=%d hash=%s err=%v", seq, hash, err)
	}
}
