package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strings"
)

// migrationFile represents one versioned SQL file loaded from fs.FS.
type migrationFile struct {
	Version  string
	Name     string
	SQL      string
	Checksum string
}

// migrationReport summarizes one idempotent runner execution.
type migrationReport struct {
	Baselined []string
	Applied   []string
	Skipped   []string
}

// AppRoleOptions configures the restricted login role password safely without positional clutter (R15).
type AppRoleOptions struct {
	RoleName      string
	Password      string
	EnforceStrong bool
}

var (
	reMigrationFile = regexp.MustCompile(`^(\d{3}_[a-z0-9_]+)\.sql$`)
	reSQLRoleName   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
)

var baselineMarkers = []struct {
	prefix string
	query  string
}{
	{"001_", `SELECT EXISTS (SELECT 1 FROM pg_tables WHERE schemaname = 'public' AND tablename = 'projects')`},
	{"002_", `SELECT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'trg_audit_logs_chain_insert')`},
	{"003_", `SELECT EXISTS (SELECT 1 FROM pg_tables WHERE schemaname = 'public' AND tablename = 'users')`},
	{"004_", `SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'users' AND column_name = 'github_token_encrypted')`},
	{"005_", `SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'projects' AND column_name = 'archived_at')`},
	{"006_", `SELECT EXISTS (SELECT 1 FROM pg_tables WHERE schemaname = 'public' AND tablename = 'project_notifications')`},
	{"007_", `SELECT EXISTS (SELECT 1 FROM pg_tables WHERE schemaname = 'public' AND tablename = 'github_sync_cursors')`},
	{"008_", `SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'projects' AND column_name = 'icon_data_url')`},
	// 009 is baselined ONLY if gdg_app_login exists AND fn_audit_logs_chain_insert is SECURITY DEFINER (prosecdef = true).
	{"009_", `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'gdg_app_login') AND EXISTS (SELECT 1 FROM pg_proc WHERE proname = 'fn_audit_logs_chain_insert' AND prosecdef = true)`},
}

const (
	sqlMigrationLock = `SELECT pg_advisory_xact_lock(hashtextextended('gdg-schema-migrations-v1', 0))`

	sqlCreateSchemaMigrations = `
CREATE TABLE IF NOT EXISTS schema_migrations (
    version         TEXT PRIMARY KEY,
    checksum_sha256 CHAR(64) NOT NULL,
    applied_at      TIMESTAMPTZ NOT NULL DEFAULT now()
)`

	sqlRevokeSchemaMigrationsPublic = `REVOKE ALL ON TABLE schema_migrations FROM PUBLIC`

	sqlListAppliedMigrations = `SELECT version, checksum_sha256 FROM schema_migrations ORDER BY version ASC`

	sqlInsertAppliedMigration = `
INSERT INTO schema_migrations (version, checksum_sha256)
VALUES ($1, $2)`

	sqlSetAppRoleConfigUser = `SELECT set_config('gdg.app_user', $1, true)`
	sqlSetAppRoleConfigPass = `SELECT set_config('gdg.app_pass', $1, true)`
	sqlApplyAppRolePassword = `
DO $$
DECLARE
    v_role TEXT := current_setting('gdg.app_user');
    v_pass TEXT := current_setting('gdg.app_pass');
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = v_role) THEN
        RAISE EXCEPTION 'runtime role % does not exist', v_role;
    END IF;
    EXECUTE format('ALTER ROLE %I WITH LOGIN PASSWORD %L', v_role, v_pass);
END;
$$`
)

// loadMigrations reads and sorts *.sql migration files from fsys with deterministic SHA-256 checksums.
func loadMigrations(fsys fs.FS) ([]migrationFile, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("read migrations dir: %w", err)
	}
	files := make([]migrationFile, 0, len(entries))
	for _, ent := range entries {
		f, ok, err := readMigrationEntry(fsys, ent)
		if err != nil {
			return nil, err
		}
		if ok {
			files = append(files, f)
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Version < files[j].Version })
	return files, nil
}

func readMigrationEntry(fsys fs.FS, ent fs.DirEntry) (migrationFile, bool, error) {
	if ent.IsDir() {
		return migrationFile{}, false, nil
	}
	m := reMigrationFile.FindStringSubmatch(ent.Name())
	if m == nil {
		return migrationFile{}, false, nil
	}
	raw, err := fs.ReadFile(fsys, ent.Name())
	if err != nil {
		return migrationFile{}, false, fmt.Errorf("read migration %s: %w", ent.Name(), err)
	}
	normalized := strings.ReplaceAll(string(raw), "\r\n", "\n")
	sum := sha256.Sum256([]byte(normalized))
	return migrationFile{Version: m[1], Name: ent.Name(), SQL: normalized, Checksum: hex.EncodeToString(sum[:])}, true, nil
}

// RunMigrations applies unapplied SQL migrations inside a single transaction guarded by pg_advisory_xact_lock (GF-01/GF-02).
func RunMigrations(ctx context.Context, db DBExecutor, fsys fs.FS) (migrationReport, error) {
	files, err := loadMigrations(fsys)
	if err != nil {
		return migrationReport{}, err
	}
	if len(files) == 0 {
		return migrationReport{}, errors.New("no migration files found")
	}
	var report migrationReport
	err = runInTx(ctx, db, func(tx DBExecutor) error {
		var innerErr error
		report, innerErr = applyMigrationsInTx(ctx, tx, files)
		return innerErr
	})
	return report, err
}

func ensureMigrationState(ctx context.Context, tx DBExecutor) (map[string]string, error) {
	if _, err := tx.ExecContext(ctx, sqlMigrationLock); err != nil {
		return nil, fmt.Errorf("acquire migration advisory lock: %w", err)
	}
	if _, err := tx.ExecContext(ctx, sqlCreateSchemaMigrations); err != nil {
		return nil, fmt.Errorf("ensure schema_migrations: %w", err)
	}
	if _, err := tx.ExecContext(ctx, sqlRevokeSchemaMigrationsPublic); err != nil {
		return nil, fmt.Errorf("revoke schema_migrations from public: %w", err)
	}
	return loadAppliedMigrations(ctx, tx)
}

type migrationExecCtx struct {
	tx      DBExecutor
	files   []migrationFile
	applied map[string]string
}

func applyMigrationsInTx(ctx context.Context, tx DBExecutor, files []migrationFile) (migrationReport, error) {
	applied, err := ensureMigrationState(ctx, tx)
	if err != nil {
		return migrationReport{}, err
	}
	mctx := migrationExecCtx{tx: tx, files: files, applied: applied}
	var report migrationReport
	if len(applied) == 0 {
		baselined, err := baselineExistingSchema(ctx, mctx)
		if err != nil {
			return report, err
		}
		report.Baselined = baselined
	}
	return applyPendingMigrations(ctx, mctx, report)
}

func applyPendingMigrations(ctx context.Context, mctx migrationExecCtx, report migrationReport) (migrationReport, error) {
	for _, f := range mctx.files {
		skipped, err := applyOneMigration(ctx, mctx, f)
		if err != nil {
			return report, err
		}
		if skipped {
			report.Skipped = append(report.Skipped, f.Version)
		} else {
			report.Applied = append(report.Applied, f.Version)
		}
	}
	return report, nil
}

func applyOneMigration(ctx context.Context, mctx migrationExecCtx, f migrationFile) (bool, error) {
	if existingSum, ok := mctx.applied[f.Version]; ok {
		if strings.TrimSpace(existingSum) != f.Checksum {
			return false, fmt.Errorf("checksum mismatch for applied migration %s", f.Version)
		}
		return true, nil
	}
	if _, err := mctx.tx.ExecContext(ctx, f.SQL); err != nil {
		return false, fmt.Errorf("apply migration %s: %w", f.Version, err)
	}
	if _, err := mctx.tx.ExecContext(ctx, sqlInsertAppliedMigration, f.Version, f.Checksum); err != nil {
		return false, fmt.Errorf("record migration %s: %w", f.Version, err)
	}
	return false, nil
}

func loadAppliedMigrations(ctx context.Context, tx DBExecutor) (map[string]string, error) {
	rows, err := tx.QueryContext(ctx, sqlListAppliedMigrations)
	if err != nil {
		return nil, fmt.Errorf("list applied migrations: %w", err)
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var version, checksum string
		if err := rows.Scan(&version, &checksum); err != nil {
			return nil, fmt.Errorf("scan applied migration: %w", err)
		}
		out[version] = checksum
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate applied migrations: %w", err)
	}
	return out, nil
}

func baselineMarkerQuery(version string) string {
	for _, m := range baselineMarkers {
		if strings.HasPrefix(version, m.prefix) {
			return m.query
		}
	}
	return ""
}

func baselineExistingSchema(ctx context.Context, mctx migrationExecCtx) ([]string, error) {
	var hasProjects bool
	if err := mctx.tx.QueryRowContext(ctx, baselineMarkerQuery("001_")).Scan(&hasProjects); err != nil {
		return nil, fmt.Errorf("detect existing schema: %w", err)
	}
	if !hasProjects {
		return nil, nil
	}
	var baselined []string
	for _, f := range mctx.files {
		ok, err := checkAndRecordBaseline(ctx, mctx, f)
		if err != nil {
			return nil, err
		}
		if ok {
			baselined = append(baselined, f.Version)
		}
	}
	return baselined, nil
}

func checkAndRecordBaseline(ctx context.Context, mctx migrationExecCtx, f migrationFile) (bool, error) {
	q := baselineMarkerQuery(f.Version)
	if q == "" {
		return false, nil
	}
	var exists bool
	if err := mctx.tx.QueryRowContext(ctx, q).Scan(&exists); err != nil {
		return false, fmt.Errorf("check baseline marker %s: %w", f.Version, err)
	}
	if !exists {
		return false, nil
	}
	if _, err := mctx.tx.ExecContext(ctx, sqlInsertAppliedMigration, f.Version, f.Checksum); err != nil {
		return false, fmt.Errorf("record baseline %s: %w", f.Version, err)
	}
	mctx.applied[f.Version] = f.Checksum
	return true, nil
}

// ConfigureAppRolePassword sets or rotates the login password for the restricted runtime role
// using set_config(..., true) and format(%I/%L) inside a SINGLE explicit transaction (GF-03).
// The password is never interpolated directly into SQL text and never included in returned errors.
func ConfigureAppRolePassword(ctx context.Context, db DBExecutor, opts AppRoleOptions) error {
	role := strings.TrimSpace(opts.RoleName)
	if !reSQLRoleName.MatchString(role) {
		return errors.New("invalid runtime role identifier")
	}
	if opts.Password == "" {
		return errors.New("APP_DB_PASSWORD is required")
	}
	if opts.EnforceStrong && len(opts.Password) < 16 {
		return errors.New("APP_DB_PASSWORD must be at least 16 characters")
	}
	return runInTx(ctx, db, func(tx DBExecutor) error {
		if _, err := tx.ExecContext(ctx, sqlSetAppRoleConfigUser, role); err != nil {
			return errors.New("failed to bind runtime role configuration")
		}
		if _, err := tx.ExecContext(ctx, sqlSetAppRoleConfigPass, opts.Password); err != nil {
			return errors.New("failed to bind runtime password configuration")
		}
		if _, err := tx.ExecContext(ctx, sqlApplyAppRolePassword); err != nil {
			return fmt.Errorf("failed to configure login credentials for role %s", role)
		}
		return nil
	})
}

func runInTx(ctx context.Context, db DBExecutor, fn func(tx DBExecutor) error) error {
	if txDB, ok := db.(TxExecutor); ok {
		return txDB.WithTx(ctx, fn)
	}
	return fn(db)
}
