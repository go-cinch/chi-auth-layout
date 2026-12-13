package db

import "context"

// NowMSExpr evaluates to the current PostgreSQL statement timestamp in Unix milliseconds.
const NowMSExpr = "FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint"

// NowMS returns the current PostgreSQL statement timestamp in Unix milliseconds.
func NowMS(ctx context.Context, executor SQLExecutor) (int64, error) {
	var now int64
	if err := executor.QueryRow(ctx, "SELECT "+NowMSExpr).Scan(&now); err != nil {
		return 0, err
	}
	return now, nil
}

// NowMS returns the current PostgreSQL statement timestamp in Unix milliseconds
// using the transaction bound to ctx, if any.
func (s *Store) NowMS(ctx context.Context) (int64, error) {
	return NowMS(ctx, s.SQL(ctx))
}
