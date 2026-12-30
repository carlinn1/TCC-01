package storage

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/simulation"
)

type queueResult int64

func (r queueResult) LastInsertId() (int64, error) { return 0, nil }
func (r queueResult) RowsAffected() (int64, error) { return int64(r), nil }

type queueSpyRow struct {
	scanFn func(dest ...any) error
}

func (r queueSpyRow) Scan(dest ...any) error { return r.scanFn(dest...) }

type queueSpyDB struct {
	queries []string
	args    [][]any
	rowFn   func(query string, args ...any) RowScanner
	execFn  func(query string, args ...any) (sql.Result, error)
}

func (db *queueSpyDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	db.queries = append(db.queries, query)
	db.args = append(db.args, args)
	if db.execFn != nil {
		return db.execFn(query, args...)
	}
	return queueResult(1), nil
}

func (db *queueSpyDB) QueryRowContext(_ context.Context, query string, args ...any) RowScanner {
	db.queries = append(db.queries, query)
	db.args = append(db.args, args)
	if db.rowFn != nil {
		return db.rowFn(query, args...)
	}
	return queueSpyRow{scanFn: func(dest ...any) error { return sql.ErrNoRows }}
}

func (db *queueSpyDB) QueryContext(_ context.Context, query string, _ ...any) (RowsScanner, error) {
	db.queries = append(db.queries, query)
	return nil, sql.ErrNoRows
}

func assertActiveDedup(t *testing.T, repo *PostgresRepository) {
	t.Helper()
	rec, dedup, err := repo.EnqueueSimulationJob(context.Background(), EnqueueJobInput{
		ID: "new-job", ProjectID: "p1", BaseStateVersion: 2,
		Seed: int64(simulation.DefaultSeed), Iterations: simulation.DefaultIterations, CorrelationRho: 0.3,
	})
	if err != nil || !dedup || rec.ID != "existing-job" {
		t.Fatalf("expected atomic dedup to existing-job, got rec=%+v dedup=%v err=%v", rec, dedup, err)
	}
}

func TestEnqueueDedupAndReclaimQueries(t *testing.T) {
	now := time.Now().UTC()
	db := &queueSpyDB{
		rowFn: func(query string, _ ...any) RowScanner {
			if strings.Contains(query, "INSERT INTO simulation_jobs") {
				return queueSpyRow{scanFn: func(_ ...any) error { return sql.ErrNoRows }}
			}
			return queueSpyRow{scanFn: func(dest ...any) error {
				*dest[0].(*string) = "existing-job"
				*dest[1].(*string) = "p1"
				*dest[2].(*int64) = 2
				*dest[3].(*int64) = int64(simulation.DefaultSeed)
				*dest[4].(*int) = simulation.DefaultIterations
				*dest[5].(*float64) = 0.3
				*dest[6].(*string) = "QUEUED"
				*dest[7].(*int) = 0
				*dest[8].(*string) = ""
				*dest[9].(*time.Time) = now
				return nil
			}}
		},
	}
	repo, _ := NewPostgresRepository(db)
	assertActiveDedup(t, repo)
	if _, _, err := repo.ReclaimStaleRunningJobs(context.Background(), 5*time.Minute); err != nil {
		t.Fatalf("ReclaimStaleRunningJobs failed: %v", err)
	}
	joined := strings.Join(db.queries, "\n")
	for _, want := range []string{"COALESCE(heartbeat_at, started_at)", "attempt_count >= $2", "heartbeat_at = NULL", "finished_at = NULL"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing expected reclaim SQL fragment %q", want)
		}
	}
	if err := repo.HeartbeatJob(context.Background(), "existing-job"); err != nil {
		t.Fatalf("HeartbeatJob failed: %v", err)
	}
	if last := db.queries[len(db.queries)-1]; !strings.Contains(last, "heartbeat_at = now()") || strings.Contains(last, "started_at") {
		t.Fatalf("HeartbeatJob must update heartbeat_at without touching started_at: %s", last)
	}
}

func TestCompleteJobTxMarksStaleAndSuppressesAlerts(t *testing.T) {
	db := &queueSpyDB{
		rowFn: func(query string, _ ...any) RowScanner {
			return queueSpyRow{scanFn: func(dest ...any) error {
				*dest[0].(*int64) = 5 // currentVersion > BaseStateVersion (3)
				return nil
			}}
		},
	}
	repo, _ := NewPostgresRepository(db)
	rec := &simulation.ScenarioRecord{
		JobID: "j1", ProjectID: "p1", BaseStateVersion: 3, CorrelationRho: 0.4,
		Result:       simulation.Result{TCPM: 5, MeanF: 6, P50: 6, P85: 8, P95: 9, ProbTarget: 0.4},
		Distribution: make([]int, 150), // must be capped <= MaxDistributionBins (100)
	}
	if err := repo.CompleteJobTx(context.Background(), simulation.CompleteJobInput{Rec: rec, TargetDays: 7.0, CritThreshold: 0.7}); err != nil {
		t.Fatalf("CompleteJobTx failed: %v", err)
	}
	if !rec.IsStale || len(rec.Alerts) != 0 {
		t.Fatalf("expected stale scenario with empty alerts, got stale=%v alerts=%+v", rec.IsStale, rec.Alerts)
	}
	if len(db.args[1][12].(string)) > 400 {
		t.Fatalf("expected compact JSONB distribution <= 100 bins, got len=%d", len(db.args[1][12].(string)))
	}
}

// BDD-07: EnqueueSimulationJob retries cleanly if an active job completes between INSERT ON CONFLICT and SELECT.
func TestEnqueueRetriesOnConcurrentCompletionRace(t *testing.T) {
	now := time.Now().UTC()
	insertCalls := 0
	db := &queueSpyDB{
		rowFn: func(query string, _ ...any) RowScanner {
			if strings.Contains(query, "INSERT INTO simulation_jobs") {
				insertCalls++
				if insertCalls == 1 {
					return queueSpyRow{scanFn: func(_ ...any) error { return sql.ErrNoRows }}
				}
				return queueSpyRow{scanFn: func(dest ...any) error {
					*dest[0].(*string) = "retry-job"
					*dest[1].(*string) = "p1"
					*dest[2].(*int64) = 2
					*dest[3].(*int64) = int64(simulation.DefaultSeed)
					*dest[4].(*int) = simulation.DefaultIterations
					*dest[5].(*float64) = 0.0
					*dest[6].(*string) = "QUEUED"
					*dest[7].(*int) = 0
					*dest[8].(*string) = ""
					*dest[9].(*time.Time) = now
					return nil
				}}
			}
			// Simulate job finishing just before SELECT active.
			return queueSpyRow{scanFn: func(_ ...any) error { return sql.ErrNoRows }}
		},
	}
	repo, _ := NewPostgresRepository(db)
	rec, dedup, err := repo.EnqueueSimulationJob(context.Background(), EnqueueJobInput{ID: "retry-job", ProjectID: "p1", BaseStateVersion: 2, Seed: 42, Iterations: 1000})
	if err != nil || dedup || rec.ID != "retry-job" || insertCalls != 2 {
		t.Fatalf("expected retry insert success on race, got rec=%+v dedup=%v inserts=%d err=%v", rec, dedup, insertCalls, err)
	}
}

// BDD-07: releaseFailedHydration requeues below MaxSimulationAttempts and fails permanently at max attempts.
func TestReleaseFailedHydrationRequeueVsPoisonPill(t *testing.T) {
	db := &queueSpyDB{}
	repo, _ := NewPostgresRepository(db)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // must still persist via context.WithoutCancel
	repo.releaseFailedHydration(ctx, &simulation.Job{ID: "j-retry", AttemptCount: 1}, "transient db error")
	repo.releaseFailedHydration(ctx, &simulation.Job{ID: "j-poison", AttemptCount: MaxSimulationAttempts}, "bad project")
	if len(db.queries) != 2 || !strings.Contains(db.queries[0], "status = 'QUEUED'") || !strings.Contains(db.queries[1], "status = 'FAILED'") {
		t.Fatalf("unexpected hydration release queries: %+v", db.queries)
	}
}
