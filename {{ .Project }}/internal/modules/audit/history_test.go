package audit

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/auditctx"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestParseAuditPartitionMonth(t *testing.T) {
	t.Parallel()
	year, month, ok := parseAuditPartitionMonth("t_audit_event_202612")
	if !ok || year != 2026 || month != time.December {
		t.Fatalf("valid partition failed: %d %v %v", year, month, ok)
	}
	for _, invalid := range []string{"t_audit_event_default", "t_audit_event_202613", "t_audit_event_202600", "t_audit_event_2026", "other_202612", "t_audit_event_2026ab"} {
		if _, _, ok := parseAuditPartitionMonth(invalid); ok {
			t.Fatalf("invalid partition accepted: %s", invalid)
		}
	}
}

func TestEnsurePartitionsAndCleanupHistory(t *testing.T) {
	t.Parallel()
	m, store := openModule(t)
	ctx := t.Context()

	hasPartition := func(name string) bool {
		t.Helper()
		var exists bool
		if err := store.DB.QueryRow(ctx, `SELECT EXISTS(
			SELECT 1
			FROM pg_inherits i
			JOIN pg_class p ON p.oid = i.inhparent
			JOIN pg_class c ON c.oid = i.inhrelid
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = current_schema() AND p.relname = 't_audit_event' AND c.relname = $1
		)`, name).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		return exists
	}

	// Insert an event in the current UTC month while only t_audit_event_default exists.
	now := time.Now().UTC()
	curName := auditPartitionName(now.Year(), now.Month())
	mustRecord(t, m, auditctx.Event{
		Kind:       "login",
		Username:   "relocate-me",
		Module:     "auth",
		Method:     http.MethodPost,
		Path:       "/pub/login",
		Status:     200,
		OccurredAt: now.UnixMilli(),
	})

	// EnsurePartitions creates current + next 2 monthly partitions and relocates overlapping rows from default.
	if err := m.EnsurePartitions(ctx); err != nil {
		t.Fatalf("EnsurePartitions failed: %v", err)
	}
	for offset := 0; offset <= auditPartitionPrecreateMonths; offset++ {
		target := time.Date(now.Year(), now.Month()+time.Month(offset), 1, 0, 0, 0, 0, time.UTC)
		name := auditPartitionName(target.Year(), target.Month())
		if !hasPartition(name) {
			t.Fatalf("expected partition %s to exist", name)
		}
	}
	var relocatedCount, defaultCount int
	if err := store.DB.QueryRow(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE username = 'relocate-me'`, curName)).Scan(&relocatedCount); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_audit_event_default WHERE username = 'relocate-me'`).Scan(&defaultCount); err != nil {
		t.Fatal(err)
	}
	if relocatedCount != 1 || defaultCount != 0 {
		t.Fatalf("relocation counts: partition=%d default=%d", relocatedCount, defaultCount)
	}

	// Second EnsurePartitions call is an idempotent no-op.
	if err := m.EnsurePartitions(ctx); err != nil {
		t.Fatalf("idempotent EnsurePartitions failed: %v", err)
	}

	// Create an old expired partition (4 months ago) and an old default-partition row.
	expiredMonth := time.Date(now.Year(), now.Month()-4, 1, 0, 0, 0, 0, time.UTC)
	expiredName := auditPartitionName(expiredMonth.Year(), expiredMonth.Month())
	expFrom, expTo := auditMonthBoundsMS(expiredMonth.Year(), expiredMonth.Month())
	dbtest.Exec(t, store, fmt.Sprintf(`CREATE TABLE %s PARTITION OF t_audit_event FOR VALUES FROM (%d) TO (%d)`, expiredName, expFrom, expTo))
	veryOld := time.Date(2020, 1, 15, 0, 0, 0, 0, time.UTC).UnixMilli()
	mustRecord(t, m, auditctx.Event{
		Kind:       "login",
		Username:   "ancient-default",
		Module:     "auth",
		Method:     http.MethodPost,
		Path:       "/pub/login",
		Status:     200,
		OccurredAt: veryOld,
	})

	// RetentionDays == 0 keeps expired partitions and default rows intact.
	m.settings.RetentionDays = 0
	if err := m.CleanupHistory(ctx); err != nil {
		t.Fatalf("CleanupHistory(disabled) failed: %v", err)
	}
	if !hasPartition(expiredName) {
		t.Fatalf("disabled retention dropped %s", expiredName)
	}

	// RetentionDays == 30 drops expired monthly partition and deletes expired default rows while keeping current partitions.
	m.settings.RetentionDays = 30
	if err := m.CleanupHistory(ctx); err != nil {
		t.Fatalf("CleanupHistory failed: %v", err)
	}
	if hasPartition(expiredName) {
		t.Fatalf("expected expired partition %s to be dropped", expiredName)
	}
	if !hasPartition(curName) {
		t.Fatalf("current partition %s was unexpectedly dropped", curName)
	}
	var remainingAncient int
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_audit_event_default WHERE username = 'ancient-default'`).Scan(&remainingAncient); err != nil {
		t.Fatal(err)
	}
	if remainingAncient != 0 {
		t.Fatalf("expected ancient default row deleted, got %d", remainingAncient)
	}

	// Empty schema surfaces DDL/query errors.
	raw := openRawModule(t)
	if err := raw.EnsurePartitions(ctx); err == nil {
		t.Fatal("expected EnsurePartitions error on raw schema")
	}
	if err := raw.CleanupHistory(ctx); err == nil {
		t.Fatal("expected CleanupHistory error on raw schema")
	}
}
