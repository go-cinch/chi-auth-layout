package db

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type clockExecutor struct {
	sql string
	row pgx.Row
}

func (e *clockExecutor) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

func (e *clockExecutor) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, nil
}

func (e *clockExecutor) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	e.sql = sql
	return e.row
}

func (e *clockExecutor) Begin(context.Context) (pgx.Tx, error) { return nil, nil }

func (e *clockExecutor) Ping(context.Context) error { return nil }

func (e *clockExecutor) Close() {}

type clockRow struct {
	value int64
	err   error
}

func (r clockRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*dest[0].(*int64) = r.value
	return nil
}

func TestNowMS(t *testing.T) {
	const expectedSQL = "SELECT " + NowMSExpr
	executor := &clockExecutor{row: clockRow{value: 1700000000123}}
	store := &Store{DB: executor}

	got, err := store.NowMS(t.Context())
	if err != nil {
		t.Fatalf("NowMS() error = %v", err)
	}
	if got != 1700000000123 {
		t.Fatalf("NowMS() = %d, want 1700000000123", got)
	}
	if executor.sql != expectedSQL {
		t.Fatalf("NowMS() sql = %q, want %q", executor.sql, expectedSQL)
	}

	wantErr := errors.New("db unavailable")
	errExecutor := &clockExecutor{row: clockRow{err: wantErr}}
	if _, err := NowMS(t.Context(), errExecutor); !errors.Is(err, wantErr) {
		t.Fatalf("NowMS() error = %v, want %v", err, wantErr)
	}
}
