package db

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

type contextTxKey struct{}

func (s *Store) SQL(ctx context.Context) SQLExecutor {
	if tx, ok := ctx.Value(contextTxKey{}).(pgx.Tx); ok {
		return tx
	}
	return s.DB
}

func (s *Store) Tx(ctx context.Context, handler func(context.Context) error) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	// Ensure panic paths release the transaction; after completion this is a no-op.
	cleanupCtx := context.WithoutCancel(ctx)
	defer func() { _ = tx.Rollback(cleanupCtx) }()

	txCtx := context.WithValue(ctx, contextTxKey{}, tx)
	if err := handler(txCtx); err != nil {
		if rollbackErr := tx.Rollback(cleanupCtx); rollbackErr != nil && !errors.Is(rollbackErr, pgx.ErrTxClosed) {
			return fmt.Errorf("rollback transaction after %w: %v", err, rollbackErr)
		}
		return err
	}
	return tx.Commit(ctx)
}
