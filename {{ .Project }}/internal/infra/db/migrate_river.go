package db

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
)

// Serialize each River migration across replicas. PostgreSQL requires a commit
// between adding an enum value and using it in a subsequent migration.
func migrateRiver(ctx context.Context, database Pool) error {
	var rawPool *pgxpool.Pool
	if pooled, ok := database.(*pgxpool.Pool); ok {
		rawPool = pooled
	}
	migrator, err := rivermigrate.New(riverpgxv5.New(rawPool), nil)
	if err != nil {
		return err
	}
	store := Store{DB: database}
	for {
		var done bool
		err := store.Tx(ctx, func(ctx context.Context) error {
			tx := store.SQL(ctx).(pgx.Tx)
			if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(1735290211, 5)"); err != nil {
				return err
			}
			result, err := migrator.MigrateTx(ctx, tx, rivermigrate.DirectionUp, &rivermigrate.MigrateOpts{MaxSteps: 1})
			if err == nil {
				done = len(result.Versions) == 0
			}
			return err
		})
		if err != nil {
			return fmt.Errorf("migrate River: %w", err)
		}
		if done {
			return nil
		}
	}
}
