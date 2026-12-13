package audit

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
)

const (
	auditPartitionPrefix          = "t_audit_event_"
	auditPartitionPrecreateMonths = 2
)

func auditPartitionName(year int, month time.Month) string {
	return fmt.Sprintf("%s%04d%02d", auditPartitionPrefix, year, int(month))
}

func parseAuditPartitionMonth(name string) (int, time.Month, bool) {
	suffix, ok := strings.CutPrefix(name, auditPartitionPrefix)
	if !ok || len(suffix) != 6 {
		return 0, 0, false
	}
	for i := range len(suffix) {
		if suffix[i] < '0' || suffix[i] > '9' {
			return 0, 0, false
		}
	}
	year, err := strconv.Atoi(suffix[:4])
	if err != nil {
		return 0, 0, false
	}
	month, err := strconv.Atoi(suffix[4:])
	if err != nil || month < 1 || month > 12 {
		return 0, 0, false
	}
	return year, time.Month(month), true
}

func auditMonthBoundsMS(year int, month time.Month) (int64, int64) {
	start := time.Date(year, month, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(year, month+1, 1, 0, 0, 0, 0, time.UTC)
	return start.UnixMilli(), end.UnixMilli()
}

// EnsurePartitions idempotently creates monthly range partitions on t_audit_event
// for the current UTC month and the next two UTC months.
func (m *Module) EnsurePartitions(ctx context.Context) error {
	var now int64
	if err := m.store.SQL(ctx).QueryRow(ctx,
		`SELECT FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint`).Scan(&now); err != nil {
		return fmt.Errorf("read audit partition time: %w", err)
	}
	return m.ensurePartitionsAt(ctx, now)
}

func (m *Module) ensurePartitionsAt(ctx context.Context, nowMS int64) error {
	base := time.UnixMilli(nowMS).UTC()
	baseYear, baseMonth := base.Year(), base.Month()
	return m.store.Tx(ctx, func(txCtx context.Context) error {
		conn := m.store.SQL(txCtx)
		if _, err := conn.Exec(txCtx, `SELECT pg_advisory_xact_lock(hashtextextended(COALESCE(current_schema(), ''), 173529021107))`); err != nil {
			return fmt.Errorf("lock audit partitions: %w", err)
		}
		for offset := 0; offset <= auditPartitionPrecreateMonths; offset++ {
			target := time.Date(baseYear, baseMonth+time.Month(offset), 1, 0, 0, 0, 0, time.UTC)
			name := auditPartitionName(target.Year(), target.Month())
			fromMS, toMS := auditMonthBoundsMS(target.Year(), target.Month())
			var exists bool
			if err := conn.QueryRow(txCtx, `SELECT EXISTS(
				SELECT 1
				FROM pg_inherits i
				JOIN pg_class p ON p.oid = i.inhparent
				JOIN pg_class c ON c.oid = i.inhrelid
				JOIN pg_namespace n ON n.oid = c.relnamespace
				WHERE n.nspname = current_schema() AND p.relname = 't_audit_event' AND c.relname = $1
			)`, name).Scan(&exists); err != nil {
				return fmt.Errorf("check audit partition %s: %w", name, err)
			}
			if exists {
				continue
			}
			if _, err := conn.Exec(txCtx, `LOCK TABLE t_audit_event IN SHARE UPDATE EXCLUSIVE MODE`); err != nil {
				return fmt.Errorf("lock audit table for %s: %w", name, err)
			}
			if _, err := conn.Exec(txCtx, `LOCK TABLE t_audit_event_default IN ACCESS EXCLUSIVE MODE`); err != nil {
				return fmt.Errorf("lock default audit partition for %s: %w", name, err)
			}
			var hasOverlap bool
			if err := conn.QueryRow(txCtx,
				`SELECT EXISTS(SELECT 1 FROM t_audit_event_default WHERE created_at >= $1 AND created_at < $2)`,
				fromMS, toMS,
			).Scan(&hasOverlap); err != nil {
				return fmt.Errorf("check default audit partition overlap for %s: %w", name, err)
			}
			if _, err := conn.Exec(txCtx, fmt.Sprintf(`CREATE TABLE %s (LIKE t_audit_event INCLUDING DEFAULTS INCLUDING CONSTRAINTS)`, name)); err != nil {
				return fmt.Errorf("create staging audit partition %s: %w", name, err)
			}
			var relocated int64
			if hasOverlap {
				tag, err := conn.Exec(txCtx, fmt.Sprintf(
					`WITH moved AS (DELETE FROM t_audit_event_default WHERE created_at >= $1 AND created_at < $2 RETURNING *) INSERT INTO %s SELECT * FROM moved`,
					name,
				), fromMS, toMS)
				if err != nil {
					return fmt.Errorf("relocate default audit events to %s: %w", name, err)
				}
				relocated = tag.RowsAffected()
			}
			if _, err := conn.Exec(txCtx, fmt.Sprintf(
				`ALTER TABLE t_audit_event ATTACH PARTITION %s FOR VALUES FROM (%d) TO (%d)`,
				name, fromMS, toMS,
			)); err != nil {
				return fmt.Errorf("attach audit partition %s: %w", name, err)
			}
			if hasOverlap {
				slog.WarnContext(txCtx, fmt.Sprintf("relocated %d audit events from t_audit_event_default into %s", relocated, name),
					"operation", "audit_partition_relocate", "outcome", "success", "partition", name, "relocated_count", relocated)
			}
		}
		return nil
	})
}

// CleanupHistory pre-creates future monthly partitions and drops monthly partitions
// whose entire UTC month ended on or before the configured retention cutoff.
func (m *Module) CleanupHistory(ctx context.Context) error {
	var now int64
	if err := m.store.SQL(ctx).QueryRow(ctx,
		`SELECT FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint`).Scan(&now); err != nil {
		return fmt.Errorf("read audit cleanup time: %w", err)
	}
	if err := m.ensurePartitionsAt(ctx, now); err != nil {
		return err
	}
	retentionDays := m.settings.RetentionDays
	if retentionDays <= 0 {
		return nil
	}
	cutoff := now - (time.Duration(retentionDays) * 24 * time.Hour).Milliseconds()
	rows, err := m.store.SQL(ctx).Query(ctx, `SELECT c.relname
        FROM pg_inherits i
        JOIN pg_class p ON p.oid = i.inhparent
        JOIN pg_class c ON c.oid = i.inhrelid
        JOIN pg_namespace n ON n.oid = c.relnamespace
        WHERE n.nspname = current_schema() AND p.relname = 't_audit_event'
        ORDER BY c.relname`)
	if err != nil {
		return fmt.Errorf("list audit partitions: %w", err)
	}
	var expired []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return fmt.Errorf("scan audit partition: %w", err)
		}
		year, month, ok := parseAuditPartitionMonth(name)
		if !ok {
			continue
		}
		_, endMS := auditMonthBoundsMS(year, month)
		if endMS <= cutoff {
			expired = append(expired, name)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate audit partitions: %w", err)
	}
	var dropped int64
	for _, name := range expired {
		if _, err := m.store.SQL(ctx).Exec(ctx, `DROP TABLE IF EXISTS `+name); err != nil {
			return fmt.Errorf("drop expired audit partition %s: %w", name, err)
		}
		dropped++
	}
	defaultTag, err := m.store.SQL(ctx).Exec(ctx, `DELETE FROM t_audit_event_default WHERE created_at < $1`, cutoff)
	if err != nil {
		return fmt.Errorf("delete expired default audit events: %w", err)
	}
	slog.InfoContext(ctx, fmt.Sprintf("dropped %d expired audit partitions and %d default rows before %d", dropped, defaultTag.RowsAffected(), cutoff),
		"operation", "audit_history_cleanup", "outcome", "success", "table", "t_audit_event",
		"dropped_count", dropped, "default_deleted_count", defaultTag.RowsAffected(), "cutoff_at", cutoff)
	return nil
}
