package tests

import (
	"bytes"
	"errors"
	"io/fs"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"{{ .Computed.module_name_final }}/internal/infra/db"
)

func TestTOTPBaselineSchemaConstraints(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	var companionPKs int
	if err := store.DB.QueryRow(t.Context(), `SELECT COUNT(*) FROM pg_constraint c JOIN pg_class r ON r.oid = c.conrelid JOIN pg_namespace n ON n.oid = r.relnamespace JOIN pg_attribute a ON a.attrelid = r.oid AND a.attnum = ANY(c.conkey) WHERE n.nspname = current_schema() AND c.contype = 'p' AND r.relname IN ('t_user_security', 't_user_totp', 't_user_msg_status') AND a.attname = 'user_id' AND array_length(c.conkey, 1) = 1`).Scan(&companionPKs); err != nil || companionPKs != 3 {
		t.Fatal("expected user_id primary key on all three 1:1 companion tables", companionPKs, err)
	}
	var compositePKs int
	if err := store.DB.QueryRow(t.Context(), `SELECT COUNT(*) FROM pg_constraint c JOIN pg_class r ON r.oid = c.conrelid JOIN pg_namespace n ON n.oid = r.relnamespace WHERE n.nspname = current_schema() AND c.contype = 'p' AND (
		(r.relname = 't_user_recovery_code' AND c.conname = 'pk_user_recovery_code' AND (SELECT array_agg(a.attname::text ORDER BY u.ord) FROM unnest(c.conkey) WITH ORDINALITY AS u(attnum, ord) JOIN pg_attribute a ON a.attrelid = r.oid AND a.attnum = u.attnum) = ARRAY['user_id', 'code_hash'])
		OR (r.relname = 't_user_user_group_relation' AND c.conname = 'pk_user_user_group_relation' AND (SELECT array_agg(a.attname::text ORDER BY u.ord) FROM unnest(c.conkey) WITH ORDINALITY AS u(attnum, ord) JOIN pg_attribute a ON a.attrelid = r.oid AND a.attnum = u.attnum) = ARRAY['user_id', 'user_group_id'])
		OR (r.relname = 't_role_action_relation' AND c.conname = 'pk_role_action_relation' AND (SELECT array_agg(a.attname::text ORDER BY u.ord) FROM unnest(c.conkey) WITH ORDINALITY AS u(attnum, ord) JOIN pg_attribute a ON a.attrelid = r.oid AND a.attnum = u.attnum) = ARRAY['role_id', 'action_id'])
		OR (r.relname = 't_user_group_action_relation' AND c.conname = 'pk_user_group_action_relation' AND (SELECT array_agg(a.attname::text ORDER BY u.ord) FROM unnest(c.conkey) WITH ORDINALITY AS u(attnum, ord) JOIN pg_attribute a ON a.attrelid = r.oid AND a.attnum = u.attnum) = ARRAY['user_group_id', 'action_id'])
		OR (r.relname = 't_user_action_relation' AND c.conname = 'pk_user_action_relation' AND (SELECT array_agg(a.attname::text ORDER BY u.ord) FROM unnest(c.conkey) WITH ORDINALITY AS u(attnum, ord) JOIN pg_attribute a ON a.attrelid = r.oid AND a.attnum = u.attnum) = ARRAY['user_id', 'action_id'])
		OR (r.relname = 't_msg_recipient' AND c.conname = 'pk_msg_recipient' AND (SELECT array_agg(a.attname::text ORDER BY u.ord) FROM unnest(c.conkey) WITH ORDINALITY AS u(attnum, ord) JOIN pg_attribute a ON a.attrelid = r.oid AND a.attnum = u.attnum) = ARRAY['msg_id', 'user_id'])
	)`).Scan(&compositePKs); err != nil || compositePKs != 6 {
		t.Fatal("expected composite natural primary keys on all six composite-key tables", compositePKs, err)
	}
	assertRejected := func(code, query string, args ...any) {
		t.Helper()
		_, err := store.DB.Exec(t.Context(), query, args...)
		var databaseError *pgconn.PgError
		if !errors.As(err, &databaseError) || string(databaseError.Code) != code {
			t.Fatalf("expected SQLSTATE %s, got %v", code, err)
		}
	}
	// A persisted factor has already consumed its enrollment code. There is no
	// unverified/default counter state in PostgreSQL.
	assertRejected("23502", `INSERT INTO t_user_totp (user_id, secret_ciphertext, period_seconds) VALUES (2, 'fixture', 30)`)
	assertRejected("23502", `INSERT INTO t_user_totp (user_id, secret_ciphertext, last_used_step) VALUES (2, 'fixture', 0)`)
	for _, period := range []int64{0, -1} {
		assertRejected("23514", `INSERT INTO t_user_totp (user_id, secret_ciphertext, last_used_step, period_seconds) VALUES (2, 'fixture', 0, $1)`, period)
	}
	assertRejected("22003", `INSERT INTO t_user_totp (user_id, secret_ciphertext, last_used_step, period_seconds) VALUES (2, 'fixture', 0, 32768)`)
	assertRejected("23514", `INSERT INTO t_user_totp (user_id, secret_ciphertext, last_used_step, period_seconds) VALUES (2, 'fixture', -1, 30)`)
	assertRejected("23514", `INSERT INTO t_user_totp (user_id, secret_ciphertext, last_used_step, period_seconds) VALUES (2, '', 0, 30)`)
	assertRejected("23503", `INSERT INTO t_user_totp (user_id, secret_ciphertext, last_used_step, period_seconds) VALUES (999999, 'fixture', 0, 30)`)
	if _, err := store.DB.Exec(t.Context(), `INSERT INTO t_user_totp (user_id, secret_ciphertext, last_used_step, period_seconds) VALUES (2, 'fixture', 0, 30)`); err != nil {
		t.Fatal(err)
	}
	assertRejected("23505", `INSERT INTO t_user_totp (user_id, secret_ciphertext, last_used_step, period_seconds) VALUES (2, 'another-fixture', 1, 30)`)
	assertRejected("23514", `INSERT INTO t_user_recovery_code (user_id, code_hash) VALUES (2, $1)`, []byte("plaintext-recovery-code"))
	hash := bytes.Repeat([]byte{0xaa}, 32)
	if _, err := store.DB.Exec(t.Context(), `INSERT INTO t_user_recovery_code (user_id, code_hash) VALUES (2, $1)`, hash); err != nil {
		t.Fatal(err)
	}
	assertRejected("23505", `INSERT INTO t_user_recovery_code (user_id, code_hash) VALUES (2, $1)`, hash)
	assertRejected("23503", `INSERT INTO t_user_recovery_code (user_id, code_hash) VALUES (999999, $1)`, hash)
	// Native lock_expired_at constraint on t_user and 1:1 security constraints on t_user_security.
	assertRejected("23514", `UPDATE t_user SET status = 2, lock_expired_at = NULL WHERE id = 2`)
	assertRejected("23514", `UPDATE t_user SET status = 2, lock_expired_at = -1 WHERE id = 2`)
	assertRejected("23514", `UPDATE t_user SET status = 1, lock_expired_at = 0 WHERE id = 2`)
	assertRejected("23505", `INSERT INTO t_user_security (user_id, password_hash) VALUES (2, 'dup')`)
	assertRejected("23503", `INSERT INTO t_user_security (user_id, password_hash) VALUES (999999, 'missing')`)
	assertRejected("23514", `UPDATE t_user_security SET credential_version = 0 WHERE user_id = 2`)
	assertRejected("23514", `UPDATE t_user_security SET password_change_fail_count = -1 WHERE user_id = 2`)
	assertRejected("23514", `UPDATE t_user_security SET metadata = '[]'::jsonb WHERE user_id = 2`)
	assertRejected("23514", `UPDATE t_user_security SET metadata = '{}'::jsonb WHERE user_id = 2`)
	assertRejected("23514", `UPDATE t_user_security SET metadata = '{"badKey":true}'::jsonb WHERE user_id = 2`)
	assertRejected("23514", `UPDATE t_user_security SET metadata = '{"nested":{"badKey":true}}'::jsonb WHERE user_id = 2`)
	assertRejected("23514", `UPDATE t_user SET metadata = '{"loginPolicy":true}'::jsonb WHERE id = 2`)
	assertRejected("23514", `UPDATE t_user SET metadata = '{"nested":{"badKey":1}}'::jsonb WHERE id = 2`)
	assertRejected("23514", `UPDATE t_user SET metadata = '{"items":[{"badKey":1}]}'::jsonb WHERE id = 2`)
	assertRejected("23514", `UPDATE t_user SET metadata = '{"lock_expired_at":0}'::jsonb WHERE id = 2`)
	assertRejected("23514", `UPDATE t_user SET metadata = '{"reject_register_reason":"no"}'::jsonb WHERE id = 2`)
	assertRejected("23514", `UPDATE t_user SET metadata = '{"password_change_failures":1}'::jsonb WHERE id = 2`)
	assertRejected("23514", `UPDATE t_user SET metadata = '{"security_frozen_until":1}'::jsonb WHERE id = 2`)
	assertRejected("23514", `UPDATE t_user SET metadata = '{"password_reset_skipped":true}'::jsonb WHERE id = 2`)
	assertRejected("23514", `UPDATE t_user SET metadata = '{"totp_enrollment_skipped":true}'::jsonb WHERE id = 2`)
	assertRejected("23514", `UPDATE t_user SET metadata = '{"email_binding_skipped":true}'::jsonb WHERE id = 2`)
	if _, err := store.DB.Exec(t.Context(), `UPDATE t_user SET metadata = '{"language":"en-US","ui_preferences":{"vben_pc":{"theme":{"mode":"dark"}}},"items":[{"ok_key":1}]}'::jsonb WHERE id = 2`); err != nil {
		t.Fatalf("expected valid nested snake_case metadata on t_user: %v", err)
	}
	if _, err := store.DB.Exec(t.Context(), `UPDATE t_user_security SET metadata = '{"reject_register_reason":"ok"}'::jsonb WHERE user_id = 2`); err != nil {
		t.Fatalf("expected valid snake_case metadata on t_user_security: %v", err)
	}
	if _, err := store.DB.Exec(t.Context(), `UPDATE t_user_security SET metadata = NULL WHERE user_id = 2`); err != nil {
		t.Fatalf("expected NULL metadata on t_user_security: %v", err)
	}
	assertRejected("23514", `UPDATE t_user SET username = $1 WHERE id = 2`, strings.Repeat("a", 257))
	assertRejected("23514", `UPDATE t_user SET email = $1, email_verified_at = 1 WHERE id = 2`, strings.Repeat("a", 245)+"@example.com")
	assertRejected("23514", `UPDATE t_user SET email = 'zero-ver@example.test', email_verified_at = 0 WHERE id = 2`)
	assertRejected("23514", `UPDATE t_user SET last_logged_in_at = 0 WHERE id = 2`)
	assertRejected("23514", `INSERT INTO t_dictionary (dictionary_key, name, value, description) VALUES ('TOO_LONG_DESC', 'Too Long', '{}'::jsonb, $1)`, strings.Repeat("d", 2001))
	// t_sensitive_operation is decoupled from t_user cascade deletion to avoid deadlocks with background scans.
	assertRejected("23514", `INSERT INTO t_sensitive_operation (user_id, operation_kind) VALUES (0, 2)`)
	if _, err := store.DB.Exec(t.Context(), `INSERT INTO t_sensitive_operation (user_id, operation_kind) VALUES (2, 2)`); err != nil {
		t.Fatal(err)
	}
	// t_msg content raw length, broadcast expiry requirement, withdrawn_at, idempotency pairing, and broadcast version anchor checks.
	assertRejected("23514", `INSERT INTO t_msg (type, scope, title, content) VALUES (1, 1, 'title', 'body')`)
	assertRejected("23514", `INSERT INTO t_msg (type, scope, title, content) VALUES (1, 2, 'title', $1)`, "a"+strings.Repeat(" ", 20000))
	assertRejected("23514", `INSERT INTO t_msg (type, scope, title, content, withdrawn_at) VALUES (1, 2, 'title', 'body', 0)`)
	assertRejected("23514", `INSERT INTO t_msg (type, scope, title, content, request_key) VALUES (1, 2, 'title', 'body', 'only-key')`)
	assertRejected("23514", `INSERT INTO t_msg (type, scope, title, content, request_key, payload_hash) VALUES (1, 2, 'title', 'body', 'bad key!', $1)`, hash)
	assertRejected("23514", `INSERT INTO t_msg (type, scope, title, content, request_key, payload_hash) VALUES (1, 2, 'title', 'body', 'short-hash', $1)`, []byte("short"))
	assertRejected("23514", `INSERT INTO t_msg_broadcast_state (id, version) VALUES (2, 0)`)
	assertRejected("23514", `UPDATE t_msg_broadcast_state SET version = -1 WHERE id = 1`)
	assertRejected("23514", `UPDATE t_msg_broadcast_state SET withdraw_version = -1 WHERE id = 1`)
	assertRejected("23514", `UPDATE t_user_msg_status SET broadcast_version = -1 WHERE user_id = 2`)
	assertRejected("23514", `UPDATE t_user_msg_status SET withdraw_version = -1 WHERE user_id = 2`)
	assertRejected("23514", `UPDATE t_user_msg_status SET last_broadcast_id = -1 WHERE user_id = 2`)
	// t_audit_event step-up pairing and non-empty module/path checks.
	assertRejected("23514", `INSERT INTO t_audit_event (duration_ms, kind, status, module, path, step_up_verified_at) VALUES (1, 2, 200, 'user', '/user/1', 1000)`)
	assertRejected("23514", `INSERT INTO t_audit_event (duration_ms, kind, status, module, path, step_up_fingerprint) VALUES (1, 2, 200, 'user', '/user/1', 'fp')`)
	assertRejected("23514", `INSERT INTO t_audit_event (duration_ms, kind, status, module, path, step_up_verified_at, step_up_fingerprint) VALUES (1, 2, 200, 'user', '/user/1', 0, 'fp')`)
	assertRejected("23514", `INSERT INTO t_audit_event (duration_ms, kind, status, module, path, step_up_verified_at, step_up_fingerprint) VALUES (1, 2, 200, 'user', '/user/1', 1000, '   ')`)
	assertRejected("23514", `INSERT INTO t_audit_event (duration_ms, kind, status, module, path) VALUES (1, 2, 200, '   ', '/user/1')`)
	assertRejected("23514", `INSERT INTO t_audit_event (duration_ms, kind, status, module, path) VALUES (1, 2, 200, 'user', '   ')`)
	// t_action strict binding/default/permission_scope validation.
	assertRejected("23514", `INSERT INTO t_action (action_group, code, word, config) VALUES ('admin:system:user', 'ACTBAD01', 'admin:read:system:user-bad1', '{"bindings":[{"resource_key":"admin:system:user","operation":"read","feature_keys":[123]}]}'::jsonb)`)
	assertRejected("23514", `INSERT INTO t_action (action_group, code, word, config) VALUES ('admin:system:user', 'ACTBAD02', 'admin:read:system:user-bad2', '{"bindings":[{"resource_key":"admin:system:user","operation":"read","feature_keys":["h5:system:user:query"]}]}'::jsonb)`)
	assertRejected("23514", `INSERT INTO t_action (action_group, code, word, config) VALUES ('admin:system:user', 'ACTBAD03', 'admin:read:system:user-bad3', '{"bindings":[{"resource_key":"admin:system:user","operation":"read","feature_keys":["admin:system:user:query","admin:system:user:query"]}]}'::jsonb)`)
	assertRejected("23514", `INSERT INTO t_action (action_group, code, word, config) VALUES ('admin:system:user', 'ACTBAD04', 'admin:read:system:user-bad4', '{"bindings":[],"permission_scope":"admin"}'::jsonb)`)
	assertRejected("23514", `INSERT INTO t_action (action_group, code, word, config) VALUES ('mini:system:default', 'ACTBAD05', 'mini:default:system:default', '{"builtin":"default","resource_keys":["admin:account:profile"]}'::jsonb)`)
	assertRejected("23514", `INSERT INTO t_action (action_group, code, word, config) VALUES ('mini:system:default', 'ACTBAD07', 'mini:default:system:default-no-rk', '{"builtin":"default"}'::jsonb)`)
	assertRejected("23514", `INSERT INTO t_action (action_group, code, word, config) VALUES ('admin:system:user', 'ACTBAD08', 'admin:all:system:user-bad-star', '{"bindings":[{"resource_key":"admin:system:user","operation":"*","feature_keys":["admin:system:user:query"]}]}'::jsonb)`)
	assertRejected("23514", `INSERT INTO t_action (action_group, code, word, config) VALUES ('admin:system:user', 'ACTBAD09', 'admin:read:system:user-bad-rk', '{"bindings":[],"resource_keys":["admin:system:user"]}'::jsonb)`)
	assertRejected("23514", `INSERT INTO t_action (action_group, code, word, config) VALUES ('admin:system:user', 'ACTBAD10', 'admin:read:system:user-bad-fk', '{"bindings":[],"feature_keys":["admin:system:user:query"]}'::jsonb)`)
	assertRejected("23503", `INSERT INTO t_action (action_group, code, word, config) VALUES ('unknown:system:user', 'ACTBAD06', 'unknown:read:system:user', '{"bindings":[]}'::jsonb)`)
	assertRejected("23503", `DELETE FROM t_system_scope WHERE scope_key = 'admin'`)
	// Action assignment relation tables enforce FK integrity, uniqueness and cascade deletion.
	assertRejected("23503", `INSERT INTO t_role_action_relation (role_id, action_id) VALUES (1, 999999)`)
	assertRejected("23503", `INSERT INTO t_user_group_action_relation (user_group_id, action_id) VALUES (1, 999999)`)
	assertRejected("23503", `INSERT INTO t_user_action_relation (user_id, action_id) VALUES (2, 999999)`)
	var tempActionID int64
	if err := store.DB.QueryRow(t.Context(), `INSERT INTO t_action (action_group, code, word, config) VALUES ('admin:system:user', 'RELTEST1', 'admin:read:system:rel-test', '{"bindings":[]}'::jsonb) RETURNING id`).Scan(&tempActionID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(t.Context(), `INSERT INTO t_role_action_relation (role_id, action_id) VALUES (1, $1)`, tempActionID); err != nil {
		t.Fatal(err)
	}
	assertRejected("23505", `INSERT INTO t_role_action_relation (role_id, action_id) VALUES (1, $1)`, tempActionID)
	if _, err := store.DB.Exec(t.Context(), `INSERT INTO t_user_group_action_relation (user_group_id, action_id) VALUES (1, $1)`, tempActionID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(t.Context(), `INSERT INTO t_user_action_relation (user_id, action_id) VALUES (2, $1)`, tempActionID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(t.Context(), `DELETE FROM t_action WHERE id = $1`, tempActionID); err != nil {
		t.Fatal(err)
	}
	var actionRelRemaining int
	if err := store.DB.QueryRow(t.Context(), `SELECT (SELECT COUNT(*) FROM t_role_action_relation WHERE action_id = $1) + (SELECT COUNT(*) FROM t_user_group_action_relation WHERE action_id = $1) + (SELECT COUNT(*) FROM t_user_action_relation WHERE action_id = $1)`, tempActionID).Scan(&actionRelRemaining); err != nil || actionRelRemaining != 0 {
		t.Fatal("deleting an action left orphaned relation rows", actionRelRemaining, err)
	}
	if _, err := store.DB.Exec(t.Context(), `DELETE FROM t_user WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	var remaining int
	if err := store.DB.QueryRow(t.Context(), `SELECT (SELECT COUNT(*) FROM t_user_security WHERE user_id = 2) + (SELECT COUNT(*) FROM t_user_totp WHERE user_id = 2) + (SELECT COUNT(*) FROM t_user_recovery_code WHERE user_id = 2) + (SELECT COUNT(*) FROM t_user_action_relation WHERE user_id = 2)`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatal("deleting a user left security, action relation or Verification credentials", remaining, err)
	}
	// Singleton t_system_metadata uses DEFAULT 1 without allocating a serial sequence.
	var metaSeq *string
	if err := store.DB.QueryRow(t.Context(), `SELECT pg_get_serial_sequence('t_system_metadata', 'id')`).Scan(&metaSeq); err != nil || metaSeq != nil {
		t.Fatalf("expected t_system_metadata to have no serial sequence, got %v (err=%v)", metaSeq, err)
	}
	// auth_email_alias_check runs AFTER row lock acquisition (tgtype bit 1 = BEFORE is 0)
	// and still rejects cross-account username/email collisions with uk_user_login_alias.
	var aliasTriggerType int16
	if err := store.DB.QueryRow(t.Context(), `SELECT t.tgtype FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = current_schema() AND c.relname = 't_user' AND t.tgname = 'auth_email_alias_check'`).Scan(&aliasTriggerType); err != nil {
		t.Fatal(err)
	}
	if aliasTriggerType&2 != 0 {
		t.Fatalf("expected auth_email_alias_check to be AFTER trigger, got tgtype=%d", aliasTriggerType)
	}
	if _, err := store.DB.Exec(t.Context(), `UPDATE t_user SET username = username WHERE id = 1`); err != nil {
		t.Fatalf("unchanged username update failed: %v", err)
	}
	if _, err := store.DB.Exec(t.Context(), `UPDATE t_user SET email = 'alias-check@example.test', email_verified_at = 1 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	assertRejected("23505", `INSERT INTO t_user (username, code, status) VALUES ('alias-check@example.test', 'ALIAS001', 1)`)
}

func TestTOTPBaselineMigrationRoundTrip(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	files, err := fs.Glob(db.SQLFiles, db.SQLRoot+"/*.sql")
	if err != nil || len(files) != 6 {
		t.Fatal("expected the auth baseline migrations", files, err)
	}
	for i := len(files) - 1; i >= 0; i-- {
		content, err := db.SQLFiles.ReadFile(files[i])
		if err != nil {
			t.Fatal(err)
		}
		_, down, found := strings.Cut(string(content), "-- +migrate Down")
		if !found {
			t.Fatal("migration missing Down", files[i])
		}
		if _, err := store.DB.Exec(t.Context(), down); err != nil {
			t.Fatalf("roll back %s: %v", files[i], err)
		}
	}
	var remaining int
	if err := store.DB.QueryRow(t.Context(), `SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name LIKE 't_%'`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatal("baseline rollback left business tables", remaining, err)
	}
	if _, err := store.DB.Exec(t.Context(), `DROP TABLE schema_migrations`); err != nil {
		t.Fatal(err)
	}
	const replicas = 4
	start := make(chan struct{})
	errs := make(chan error, replicas)
	var wg sync.WaitGroup
	for range replicas {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- db.MigrateUp(t.Context(), store.DB)
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent MigrateUp failed: %v", err)
		}
	}
	if err := db.MigrateUp(t.Context(), store.DB); err != nil {
		t.Fatal(err)
	}
	var heldLocks int
	if err := store.DB.QueryRow(t.Context(), `SELECT COUNT(*) FROM pg_locks WHERE locktype = 'advisory' AND objsubid = 1 AND ((classid::bigint << 32) | objid::bigint) = `+db.SQLMigrationLockKeyExpr).Scan(&heldLocks); err != nil || heldLocks != 0 {
		t.Fatalf("migration advisory lock still held: %d, %v", heldLocks, err)
	}
	if err := store.DB.QueryRow(t.Context(), `SELECT COUNT(*) FROM schema_migrations`).Scan(&remaining); err != nil || remaining != len(files) {
		t.Fatal("baseline migration history is not stable", remaining, err)
	}
}
