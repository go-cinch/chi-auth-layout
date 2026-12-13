package auth

import (
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestCleanupHistoryRemovesExpiredAndPreservesFresh(t *testing.T) {
	t.Parallel()
	e, store, _ := newEmailCodeTest(t)
	e.config.TicketRetentionDays = 7
	e.config.RecoveryRetentionDays = 30
	now := time.Now().UnixMilli()
	oldTicket := now - (8 * 24 * time.Hour).Milliseconds()
	freshTicket := now - (1 * 24 * time.Hour).Milliseconds()
	oldCooldown := now - (25 * time.Hour).Milliseconds()
	freshCooldown := now - (1 * time.Hour).Milliseconds()
	oldRecovery := now - (31 * 24 * time.Hour).Milliseconds()
	freshRecovery := now - (10 * 24 * time.Hour).Milliseconds()

	dbtest.Exec(t, store, `INSERT INTO t_auth_email_cooldown (cooldown_key, retry_at) VALUES ('old-bucket', $1), ('fresh-bucket', $2)`, oldCooldown, freshCooldown)
	dbtest.Exec(t, store, `INSERT INTO t_sensitive_scan (slot, completed, created_at) VALUES (1, TRUE, $1), (2, TRUE, $2)`, oldTicket, freshTicket)
	dbtest.Exec(t, store, `INSERT INTO t_sensitive_operation (user_id, operation_kind, permission_related, created_at) VALUES (3, 1, FALSE, $1), (3, 2, TRUE, $2)`, oldTicket, freshTicket)
	dbtest.Exec(t, store, `INSERT INTO t_auth_email_recovery (user_id, action, status, token_hash, old_email, new_email, created_at, expired_at) VALUES (3, 1, 1, $1, 'a@example.test', 'b@example.test', $2, $3), (3, 1, 1, $4, 'a@example.test', 'b@example.test', $5, $6)`, emailRecoveryTokenHash("old-tok"), oldRecovery-1000, oldRecovery, emailRecoveryTokenHash("fresh-tok"), freshRecovery-1000, freshRecovery)

	if err := e.CleanupHistory(t.Context()); err != nil {
		t.Fatal(err)
	}
	count := func(table string) int64 {
		t.Helper()
		var n int64
		if err := store.DB.QueryRow(t.Context(), `SELECT COUNT(*) FROM `+table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count("t_auth_email_cooldown"); n != 1 {
		t.Fatalf("cooldown remaining = %d, want 1", n)
	}
	if n := count("t_sensitive_operation"); n != 1 {
		t.Fatalf("sensitive_operation remaining = %d, want 1", n)
	}
	if n := count("t_sensitive_scan"); n != 1 {
		t.Fatalf("sensitive_scan remaining = %d, want 1", n)
	}
	if n := count("t_auth_email_recovery"); n != 1 {
		t.Fatalf("email_recovery remaining = %d, want 1", n)
	}
	if err := e.CleanupHistory(canceledContext(t)); err == nil {
		t.Fatal("canceled context should fail")
	}
}

func TestCleanupHistoryProtectsLongAlertWindow(t *testing.T) {
	t.Parallel()
	e, store, _ := newEmailCodeTest(t)
	e.config.TicketRetentionDays = 7
	e.config.RecoveryRetentionDays = 30
	e.config.AlertTiers = []AlertTier{
		{Window: 10 * 24 * time.Hour, Count: 5},
	}
	now := time.Now().UnixMilli()
	withinAlert := now - (8 * 24 * time.Hour).Milliseconds()
	olderThanAlert := now - (12 * 24 * time.Hour).Milliseconds()

	dbtest.Exec(t, store, `INSERT INTO t_sensitive_operation (user_id, operation_kind, permission_related, created_at) VALUES (3, 1, FALSE, $1), (3, 2, TRUE, $2)`, withinAlert, olderThanAlert)
	if err := e.CleanupHistory(t.Context()); err != nil {
		t.Fatal(err)
	}
	var remaining int64
	if err := store.DB.QueryRow(t.Context(), `SELECT COUNT(*) FROM t_sensitive_operation`).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 1 {
		t.Fatalf("alert-window operation remaining = %d, want 1", remaining)
	}
}
