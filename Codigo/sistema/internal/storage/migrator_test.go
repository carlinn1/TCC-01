package storage

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"testing/fstest"
)

type migratorSpyDB struct {
	txCalls        int
	queries        []string
	argsList       [][]any
	applied        map[string]string
	markerExists   map[string]bool
	failOnExecSub  string
	failExecErr    error
	inTx           bool
	execInTxStates []bool
}

func newMigratorSpyDB() *migratorSpyDB {
	return &migratorSpyDB{
		applied:      make(map[string]string),
		markerExists: make(map[string]bool),
	}
}

func (s *migratorSpyDB) WithTx(_ context.Context, fn func(DBExecutor) error) error {
	s.txCalls++
	s.inTx = true
	defer func() { s.inTx = false }()
	return fn(s)
}

func (s *migratorSpyDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	s.queries = append(s.queries, query)
	s.argsList = append(s.argsList, args)
	s.execInTxStates = append(s.execInTxStates, s.inTx)
	if s.failOnExecSub != "" && strings.Contains(query, s.failOnExecSub) {
		return nil, s.failExecErr
	}
	if strings.Contains(query, "INSERT INTO schema_migrations") && len(args) == 2 {
		s.applied[args[0].(string)] = args[1].(string)
	}
	return nil, nil
}

func (s *migratorSpyDB) QueryRowContext(_ context.Context, query string, _ ...any) RowScanner {
	s.queries = append(s.queries, query)
	exists := false
	for k, v := range s.markerExists {
		if strings.Contains(query, k) {
			exists = v
			break
		}
	}
	return boolRow{val: exists}
}

func (s *migratorSpyDB) QueryContext(_ context.Context, query string, _ ...any) (RowsScanner, error) {
	s.queries = append(s.queries, query)
	rows := make([][2]string, 0, len(s.applied))
	for k, v := range s.applied {
		rows = append(rows, [2]string{k, v})
	}
	return &appliedRows{items: rows, idx: -1}, nil
}

type boolRow struct{ val bool }

func (b boolRow) Scan(dest ...any) error {
	*(dest[0].(*bool)) = b.val
	return nil
}

type appliedRows struct {
	items [][2]string
	idx   int
}

func (a *appliedRows) Next() bool {
	a.idx++
	return a.idx < len(a.items)
}
func (a *appliedRows) Scan(dest ...any) error {
	*(dest[0].(*string)) = a.items[a.idx][0]
	*(dest[1].(*string)) = a.items[a.idx][1]
	return nil
}
func (a *appliedRows) Close()     {}
func (a *appliedRows) Err() error { return nil }

// BDD-01: idempotent migration runner assertions.
func assertFreshMigrationRun(t *testing.T, db *migratorSpyDB, rep migrationReport) {
	t.Helper()
	if db.txCalls != 1 || len(rep.Applied) != 2 {
		t.Fatalf("expected 1 tx and 2 applied, got tx=%d applied=%+v", db.txCalls, rep.Applied)
	}
	joined := strings.Join(db.queries, "\n")
	if !strings.Contains(joined, "pg_advisory_xact_lock") {
		t.Fatalf("expected pg_advisory_xact_lock inside transaction")
	}
	if strings.Contains(joined, "FROM PUBLIC, gdg_app") {
		t.Fatalf("schema_migrations creation must revoke only from PUBLIC before 009 runs")
	}
}

func TestRunMigrationsFreshAndIdempotentWithAdvisoryXactLock(t *testing.T) {
	fsys := fstest.MapFS{
		"001_initial_schema.sql":       {Data: []byte("CREATE TABLE projects (id UUID);\r\n")},
		"009_gdg_app_login_grants.sql": {Data: []byte("GRANT SELECT ON projects TO gdg_app;\n")},
		"README.md":                    {Data: []byte("ignore me")},
	}
	db := newMigratorSpyDB()

	rep1, err := RunMigrations(context.Background(), db, fsys)
	if err != nil {
		t.Fatalf("first RunMigrations failed: %v", err)
	}
	assertFreshMigrationRun(t, db, rep1)

	rep2, err := RunMigrations(context.Background(), db, fsys)
	if err != nil || len(rep2.Applied) != 0 || len(rep2.Skipped) != 2 {
		t.Fatalf("expected idempotent skip of 2 migrations, got rep=%+v err=%v", rep2, err)
	}
	tampered := fstest.MapFS{
		"001_initial_schema.sql":       {Data: []byte("CREATE TABLE projects (id TEXT);\n")},
		"009_gdg_app_login_grants.sql": {Data: []byte("GRANT SELECT ON projects TO gdg_app;\n")},
	}
	if _, err := RunMigrations(context.Background(), db, tampered); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("expected checksum mismatch error, got %v", err)
	}
}

func TestRunMigrationsBaselineRequiresProSecDefFor009(t *testing.T) {
	fsys := fstest.MapFS{
		"001_initial_schema.sql":           {Data: []byte("SELECT 1;")},
		"002_audit_triggers_and_roles.sql": {Data: []byte("SELECT 2;")},
		"009_gdg_app_login_and_grants.sql": {Data: []byte("SELECT 9;")},
	}
	db := newMigratorSpyDB()
	db.markerExists["tablename = 'projects'"] = true
	db.markerExists["trg_audit_logs_chain_insert"] = true
	db.markerExists["prosecdef = true"] = false

	rep, err := RunMigrations(context.Background(), db, fsys)
	if err != nil || len(rep.Baselined) != 2 || len(rep.Applied) != 1 {
		t.Fatalf("expected 001/002 baselined and 009 applied, got rep=%+v err=%v", rep, err)
	}
	if q := baselineMarkerQuery("009_gdg_app_login_and_grants"); !strings.Contains(q, "gdg_app_login") || !strings.Contains(q, "prosecdef = true") {
		t.Fatalf("009 baseline marker missing role or prosecdef check: %s", q)
	}
}

func assertInvalidRoleOptionsRejected(t *testing.T, db *migratorSpyDB, secret string) {
	t.Helper()
	cases := []AppRoleOptions{
		{RoleName: "invalid; DROP TABLE x;", Password: secret, EnforceStrong: true},
		{RoleName: "gdg_app_login", Password: "", EnforceStrong: true},
		{RoleName: "gdg_app_login", Password: "short", EnforceStrong: true},
	}
	for _, tc := range cases {
		if err := ConfigureAppRolePassword(context.Background(), db, tc); err == nil {
			t.Fatalf("expected rejection for %+v", tc.RoleName)
		}
	}
}

func assertAppRoleTxAndRedaction(t *testing.T, db *migratorSpyDB, opts AppRoleOptions) {
	t.Helper()
	if db.txCalls != 1 || len(db.execInTxStates) != 3 {
		t.Fatalf("expected 3 statements inside 1 tx, got txCalls=%d states=%v", db.txCalls, db.execInTxStates)
	}
	for i, inTx := range db.execInTxStates {
		if !inTx {
			t.Fatalf("statement %d must run inside tx", i)
		}
	}
	if strings.Contains(strings.Join(db.queries, " "), opts.Password) {
		t.Fatalf("secret password must never be interpolated into SQL query text")
	}
}

func TestConfigureAppRolePasswordSameTxAndNoSecretLeak(t *testing.T) {
	db := newMigratorSpyDB()
	const secret = "super-secret-password-123456"
	assertInvalidRoleOptionsRejected(t, db, secret)

	opts := AppRoleOptions{RoleName: "gdg_app_login", Password: secret, EnforceStrong: true}
	if err := ConfigureAppRolePassword(context.Background(), db, opts); err != nil {
		t.Fatalf("ConfigureAppRolePassword failed: %v", err)
	}
	assertAppRoleTxAndRedaction(t, db, opts)
	db.failOnExecSub, db.failExecErr = "ALTER ROLE", sql.ErrConnDone
	if err := ConfigureAppRolePassword(context.Background(), db, opts); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("expected sanitized error without secret leak, got %v", err)
	}
}
