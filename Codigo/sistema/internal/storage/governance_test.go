package storage

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"
)

type govSpyDB struct {
	txCalls int
	queries []string
	args    [][]any
	row     RowScanner
}

func (g *govSpyDB) WithTx(_ context.Context, fn func(DBExecutor) error) error {
	g.txCalls++
	return fn(g)
}

func (g *govSpyDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	g.queries = append(g.queries, query)
	g.args = append(g.args, args)
	return spyResult(1), nil
}

func (g *govSpyDB) QueryRowContext(_ context.Context, query string, args ...any) RowScanner {
	g.queries = append(g.queries, query)
	g.args = append(g.args, args)
	if g.row != nil {
		return g.row
	}
	return govDraftRow{}
}

func (g *govSpyDB) QueryContext(_ context.Context, query string, args ...any) (RowsScanner, error) {
	g.queries = append(g.queries, query)
	g.args = append(g.args, args)
	return spyEmptyRows{}, nil
}

type govDraftRow struct{}

func (govDraftRow) Scan(dest ...any) error {
	now := time.Now().UTC()
	for i := range dest {
		switch p := dest[i].(type) {
		case *string:
			*p = "id-1"
		case *int64:
			*p = 2
		case *float64:
			*p = 0.35
		case *time.Time:
			*p = now
		}
	}
	return nil
}

// BDD-05: short transaction for simulation persistence and non-partial history filtering.
func TestGovernanceRecordSimulationUsesShortTxAndFiltersNonPartialHistory(t *testing.T) {
	db := &govSpyDB{}
	repo, _ := NewPostgresRepository(db)

	err := repo.RecordSimulationResult(context.Background(), SimulationPersistInput{
		JobID: "j1", ScenarioID: "s1", ProjectID: "p1", BaseStateVersion: 2,
		Seed: 42, Iterations: 2000, IsPartial: false,
		ScenarioMetrics: ScenarioMetrics{TCPM: 10, MeanF: 12, P50: 11, P85: 14, P95: 16},
		CritIndices:     map[string]float64{"t1": 0.9},
	})
	if err != nil {
		t.Fatalf("RecordSimulationResult failed: %v", err)
	}
	if db.txCalls != 1 || len(db.queries) != 2 {
		t.Fatalf("expected 1 short tx with 2 inserts, got txCalls=%d queries=%d", db.txCalls, len(db.queries))
	}
	if !strings.Contains(db.queries[0], "simulation_jobs") || !strings.Contains(db.queries[1], "simulation_scenarios") {
		t.Fatalf("unexpected queries: %v", db.queries)
	}

	_, _ = repo.ListSimulationHistory(context.Background(), "p1")
	if !strings.Contains(db.queries[2], "COALESCE(ss.is_partial, FALSE) = FALSE") {
		t.Fatalf("expected non-partial filter in ListSimulationHistory: %s", db.queries[2])
	}
}

func assertDraftPromotionQueries(t *testing.T, db *govSpyDB) {
	t.Helper()
	if db.txCalls != 1 || len(db.queries) != 3 {
		t.Fatalf("expected 1 tx with UPDATE draft_risks + INSERT risks, got txCalls=%d queries=%d", db.txCalls, len(db.queries))
	}
	if !strings.Contains(db.queries[1], "status = 'DRAFT'") || !strings.Contains(db.queries[2], "INSERT INTO risks") {
		t.Fatalf("expected guarded DRAFT transition + risks insert, got: %v", db.queries[1:])
	}
}

// BDD-05: ai_proposals JOIN simulation_scenarios and transactional draft promotion.
func TestGovernanceAIProposalsJoinScenariosAndDraftPromotionIsTransactional(t *testing.T) {
	db := &govSpyDB{}
	repo, _ := NewPostgresRepository(db)

	_, _ = repo.ListAIProposals(context.Background(), "p1")
	if !strings.Contains(db.queries[0], "JOIN simulation_scenarios ss ON ss.id = ap.scenario_id") || !strings.Contains(db.queries[0], "ss.project_id = $1") {
		t.Fatalf("ListAIProposals must join simulation_scenarios for anti-IDOR scoping: %s", db.queries[0])
	}
	if _, err := repo.DecideDraftRisk(context.Background(), DraftDecisionInput{ProjectID: "p1", DraftID: "d1", Decision: "ACTIVE", NewRiskID: "r1"}); err == nil {
		t.Fatalf("invalid legacy status ACTIVE must be rejected")
	}
	updated, err := repo.DecideDraftRisk(context.Background(), DraftDecisionInput{ProjectID: "p1", DraftID: "d1", Decision: "PROMOTED", NewRiskID: "r1"})
	if err != nil || updated.ID == "" {
		t.Fatalf("DecideDraftRisk PROMOTED failed: rec=%+v err=%v", updated, err)
	}
	assertDraftPromotionQueries(t, db)
}
