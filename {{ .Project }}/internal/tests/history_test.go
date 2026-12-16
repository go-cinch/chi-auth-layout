package tests

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/config"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/infra/jobs"
	"{{ .Computed.module_name_final }}/internal/modules/audit"
	"{{ .Computed.module_name_final }}/internal/modules/auth"
	"{{ .Computed.module_name_final }}/internal/modules/msg"
)

type disabledHistorySender struct{}

func (disabledHistorySender) Ready() bool { return false }

func (disabledHistorySender) SendHTML(context.Context, string, string, string, string) error {
	panic("cleanup must not send email with disabled transport")
}

func TestHistoryMaintenanceBaselineSchema(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	ctx := t.Context()
	for _, name := range []string{
		"idx_user_group_member",
		"idx_user_created_at", "idx_user_last_logged_in_at", "idx_user_status",
		"idx_audit_event_username_time",
		"idx_auth_email_challenge_browser", "idx_auth_email_challenge_unlink_owner",
		"idx_auth_email_challenge_expiry", "idx_auth_email_challenge_user",
		"idx_auth_email_outbox_expiry", "idx_auth_email_outbox_user",
		"uk_auth_email_outbox_challenge",
		"idx_auth_email_cooldown_retry", "idx_auth_email_recovery_expiry",
		"idx_sensitive_scan_created",
		"idx_sensitive_operation_pending", "idx_sensitive_operation_scan",
		"idx_sensitive_operation_claimed_created",
		"uk_msg_sender_request_key", "idx_msg_expiry", "idx_msg_withdrawn",
	} {
		var exists bool
		if err := store.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_indexes
            WHERE schemaname=current_schema() AND indexname=$1)`, name).Scan(&exists); err != nil || !exists {
			t.Fatal("missing expected index", name, exists, err)
		}
	}
	for name, fragments := range map[string][]string{
		"idx_audit_event_username_time":         {"(username, kind, created_at DESC, id DESC)", "WHERE"},
		"idx_auth_email_challenge_browser":      {"(browser_uuid, purpose, created_at DESC, id DESC)", "NOT consumed"},
		"idx_auth_email_challenge_user":         {"(user_id, consumed)", "user_id IS NOT NULL"},
		"idx_auth_email_challenge_unlink_owner": {"(user_id, created_at DESC, id DESC)", "purpose = 5"},
		"idx_auth_email_outbox_user":            {"(user_id, status)"},
		"idx_sensitive_operation_claimed_created": {"(created_at, id)", "scan_id IS NOT NULL"},
		"idx_msg_expiry":                        {"(expired_at, id)", "expired_at IS NOT NULL", "withdrawn_at IS NULL"},
		"idx_msg_withdrawn":                     {"(withdrawn_at, id)", "withdrawn_at IS NOT NULL"},
	} {
		var def string
		if err := store.DB.QueryRow(ctx, `SELECT indexdef FROM pg_indexes
            WHERE schemaname=current_schema() AND indexname=$1`, name).Scan(&def); err != nil {
			t.Fatalf("read indexdef %s: %v", name, err)
		}
		for _, fragment := range fragments {
			if !strings.Contains(def, fragment) {
				t.Fatalf("index %s definition %q missing %q", name, def, fragment)
			}
		}
	}
}

func TestHistoryRetentionAndRiverWithoutSMTP(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	ctx := t.Context()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := store.DB.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UnixMilli()
	day := (24 * time.Hour).Milliseconds()
	hour := time.Hour.Milliseconds()
	oldTicket := now - 8*day
	recentTicket := now - 6*day
	oldCooldown := now - 25*hour
	recentCooldown := now - 23*hour
	oldRecovery := now - 31*day
	recentRecovery := now - 29*day
	oldExpiredMsg := now - 91*day
	recentExpiredMsg := now - 89*day
	veryOld := now - 120*day
	future := now + hour

	// More than two batches, plus old-created but recently expired/active tickets (default 7d).
	exec(`INSERT INTO t_auth_email_challenge
        (verification_id,created_at,browser_uuid,purpose,identifier,recipient,credential_version,code_hash,expired_at)
        SELECT 'old-'||n,$1,'836be6df-8db4-4890-a888-a6c02b371b2c',1,'fixture','',0,decode(repeat('ab',32),'hex'),$2 FROM generate_series(1,1001) n`, oldTicket-1000, oldTicket)
	exec(`INSERT INTO t_auth_email_challenge
        (verification_id,created_at,browser_uuid,purpose,identifier,recipient,credential_version,code_hash,expired_at)
        VALUES ('recent',$1,'836be6df-8db4-4890-a888-a6c02b371b2c',1,'fixture','',0,decode(repeat('ab',32),'hex'),$2), ('active',$1,'836be6df-8db4-4890-a888-a6c02b371b2c',1,'fixture','',0,decode(repeat('ab',32),'hex'),$3)`, oldTicket-1000, recentTicket, future)
	exec(`INSERT INTO t_auth_email_outbox
        (ticket_id,created_at,user_id,purpose,recipient,credential_version,expired_at,delivery_mac)
        SELECT 'old-outbox-'||n,$1,1,11,'old@example.test',1,$2,decode(repeat('ab',32),'hex') FROM generate_series(1,1001) n`, oldTicket-1000, oldTicket)
	exec(`INSERT INTO t_auth_email_outbox
        (ticket_id,created_at,user_id,purpose,recipient,credential_version,expired_at,delivery_mac)
        VALUES ('recent-outbox',$1,1,11,'recent@example.test',1,$2,decode(repeat('ab',32),'hex')), ('active-outbox',$1,1,11,'active@example.test',1,$3,decode(repeat('ab',32),'hex'))`, oldTicket-1000, recentTicket, future)
	// Cooldowns use built-in 24h retention after retry_at.
	exec(`INSERT INTO t_auth_email_cooldown(cooldown_key,created_at,retry_at)
        VALUES ('old',$1,$1),('recent',$1,$2),('renewed',$1,$3)`, oldCooldown, recentCooldown, future)
	// Sensitive scans and both claimed and unclaimed sensitive operations (default 7d).
	exec(`INSERT INTO t_sensitive_scan(id,slot,created_at)
        VALUES (10001,-1,$1),(10002,-2,$2),(10003,-3,$1),(10004,-4,$1)`, oldTicket, recentTicket)
	exec(`INSERT INTO t_sensitive_operation(user_id,scan_id,operation_kind)
        VALUES (1,10003,2),(1,NULL,2)`)
	exec(`INSERT INTO t_sensitive_operation(user_id,scan_id,operation_kind,created_at)
        VALUES (1,10004,2,$1),(1,NULL,2,$1)`, oldTicket)
	// Recovery records use 30d retention after expired_at (independent of 7d ticket retention).
	exec(`INSERT INTO t_auth_email_recovery(user_id,created_at,expired_at,action,status,old_email,new_email,token_hash)
        VALUES
        (1,$1,$2,2,1,'old-rec@example.test',NULL,decode(repeat('11',32),'hex')),
        (1,$1,$3,2,1,'recent-rec@example.test',NULL,decode(repeat('22',32),'hex')),
        (1,$1,$4,2,1,'active-rec@example.test',NULL,decode(repeat('33',32),'hex'))`, oldRecovery-1000, oldRecovery, recentRecovery, future)
	// Audit events are stored in monthly range partitions and dropped by partition in audit_history_cleanup.
	limits, _ := pagination.New(100, 100)
	auditSettings := config.DefaultAudit()
	auditSettings.RetentionDays = 30
	auditModule := audit.New(store, limits, auditSettings)
	if err := auditModule.EnsurePartitions(ctx); err != nil {
		t.Fatal(err)
	}
	nowUTC := time.UnixMilli(now).UTC()
	oldMonth := time.Date(nowUTC.Year(), nowUTC.Month()-3, 1, 0, 0, 0, 0, time.UTC)
	oldMonthEnd := time.Date(oldMonth.Year(), oldMonth.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	oldPartName := fmt.Sprintf("t_audit_event_%04d%02d", oldMonth.Year(), int(oldMonth.Month()))
	exec(fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s PARTITION OF t_audit_event FOR VALUES FROM (%d) TO (%d)`,
		oldPartName, oldMonth.UnixMilli(), oldMonthEnd.UnixMilli()))
	exec(`INSERT INTO t_audit_event(created_at,duration_ms,kind,status,module,path)
        VALUES ($1,1,1,200,'auth','/pub/login'),($2,1,1,200,'auth','/pub/login')`, oldMonth.Add(time.Hour).UnixMilli(), now)
	// Messages cleaned by independent msg_history_cleanup River job (90d expired, 7d withdrawn).
	// Row 9006 is expired >90d ago but withdrawn <7d ago: expired pass must not prematurely drop its withdrawn tombstone.
	exec(`INSERT INTO t_msg(id,created_at,updated_at,sender_id,published_at,expired_at,withdrawn_at,type,scope,title,content)
        VALUES
        (9001,$1,$1,1,$1,$2,NULL,1,2,'old-expired','body'),
        (9002,$1,$1,1,$1,$3,NULL,1,2,'recent-expired','body'),
        (9003,$1,$1,1,$1,NULL,NULL,1,2,'permanent','body'),
        (9004,$4,$4,1,$4,$6,$4,1,1,'old-withdrawn','body'),
        (9005,$5,$5,1,$5,$6,$5,1,1,'recent-withdrawn','body'),
        (9006,$1,$5,1,$1,$2,$5,1,1,'expired-but-recently-withdrawn','body')`, veryOld, oldExpiredMsg, recentExpiredMsg, oldTicket, recentTicket, future)
	exec(`INSERT INTO t_msg_recipient(msg_id,user_id) VALUES (9001,1),(9002,1)`)

	msgModule := msg.New(store, limits)

	codes, err := auth.NewEmailCodes(store, disabledHistorySender{}, auth.EmailConfig{
		CodeTTL: time.Minute, ResendInterval: time.Minute, SendLimit: 3, MaxAttempts: 3,
	}, strings.Repeat("k", 64))
	if err != nil {
		t.Fatal(err)
	}
	registry := jobs.NewRegistry()
	codes.RegisterRiver(registry)
	auditModule.River(registry)
	msgModule.River(registry)

	stop, err := jobs.Start(ctx, store, registry)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	for _, kind := range []string{"auth_history_cleanup", "audit_history_cleanup", "msg_history_cleanup", "msg_expire_status"} {
		done := false
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
			var completed int
			if err := store.DB.QueryRow(ctx, `SELECT count(*) FROM river_job
                WHERE kind=$1 AND state='completed'`, kind).Scan(&completed); err != nil {
				t.Fatal(err)
			}
			if completed > 0 {
				done = true
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if !done {
			t.Fatalf("startup cleanup job %s did not complete without SMTP", kind)
		}
	}
	count := func(query string, want int) {
		t.Helper()
		var got int
		if err := store.DB.QueryRow(ctx, query).Scan(&got); err != nil || got != want {
			t.Fatalf("%s: got %d want %d: %v", query, got, want, err)
		}
	}
	count(`SELECT count(*) FROM t_auth_email_challenge`, 2)
	count(`SELECT count(*) FROM t_auth_email_outbox`, 2)
	count(`SELECT count(*) FROM t_auth_email_cooldown`, 2)
	count(`SELECT count(*) FROM t_sensitive_scan`, 2)
	count(`SELECT count(*) FROM t_sensitive_operation`, 2)
	count(`SELECT count(*) FROM t_auth_email_recovery`, 2)
	count(`SELECT count(*) FROM t_audit_event`, 1)
	var oldPartExists bool
	if err := store.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = current_schema() AND c.relname = $1)`, oldPartName).Scan(&oldPartExists); err != nil || oldPartExists {
		t.Fatalf("expired audit partition %s still exists: %v %v", oldPartName, oldPartExists, err)
	}
	for offset := 0; offset <= 2; offset++ {
		target := time.Date(nowUTC.Year(), nowUTC.Month()+time.Month(offset), 1, 0, 0, 0, 0, time.UTC)
		partName := fmt.Sprintf("t_audit_event_%04d%02d", target.Year(), int(target.Month()))
		var exists bool
		if err := store.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = current_schema() AND c.relname = $1)`, partName).Scan(&exists); err != nil || !exists {
			t.Fatalf("expected audit partition %s to be pre-created: %v %v", partName, exists, err)
		}
	}
	count(`SELECT count(*) FROM t_msg`, 4)
	count(`SELECT count(*) FROM t_msg WHERE id IN (9002,9003,9005,9006)`, 4)
	count(`SELECT count(*) FROM t_msg_recipient`, 1)
	count(`SELECT count(*) FROM river_job WHERE kind='auth_sensitive_activity_scan'`, 0)

	// Shorter configured policies trim recent tickets/recoveries while preserving active state and references.
	cfg := auth.EmailConfig{TicketRetentionDays: 3, RecoveryRetentionDays: 10, CodeTTL: time.Minute, ResendInterval: time.Minute, SendLimit: 3, MaxAttempts: 3}
	shorter, err := auth.NewEmailCodes(store, disabledHistorySender{}, cfg, strings.Repeat("k", 64))
	if err != nil {
		t.Fatal(err)
	}
	if err := shorter.CleanupHistory(ctx); err != nil {
		t.Fatal(err)
	}
	count(`SELECT count(*) FROM t_auth_email_challenge WHERE verification_id='active'`, 1)
	count(`SELECT count(*) FROM t_auth_email_challenge`, 1)
	count(`SELECT count(*) FROM t_auth_email_outbox WHERE ticket_id='active-outbox'`, 1)
	count(`SELECT count(*) FROM t_auth_email_outbox`, 1)
	count(`SELECT count(*) FROM t_auth_email_cooldown`, 2)
	count(`SELECT count(*) FROM t_sensitive_scan WHERE id=10003`, 1)
	count(`SELECT count(*) FROM t_sensitive_scan`, 1)
	count(`SELECT count(*) FROM t_auth_email_recovery WHERE old_email='active-rec@example.test'`, 1)
	count(`SELECT count(*) FROM t_auth_email_recovery`, 1)
	if err := shorter.CleanupHistory(ctx); err != nil {
		t.Fatal("repeat cleanup", err)
	}

	// Setting msg retention to 0 disables automatic deletion; setting shorter values prunes recent expired/withdrawn rows.
	msgModule.SetRetention(0, 0)
	if err := msgModule.CleanupHistory(ctx); err != nil {
		t.Fatal("disabled msg cleanup", err)
	}
	count(`SELECT count(*) FROM t_msg`, 4)
	msgModule.SetRetention(30, 3)
	if err := msgModule.CleanupHistory(ctx); err != nil {
		t.Fatal("shorter msg cleanup", err)
	}
	count(`SELECT count(*) FROM t_msg WHERE id=9003`, 1)
	count(`SELECT count(*) FROM t_msg`, 1)
	count(`SELECT count(*) FROM t_msg_recipient`, 0)
}

func TestAuditEnsurePartitionsRelocatesDefaultOverlapPostgres(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	ctx := t.Context()
	limits, _ := pagination.New(100, 100)
	auditSettings := config.DefaultAudit()
	auditSettings.RetentionDays = 30
	auditModule := audit.New(store, limits, auditSettings)

	var now int64
	if err := store.DB.QueryRow(ctx, `SELECT FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint`).Scan(&now); err != nil {
		t.Fatal(err)
	}
	nowUTC := time.UnixMilli(now).UTC()
	targetMonth := time.Date(nowUTC.Year(), nowUTC.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	targetPart := fmt.Sprintf("t_audit_event_%04d%02d", targetMonth.Year(), int(targetMonth.Month()))
	if _, err := store.DB.Exec(ctx, `DROP TABLE IF EXISTS `+targetPart); err != nil {
		t.Fatal(err)
	}

	// Insert one overlapping row for next month and one expired historical row
	// while targetPart does not exist, so both land in t_audit_event_default.
	overlapAt := targetMonth.Add(2 * time.Hour).UnixMilli()
	expiredDefaultAt := now - (45 * 24 * time.Hour).Milliseconds()
	if _, err := store.DB.Exec(ctx, `INSERT INTO t_audit_event(created_at,duration_ms,kind,status,module,path)
		VALUES ($1,1,1,200,'auth','/pub/login'),($2,1,1,200,'auth','/pub/login')`, overlapAt, expiredDefaultAt); err != nil {
		t.Fatal(err)
	}
	var defaultBefore int
	if err := store.DB.QueryRow(ctx, `SELECT count(*) FROM t_audit_event_default WHERE created_at IN ($1,$2)`, overlapAt, expiredDefaultAt).Scan(&defaultBefore); err != nil || defaultBefore != 2 {
		t.Fatalf("expected 2 rows in t_audit_event_default before EnsurePartitions, got %d err=%v", defaultBefore, err)
	}

	// EnsurePartitions must relocate the overlapping row instead of failing with SQLSTATE 23514.
	if err := auditModule.EnsurePartitions(ctx); err != nil {
		t.Fatalf("EnsurePartitions failed on default-partition overlap: %v", err)
	}
	var movedCount int
	if err := store.DB.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM %s WHERE created_at = $1`, targetPart), overlapAt).Scan(&movedCount); err != nil || movedCount != 1 {
		t.Fatalf("expected relocated row in %s, got %d err=%v", targetPart, movedCount, err)
	}
	var remainingOverlap int
	if err := store.DB.QueryRow(ctx, `SELECT count(*) FROM t_audit_event_default WHERE created_at = $1`, overlapAt).Scan(&remainingOverlap); err != nil || remainingOverlap != 0 {
		t.Fatalf("expected 0 overlapping rows left in t_audit_event_default, got %d err=%v", remainingOverlap, err)
	}

	// CleanupHistory must also prune expired rows in t_audit_event_default.
	if err := auditModule.CleanupHistory(ctx); err != nil {
		t.Fatalf("CleanupHistory failed: %v", err)
	}
	var expiredRemaining int
	if err := store.DB.QueryRow(ctx, `SELECT count(*) FROM t_audit_event_default WHERE created_at = $1`, expiredDefaultAt).Scan(&expiredRemaining); err != nil || expiredRemaining != 0 {
		t.Fatalf("expected expired row pruned from t_audit_event_default, got %d err=%v", expiredRemaining, err)
	}
}
