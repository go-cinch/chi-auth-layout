package auth

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/riverqueue/river"
)

const (
	historyBatchSize          = 500
	historyMaxBatchesPerTable = 100
	historySnoozeDelay        = 5 * time.Second
	cooldownRetention         = 24 * time.Hour
)

// CleanupHistory removes expired temporary auth state using tiered retention:
// cooldown buckets 24h after retry_at, email tickets and sensitive-operation scan
// records after TicketRetentionDays (protecting active alert windows), and email
// recovery records after RecoveryRetentionDays. Each batch commits independently
// so cancellation/retries preserve progress.
func (e *EmailCodes) CleanupHistory(ctx context.Context) error {
	var now int64
	if err := e.store.SQL(ctx).QueryRow(ctx,
		`SELECT FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint`).Scan(&now); err != nil {
		return fmt.Errorf("read history cleanup time: %w", err)
	}
	ticketCutoff := now - (time.Duration(e.config.TicketRetentionDays) * 24 * time.Hour).Milliseconds()
	recoveryCutoff := now - (time.Duration(e.config.RecoveryRetentionDays) * 24 * time.Hour).Milliseconds()
	cooldownCutoff := now - cooldownRetention.Milliseconds()
	sensitiveOpCutoff := ticketCutoff
	if len(e.config.AlertTiers) > 0 {
		if maxWindowCutoff := now - e.config.AlertTiers[len(e.config.AlertTiers)-1].Window.Milliseconds(); maxWindowCutoff < sensitiveOpCutoff {
			sensitiveOpCutoff = maxWindowCutoff
		}
	}
	tables := []struct {
		name   string
		cutoff int64
		query  string
	}{
		{"t_auth_email_outbox", ticketCutoff, `WITH expired AS (
            SELECT id FROM t_auth_email_outbox WHERE expired_at < $1
            ORDER BY expired_at, id LIMIT $2 FOR UPDATE SKIP LOCKED
        ) DELETE FROM t_auth_email_outbox t USING expired WHERE t.id = expired.id`},
		{"t_auth_email_challenge", ticketCutoff, `WITH expired AS (
            SELECT id FROM t_auth_email_challenge WHERE expired_at < $1
            ORDER BY expired_at, id LIMIT $2 FOR UPDATE SKIP LOCKED
        ) DELETE FROM t_auth_email_challenge t USING expired WHERE t.id = expired.id`},
		{"t_auth_email_cooldown", cooldownCutoff, `WITH expired AS (
            SELECT id FROM t_auth_email_cooldown WHERE retry_at < $1
            ORDER BY retry_at, id LIMIT $2 FOR UPDATE SKIP LOCKED
        ) DELETE FROM t_auth_email_cooldown t USING expired WHERE t.id = expired.id`},
		{"t_sensitive_operation", sensitiveOpCutoff, `WITH expired AS (
            SELECT id FROM t_sensitive_operation WHERE scan_id IS NOT NULL AND created_at < $1
            ORDER BY created_at, id LIMIT $2 FOR UPDATE SKIP LOCKED
        ) DELETE FROM t_sensitive_operation t USING expired WHERE t.id = expired.id`},
		{"t_sensitive_operation", sensitiveOpCutoff, `WITH expired AS (
            SELECT id FROM t_sensitive_operation WHERE scan_id IS NULL AND created_at < $1
            ORDER BY created_at, id LIMIT $2 FOR UPDATE SKIP LOCKED
        ) DELETE FROM t_sensitive_operation t USING expired WHERE t.id = expired.id`},
		{"t_sensitive_scan", ticketCutoff, `WITH expired AS (
            SELECT s.id FROM t_sensitive_scan s WHERE s.created_at < $1
                AND NOT EXISTS (SELECT 1 FROM t_sensitive_operation o WHERE o.scan_id = s.id)
            ORDER BY s.created_at, s.id LIMIT $2 FOR UPDATE OF s SKIP LOCKED
        ) DELETE FROM t_sensitive_scan t USING expired WHERE t.id = expired.id`},
		{"t_auth_email_recovery", recoveryCutoff, `WITH expired AS (
            SELECT id FROM t_auth_email_recovery WHERE expired_at < $1
            ORDER BY expired_at, id LIMIT $2 FOR UPDATE SKIP LOCKED
        ) DELETE FROM t_auth_email_recovery t USING expired WHERE t.id = expired.id`},
	}
	var hasMore bool
	for _, table := range tables {
		var total int64
		for batch := range historyMaxBatchesPerTable {
			if err := ctx.Err(); err != nil {
				return err
			}
			result, err := e.store.SQL(ctx).Exec(ctx, table.query, table.cutoff, historyBatchSize)
			if err != nil {
				return fmt.Errorf("clean history from %s: %w", table.name, err)
			}
			count := result.RowsAffected()
			total += count
			if count < historyBatchSize {
				break
			}
			if batch == historyMaxBatchesPerTable-1 {
				hasMore = true
			}
		}
		slog.InfoContext(ctx, fmt.Sprintf("removed %d historical rows from %s before %d", total, table.name, table.cutoff),
			"operation", "auth_history_cleanup", "outcome", "success", "table", table.name,
			"deleted_count", total, "cutoff_at", table.cutoff)
	}
	if hasMore {
		return river.JobSnooze(historySnoozeDelay)
	}
	return nil
}
