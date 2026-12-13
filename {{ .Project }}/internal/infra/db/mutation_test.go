package db_test

import (
	"context"
	"errors"
	"testing"

	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestMutationTxRollbackAndCommit(t *testing.T) {
	store := dbtest.OpenRaw(t)
	dbtest.Exec(t, store, `CREATE TABLE mutation_probe (label TEXT NOT NULL)`)

	for _, outcome := range []string{"plain", "success", "change", "record"} {
		t.Run(outcome, func(t *testing.T) {
			dbtest.Exec(t, store, `TRUNCATE mutation_probe`)
			failure := errors.New("transaction failed")
			ctx := t.Context()
			recorded := false
			if outcome != "plain" {
				ctx = db.WithMutationRecorder(ctx, nil, func(tx context.Context) error {
					if store.SQL(tx) == store.DB {
						t.Fatal("recorder escaped transaction")
					}
					if _, err := store.SQL(tx).Exec(tx, `INSERT INTO mutation_probe (label) VALUES ('record')`); err != nil {
						return err
					}
					recorded = true
					if outcome == "record" {
						return failure
					}
					return nil
				})
			}
			if db.HasMutationRecorder(ctx) != (outcome != "plain") {
				t.Fatal("wrong recorder presence")
			}
			err := store.MutationTx(ctx, func(tx context.Context) error {
				if store.SQL(tx) == store.DB {
					t.Fatal("change escaped transaction")
				}
				if _, err := store.SQL(tx).Exec(tx, `INSERT INTO mutation_probe (label) VALUES ('change')`); err != nil {
					return err
				}
				if outcome == "change" {
					return failure
				}
				return nil
			})
			wantError := outcome == "change" || outcome == "record"
			if errors.Is(err, failure) != wantError {
				t.Fatal(err)
			}
			if recorded != (outcome != "plain" && outcome != "change") {
				t.Fatal("wrong recording outcome")
			}
			var count int
			if err := store.DB.QueryRow(t.Context(), `SELECT count(*) FROM mutation_probe`).Scan(&count); err != nil {
				t.Fatal(err)
			}
			wantCount := map[string]int{"plain": 1, "success": 2, "change": 0, "record": 0}[outcome]
			if count != wantCount {
				t.Fatalf("persisted rows = %d, want %d", count, wantCount)
			}
		})
	}
}

func TestMutationTxGuardsNilRecordAndStripsInnerRecorder(t *testing.T) {
	store := dbtest.OpenRaw(t)

	// Nil record callback must not panic, and callback tx clears recorder presence.
	prepared := false
	nilRecordCtx := db.WithMutationRecorder(t.Context(), func(tx context.Context) context.Context {
		prepared = true
		return tx
	}, nil)
	if err := store.MutationTx(nilRecordCtx, func(tx context.Context) error {
		if db.HasMutationRecorder(tx) {
			t.Fatal("mutation recorder remained attached inside MutationTx callback")
		}
		return nil
	}); err != nil {
		t.Fatalf("nil record MutationTx: %v", err)
	}
	if !prepared {
		t.Fatal("prepare was not called")
	}
}
