package storage

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PgxAdapter adapts *pgxpool.Pool to DBExecutor, translating pgx.ErrNoRows and 23505 (GF-07).
type PgxAdapter struct {
	pool *pgxpool.Pool
}

// NewPgxAdapter creates a DBExecutor backed by pgxpool.Pool.
func NewPgxAdapter(pool *pgxpool.Pool) (*PgxAdapter, error) {
	if pool == nil {
		return nil, errors.New("pgx pool is required")
	}
	return &PgxAdapter{pool: pool}, nil
}

type pgxRowWrapper struct{ row pgx.Row }

func (w pgxRowWrapper) Scan(dest ...any) error {
	return translatePgxErr(w.row.Scan(dest...))
}

type pgxRowsWrapper struct{ rows pgx.Rows }

func (w pgxRowsWrapper) Next() bool             { return w.rows.Next() }
func (w pgxRowsWrapper) Scan(dest ...any) error { return translatePgxErr(w.rows.Scan(dest...)) }
func (w pgxRowsWrapper) Close()                 { w.rows.Close() }
func (w pgxRowsWrapper) Err() error             { return translatePgxErr(w.rows.Err()) }

type pgxExecResult struct{ affected int64 }

func (r pgxExecResult) LastInsertId() (int64, error) { return 0, errors.New("unsupported") }
func (r pgxExecResult) RowsAffected() (int64, error) { return r.affected, nil }

// ExecContext executes a parameterized write query via pgxpool.
func (a *PgxAdapter) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	tag, err := a.pool.Exec(ctx, query, args...)
	if err != nil {
		return nil, translatePgxErr(err)
	}
	return pgxExecResult{affected: tag.RowsAffected()}, nil
}

// QueryRowContext executes a single-row query via pgxpool.
func (a *PgxAdapter) QueryRowContext(ctx context.Context, query string, args ...any) RowScanner {
	return pgxRowWrapper{row: a.pool.QueryRow(ctx, query, args...)}
}

// QueryContext executes a multi-row query via pgxpool.
func (a *PgxAdapter) QueryContext(ctx context.Context, query string, args ...any) (RowsScanner, error) {
	rows, err := a.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, translatePgxErr(err)
	}
	return pgxRowsWrapper{rows: rows}, nil
}

type pgxTxAdapter struct {
	tx pgx.Tx
}

func (a *pgxTxAdapter) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	tag, err := a.tx.Exec(ctx, query, args...)
	if err != nil {
		return nil, translatePgxErr(err)
	}
	return pgxExecResult{affected: tag.RowsAffected()}, nil
}

func (a *pgxTxAdapter) QueryRowContext(ctx context.Context, query string, args ...any) RowScanner {
	return pgxRowWrapper{row: a.tx.QueryRow(ctx, query, args...)}
}

func (a *pgxTxAdapter) QueryContext(ctx context.Context, query string, args ...any) (RowsScanner, error) {
	rows, err := a.tx.Query(ctx, query, args...)
	if err != nil {
		return nil, translatePgxErr(err)
	}
	return pgxRowsWrapper{rows: rows}, nil
}

// WithTx executes fn inside an ACID PostgreSQL transaction with guaranteed rollback on error (GF-06).
func (a *PgxAdapter) WithTx(ctx context.Context, fn func(tx DBExecutor) error) error {
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return translatePgxErr(err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()
	if err := fn(&pgxTxAdapter{tx: tx}); err != nil {
		return err
	}
	return translatePgxErr(tx.Commit(ctx))
}

func translatePgxErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return sql.ErrNoRows
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ErrConflict
	}
	return err
}
