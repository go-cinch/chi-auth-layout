package db

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestTransactions(t *testing.T) {
	state := &transactionState{}
	store := &Store{DB: &transactionPool{state: state}}
	if store.SQL(t.Context()) != store.DB {
		t.Fatal("SQL() did not return the database")
	}
	if store.InTx(t.Context()) {
		t.Fatal("InTx() was true outside transaction")
	}
	if err := store.Tx(t.Context(), func(ctx context.Context) error {
		if !store.InTx(ctx) {
			t.Fatal("InTx() was false inside transaction")
		}
		if _, ok := store.SQL(ctx).(pgx.Tx); !ok {
			t.Fatal("SQL() did not return the transaction")
		}
		if err := store.Tx(ctx, func(context.Context) error {
			t.Fatal("nested transaction callback must not run")
			return nil
		}); !errors.Is(err, ErrNestedTransaction) {
			t.Fatalf("nested Tx error = %v, want %v", err, ErrNestedTransaction)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if state.commits != 1 {
		t.Fatalf("commits = %d", state.commits)
	}
	handlerErr := io.EOF
	if err := store.Tx(t.Context(), func(context.Context) error { return handlerErr }); !errors.Is(err, handlerErr) {
		t.Fatalf("handler error = %v", err)
	}
	if state.rollbacks != 1 {
		t.Fatalf("rollbacks = %d", state.rollbacks)
	}
	rollbackStore := &Store{DB: &transactionPool{state: &transactionState{rollbackErr: errors.New("rollback failed")}}}
	if err := rollbackStore.Tx(t.Context(), func(context.Context) error { return handlerErr }); err == nil || !strings.Contains(err.Error(), "rollback failed") {
		t.Fatalf("rollback error = %v", err)
	}
	beginStore := &Store{DB: &transactionPool{state: &transactionState{beginErr: errors.New("begin failed")}}}
	if err := beginStore.Tx(t.Context(), func(context.Context) error { return nil }); err == nil {
		t.Fatal("begin error was ignored")
	}
	commitStore := &Store{DB: &transactionPool{state: &transactionState{commitErr: errors.New("commit failed")}}}
	if err := commitStore.Tx(t.Context(), func(context.Context) error { return nil }); err == nil {
		t.Fatal("commit error was ignored")
	}
}

func TestTransactionPanicRollsBack(t *testing.T) {
	for _, tc := range []struct {
		name        string
		rollbackErr error
	}{
		{name: "successful rollback"},
		{name: "failed rollback", rollbackErr: errors.New("rollback failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := &transactionState{rollbackErr: tc.rollbackErr}
			store := &Store{DB: &transactionPool{state: state}}
			panicValue := errors.New("handler panicked")
			var recovered any
			func() {
				defer func() { recovered = recover() }()
				_ = store.Tx(context.Background(), func(context.Context) error {
					panic(panicValue)
				})
			}()
			if recovered != panicValue {
				t.Fatalf("panic = %v, want %v", recovered, panicValue)
			}
			if state.rollbacks != 1 || state.commits != 0 {
				t.Fatalf("rollbacks = %d, commits = %d; want 1, 0", state.rollbacks, state.commits)
			}
			if state.inUse != 0 {
				t.Fatalf("connections still in use after panic = %d", state.inUse)
			}
		})
	}
}

type transactionState struct {
	beginErr    error
	commitErr   error
	rollbackErr error
	commits     int
	rollbacks   int
	inUse       int
}

type transactionPool struct {
	state *transactionState
}

type transactionTx struct {
	pgx.Tx
	state  *transactionState
	closed bool
}

func (p *transactionPool) Begin(context.Context) (pgx.Tx, error) {
	if p.state.beginErr != nil {
		return nil, p.state.beginErr
	}
	p.state.inUse++
	return &transactionTx{state: p.state}, nil
}

func (*transactionPool) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

func (*transactionPool) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, nil
}

func (*transactionPool) QueryRow(context.Context, string, ...any) pgx.Row {
	return nil
}

func (*transactionPool) Ping(context.Context) error { return nil }

func (*transactionPool) Close() {}

func (tx *transactionTx) Commit(context.Context) error {
	if tx.closed {
		return pgx.ErrTxClosed
	}
	tx.closed = true
	tx.state.inUse--
	tx.state.commits++
	return tx.state.commitErr
}

func (tx *transactionTx) Rollback(context.Context) error {
	if tx.closed {
		return pgx.ErrTxClosed
	}
	tx.closed = true
	tx.state.inUse--
	tx.state.rollbacks++
	return tx.state.rollbackErr
}
