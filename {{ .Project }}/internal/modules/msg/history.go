package msg

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/riverqueue/river"
)

const (
	historyBatchSize              = 20
	historyRecipientBatchSize     = 1000
	historyMaxBatchesPerTask      = 50
	historySnoozeDelay            = 5 * time.Second
	defaultExpiredRetentionDays   = 90
	defaultWithdrawnRetentionDays = 7
)

func (m *Module) SetRetention(expiredDays, withdrawnDays int) {
	if expiredDays < 0 {
		expiredDays = 0
	}
	if withdrawnDays < 0 {
		withdrawnDays = 0
	}
	m.expiredRetentionDays = expiredDays
	m.withdrawnRetentionDays = withdrawnDays
}

// CleanupHistory deletes soft-withdrawn (withdrawn_at IS NOT NULL) and expired
// (expired_at IS NOT NULL) messages past their configured retention windows in
// child-first bounded batches so large broadcast recipient tables never stall or
// time out a single cascading DELETE. Active targeted messages with expired_at IS NULL
// are never removed automatically.
func (m *Module) CleanupHistory(ctx context.Context) error {
	if m.expiredRetentionDays <= 0 && m.withdrawnRetentionDays <= 0 {
		return nil
	}
	var now int64
	if err := m.store.SQL(ctx).QueryRow(ctx,
		`SELECT FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint`).Scan(&now); err != nil {
		return fmt.Errorf("read message cleanup time: %w", err)
	}
	type task struct {
		reason      string
		cutoff      int64
		selectQuery string
		deleteQuery string
	}
	var tasks []task
	if m.withdrawnRetentionDays > 0 {
		tasks = append(tasks, task{
			reason: "withdrawn",
			cutoff: now - (time.Duration(m.withdrawnRetentionDays) * 24 * time.Hour).Milliseconds(),
			selectQuery: `SELECT id FROM t_msg WHERE withdrawn_at IS NOT NULL AND withdrawn_at < $1
                ORDER BY withdrawn_at, id LIMIT $2`,
			deleteQuery: `WITH doomed AS (
                SELECT m.id FROM t_msg m
                WHERE m.id = ANY($1) AND m.withdrawn_at IS NOT NULL AND m.withdrawn_at < $2
                    AND NOT EXISTS (SELECT 1 FROM t_msg_recipient r WHERE r.msg_id = m.id)
                ORDER BY m.id
                FOR UPDATE OF m SKIP LOCKED
            ) DELETE FROM t_msg t USING doomed WHERE t.id = doomed.id`,
		})
	}
	if m.expiredRetentionDays > 0 {
		tasks = append(tasks, task{
			reason: "expired",
			cutoff: now - (time.Duration(m.expiredRetentionDays) * 24 * time.Hour).Milliseconds(),
			selectQuery: `SELECT id FROM t_msg WHERE expired_at IS NOT NULL AND withdrawn_at IS NULL AND expired_at < $1
                ORDER BY expired_at, id LIMIT $2`,
			deleteQuery: `WITH doomed AS (
                SELECT m.id FROM t_msg m
                WHERE m.id = ANY($1) AND m.expired_at IS NOT NULL AND m.withdrawn_at IS NULL AND m.expired_at < $2
                    AND NOT EXISTS (SELECT 1 FROM t_msg_recipient r WHERE r.msg_id = m.id)
                ORDER BY m.id
                FOR UPDATE OF m SKIP LOCKED
            ) DELETE FROM t_msg t USING doomed WHERE t.id = doomed.id`,
		})
	}
	const deleteRecipientsQuery = `WITH batch AS (
        SELECT msg_id, user_id FROM t_msg_recipient WHERE msg_id = ANY($1)
        ORDER BY msg_id, user_id LIMIT $2 FOR UPDATE SKIP LOCKED
    ) DELETE FROM t_msg_recipient r USING batch WHERE r.msg_id = batch.msg_id AND r.user_id = batch.user_id`

	var hasMore bool
	for _, item := range tasks {
		var total int64
		for batch := range historyMaxBatchesPerTask {
			if err := ctx.Err(); err != nil {
				return err
			}
			ids, err := m.selectCleanupIDs(ctx, item.selectQuery, item.cutoff, historyBatchSize)
			if err != nil {
				return fmt.Errorf("select %s messages from t_msg: %w", item.reason, err)
			}
			if len(ids) == 0 {
				break
			}
			for {
				if err := ctx.Err(); err != nil {
					return err
				}
				recResult, err := m.store.SQL(ctx).Exec(ctx, deleteRecipientsQuery, ids, historyRecipientBatchSize)
				if err != nil {
					return fmt.Errorf("clean %s message recipients from t_msg_recipient: %w", item.reason, err)
				}
				if recResult.RowsAffected() < historyRecipientBatchSize {
					break
				}
			}
			result, err := m.store.SQL(ctx).Exec(ctx, item.deleteQuery, ids, item.cutoff)
			if err != nil {
				return fmt.Errorf("clean %s messages from t_msg: %w", item.reason, err)
			}
			deleted := result.RowsAffected()
			total += deleted
			if deleted == 0 || len(ids) < historyBatchSize {
				break
			}
			if batch == historyMaxBatchesPerTask-1 {
				hasMore = true
			}
		}
		slog.InfoContext(ctx, fmt.Sprintf("removed %d %s rows from t_msg before %d", total, item.reason, item.cutoff),
			"operation", "msg_history_cleanup", "outcome", "success", "table", "t_msg",
			"reason", item.reason, "deleted_count", total, "cutoff_at", item.cutoff)
	}
	if hasMore {
		return river.JobSnooze(historySnoozeDelay)
	}
	return nil
}

func (m *Module) selectCleanupIDs(ctx context.Context, query string, cutoff int64, limit int) ([]int64, error) {
	rows, err := m.store.SQL(ctx).Query(ctx, query, cutoff, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]int64, 0, limit)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}
