package tests

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/config"
	"{{ .Computed.module_name_final }}/internal/common/server"
	"{{ .Computed.module_name_final }}/internal/modules/auth"
	"{{ .Computed.module_name_final }}/internal/modules/email"
)

func TestRiverEmailAdmissionAndDelivery(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	ctx := t.Context()
	exec := func(query string) {
		t.Helper()
		if _, err := store.DB.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}

	exec(`INSERT INTO t_auth_email_outbox
        (ticket_id, purpose, user_id, recipient, credential_version, expired_at, delivery_mac)
        VALUES ('pending-notice',8,1,'test@example.test',1,9999999999999,decode(repeat('00',32),'hex'))`)
	exec(`INSERT INTO river_job (kind, queue, args, max_attempts)
        VALUES ('auth_email_deliver', 'auth_email_notice', jsonb_build_object('ticket_id', 'pending-notice'::text), 25)`)
	sink := &emailSink{}
	codes, err := newTemplateEmailCodes(store, sink, auth.EmailConfig{
		CodeTTL: time.Minute, ResendInterval: time.Minute, SendLimit: 3, MaxAttempts: 3,
	}, strings.Repeat("k", 64))
	if err != nil {
		t.Fatal(err)
	}
	send := func() (*auth.EmailCodeStatus, error) {
		return codes.Send(ctx, "836be6df-8db4-4890-a888-a6c02b371b2c", "127.0.0.1", "bind",
			"test@example.test", "test@example.test", 1, 1)
	}
	// A rejected River insert must also roll back the challenge, outbox and cooldown.
	exec(`ALTER TABLE river_job ADD CONSTRAINT reject_test_job CHECK (queue <> 'auth_email_interactive')`)
	if _, err := send(); !errors.Is(err, auth.ErrEmailUnavailable) {
		t.Fatalf("failed enqueue: %v", err)
	}
	var rolledBack int
	if err := store.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM t_auth_email_challenge) + (SELECT count(*) FROM t_auth_email_outbox WHERE ticket_id <> 'pending-notice') + (SELECT count(*) FROM t_auth_email_cooldown)`).Scan(&rolledBack); err != nil || rolledBack != 0 {
		t.Fatalf("failed River InsertTx left partial rows: count=%d err=%v", rolledBack, err)
	}
	exec(`ALTER TABLE river_job DROP CONSTRAINT reject_test_job`)
	otp, err := send()
	if err != nil {
		t.Fatal(err)
	}
	var notices, interactive, total int
	if err := store.DB.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE queue='auth_email_notice' AND args=jsonb_build_object('ticket_id','pending-notice'::text)),
		count(*) FILTER (WHERE queue='auth_email_interactive' AND args=jsonb_build_object('ticket_id',$1::text)),
		count(*) FROM river_job WHERE kind='auth_email_deliver'`, otp.VerificationID).Scan(&notices, &interactive, &total); err != nil ||
		notices != 1 || interactive != 1 || total != 2 {
		t.Fatalf("notice=%d interactive=%d total=%d: %v", notices, interactive, total, err)
	}

	stop, err := codes.StartWorkers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); {
		var sent, scans int
		if err := store.DB.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM t_auth_email_outbox WHERE status = 2),
			(SELECT count(*) FROM river_job WHERE kind='auth_sensitive_activity_scan' AND queue='email_sensitive_activity_notification' AND state='completed')`).Scan(&sent, &scans); err != nil {
			t.Fatal(err)
		}
		if sent == 1 && scans >= 1 {
			var skipped bool
			if err := store.DB.QueryRow(ctx, `SELECT status = 3 FROM t_auth_email_outbox WHERE ticket_id='pending-notice'`).Scan(&skipped); err != nil || !skipped {
				t.Fatal("unsigned legacy notice not rejected", err)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("mail delivery or startup scan did not complete")
}

func TestRiverEmailDebugAdmissionDeliveryAndConsumption(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	ctx := t.Context()
	sender, err := email.New(email.SMTPConfig{Enabled: true, Debug: true})
	if err != nil {
		t.Fatal(err)
	}
	codes, err := newTemplateEmailCodes(store, sender, auth.EmailConfig{
		Debug: true, CodeTTL: time.Minute, ResendInterval: time.Minute, SendLimit: 3, MaxAttempts: 3,
		TestingQueueEndpoint: true,
	}, strings.Repeat("k", 64))
	if err != nil {
		t.Fatal(err)
	}
	const uuid = "836be6df-8db4-4890-a888-a6c02b371b2c"
	const address = "debug@example.test"
	send := func() (*auth.EmailCodeStatus, error) {
		return codes.Send(ctx, uuid, "127.0.0.1", "bind", address, address, 1, 1)
	}
	// Queue admission is still mandatory and a rejected insert rolls back cooldowns.
	if _, err := store.DB.Exec(ctx, `ALTER TABLE river_job ADD CONSTRAINT reject_debug_job CHECK (queue <> 'auth_email_interactive')`); err != nil {
		t.Fatal(err)
	}
	if _, err := send(); !errors.Is(err, auth.ErrEmailUnavailable) {
		t.Fatal("debug skipped queue admission", err)
	}
	if _, err := store.DB.Exec(ctx, `ALTER TABLE river_job DROP CONSTRAINT reject_debug_job`); err != nil {
		t.Fatal(err)
	}
	ticket, err := send()
	if err != nil {
		t.Fatal(err)
	}
	manager, err := authn.New("test", strings.Repeat("k", 64), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	module := auth.New(store, manager, nil, nil, nil, nil, nil, nil, nil, &auth.Verification{})
	module.SetEmailCodes(codes)
	router, err := server.NewRouter(&config.Config{}, manager, nil, module)
	if err != nil {
		t.Fatal(err)
	}
	type delivery struct {
		VerificationID string `json:"verification_id"`
		Queue          string `json:"queue"`
		Code           string `json:"code"`
	}
	poll := func() []delivery {
		t.Helper()
		path := "/pub/testing/email-queue?verification_id=" + url.QueryEscape(ticket.VerificationID)
		request := httptest.NewRequest(http.MethodGet, path, nil)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		var result struct {
			Items []delivery `json:"items"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != http.StatusOK {
			t.Fatalf("sent queue status=%d, decode=%v, body=%s", response.Code, err, response.Body)
		}
		return result.Items
	}
	if len(poll()) != 0 {
		t.Fatal("undelivered ticket appeared in the sent queue")
	}
	if _, err := send(); !errors.Is(err, auth.ErrEmailCooldown) {
		t.Fatal("debug skipped send cooldown", err)
	}
	consume := func(id, code string) bool {
		t.Helper()
		var valid bool
		err := store.Tx(ctx, func(txCtx context.Context) error {
			var err error
			valid, err = codes.Consume(txCtx, id, uuid, "bind", address, address, code, 1, 1)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return valid
	}
	if consume(ticket.VerificationID, "000000") {
		t.Fatal("debug code accepted before queue delivery")
	}
	var queued int
	if err := store.DB.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE queue='auth_email_interactive' AND args=jsonb_build_object('ticket_id',$1::text)`, ticket.VerificationID).Scan(&queued); err != nil || queued != 1 {
		t.Fatal("missing queued delivery", queued, err)
	}
	stop, err := codes.StartWorkers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	completed := false
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); {
		var delivered bool
		var attempts int
		if err := store.DB.QueryRow(ctx, `SELECT status = 2, attempts FROM t_auth_email_outbox WHERE ticket_id=$1`, ticket.VerificationID).Scan(&delivered, &attempts); err != nil {
			t.Fatal(err)
		}
		if delivered && len(poll()) > 0 {
			if attempts != 1 {
				t.Fatal("debug delivery retried", attempts)
			}
			completed = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !completed {
		t.Fatal("debug worker did not finalize delivery")
	}
	items := poll()
	if len(items) != 1 || items[0].VerificationID != ticket.VerificationID || items[0].Queue != "auth_email_interactive" || items[0].Code != "000000" {
		t.Fatal("sent queue did not return the delivered verification code")
	}
	if consume("missing-ticket", "000000") {
		t.Fatal("debug bypassed ticket lookup")
	}
	if consume(ticket.VerificationID, "999999") {
		t.Fatal("Verification code accepted as email code")
	}
	if !consume(ticket.VerificationID, items[0].Code) {
		t.Fatal("fixed email code rejected after delivery")
	}
	if consume(ticket.VerificationID, "000000") {
		t.Fatal("fixed email code replay accepted")
	}
}

// Exercise the real constraints and worker together: SQL mocks cannot detect a
// schema limit that rejects the fifth delivery attempt.
type retryEmailSink struct{ attempts atomic.Int32 }

func (*retryEmailSink) Ready() bool { return true }

func (s *retryEmailSink) SendHTML(context.Context, string, string, string, string) error {
	if s.attempts.Add(1) < 5 {
		return errors.New("temporary delivery failure")
	}
	return nil
}

func TestRiverEmailFifthAttemptAndIndependentKeys(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	ctx := t.Context()
	sink := &retryEmailSink{}
	codes, err := newTemplateEmailCodes(store, sink, auth.EmailConfig{
		CodeTTL: time.Minute, ResendInterval: time.Second, SendLimit: 5, MaxAttempts: 3,
	}, strings.Repeat("k", 64))
	if err != nil {
		t.Fatal(err)
	}
	ticket, err := codes.Send(ctx, "836be6df-8db4-4890-a888-a6c02b371b2c", "127.0.0.1", "bind", "retry@example.test", "retry@example.test", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	var rowID int64
	if err = store.DB.QueryRow(ctx, `SELECT id FROM t_auth_email_challenge WHERE verification_id=$1`, ticket.VerificationID).Scan(&rowID); err != nil || rowID <= 0 {
		t.Fatal("challenge must have an independent numeric primary key", rowID, err)
	}
	var outboxID int64
	if err = store.DB.QueryRow(ctx, `SELECT id FROM t_auth_email_outbox WHERE ticket_id=$1`, ticket.VerificationID).Scan(&outboxID); err != nil || outboxID <= 0 {
		t.Fatal("outbox must have an independent numeric primary key", outboxID, err)
	}
	var cooldownID int64
	if err = store.DB.QueryRow(ctx, `SELECT id FROM t_auth_email_cooldown WHERE cooldown_key=$1`, "ip:127.0.0.1").Scan(&cooldownID); err != nil || cooldownID <= 0 {
		t.Fatal("cooldown must have an independent numeric primary key", cooldownID, err)
	}
	for _, check := range []struct{ query, code, constraint string }{
		{`UPDATE t_auth_email_outbox SET attempts=-1 WHERE ticket_id=$1`, "23514", "ck_auth_email_outbox_attempts"},
		{`UPDATE t_auth_email_outbox SET delivery_after=0 WHERE ticket_id=$1`, "23514", "ck_auth_email_outbox_delivery_after"},
		{`UPDATE t_auth_email_outbox SET delivery_after=-1 WHERE ticket_id=$1`, "23514", "ck_auth_email_outbox_delivery_after"},
		{`UPDATE t_auth_email_outbox SET credential_version=0 WHERE ticket_id=$1`, "23514", "ck_auth_email_outbox_credential_version"},
		{`UPDATE t_auth_email_outbox SET status=4 WHERE ticket_id=$1`, "23514", "ck_auth_email_outbox_status"},
		{`UPDATE t_auth_email_outbox SET delivery_mac=decode('abcd','hex') WHERE ticket_id=$1`, "23514", "ck_auth_email_outbox_delivery_mac"},
		{`UPDATE t_auth_email_outbox SET delivery_mac=NULL WHERE ticket_id=$1`, "23502", ""},
		{`UPDATE t_auth_email_outbox SET recipient='` + strings.Repeat("a", 245) + `@example.com' WHERE ticket_id=$1`, "23514", "ck_auth_email_outbox_recipient"},
		{`UPDATE t_auth_email_challenge SET credential_version=-1 WHERE verification_id=$1`, "23514", "ck_auth_email_challenge_credential_version"},
		{`UPDATE t_auth_email_challenge SET unlink_confirmed=TRUE WHERE verification_id=$1`, "23514", "ck_auth_email_challenge_unlink_confirmed"},
		{`INSERT INTO t_auth_email_challenge(verification_id,browser_uuid,purpose,identifier,user_id,recipient,credential_version,code_hash,expired_at)
            VALUES ($1||'-bad-purpose','836be6df-8db4-4890-a888-a6c02b371b2c',7,'retry@example.test',1,'retry@example.test',1,decode(repeat('ab',32),'hex'),9999999999999)`, "23514", "ck_auth_email_challenge_purpose"},
		{`INSERT INTO t_auth_email_challenge(verification_id,browser_uuid,purpose,identifier,user_id,recipient,credential_version,code_hash,expired_at)
            VALUES ($1||'-short-hash','836be6df-8db4-4890-a888-a6c02b371b2c',1,'retry@example.test',1,'retry@example.test',1,decode('abcd','hex'),9999999999999)`, "23514", "ck_auth_email_challenge_hash"},
		{`INSERT INTO t_auth_email_challenge(verification_id,browser_uuid,purpose,identifier,user_id,recipient,credential_version,code_hash,expired_at)
            VALUES ($1||'-bad-recipient','836be6df-8db4-4890-a888-a6c02b371b2c',2,'retry@example.test',1,'UPPER@example.test',1,decode(repeat('ab',32),'hex'),9999999999999)`, "23514", "ck_auth_email_challenge_target"},
		{`INSERT INTO t_auth_email_challenge(verification_id,browser_uuid,purpose,identifier,user_id,recipient,credential_version,code_hash,expired_at)
            VALUES ($1||'-long-recipient','836be6df-8db4-4890-a888-a6c02b371b2c',2,'retry@example.test',1,'` + strings.Repeat("a", 245) + `@example.com',1,decode(repeat('ab',32),'hex'),9999999999999)`, "23514", "ck_auth_email_challenge_target"},
		{`INSERT INTO t_auth_email_outbox(ticket_id,purpose,user_id,challenge_id,recipient,credential_version,expired_at,delivery_mac)
            VALUES ($1||'-missing-challenge',1,1,NULL,'retry@example.test',1,9999999999999,decode(repeat('ab',32),'hex'))`, "23514", "ck_auth_email_outbox_challenge"},
		{`INSERT INTO t_auth_email_outbox(ticket_id,purpose,user_id,challenge_id,recipient,credential_version,expired_at,delivery_mac)
            SELECT $1||'-notice-challenge',8,1,id,'retry@example.test',1,9999999999999,decode(repeat('ab',32),'hex') FROM t_auth_email_challenge WHERE verification_id=$1`, "23514", "ck_auth_email_outbox_challenge"},
		{`INSERT INTO t_auth_email_challenge(verification_id,browser_uuid,purpose,identifier,user_id,recipient,credential_version,code_hash,expired_at)
            SELECT verification_id,browser_uuid,purpose,identifier,user_id,recipient,credential_version,code_hash,expired_at FROM t_auth_email_challenge WHERE verification_id=$1`, "23505", "uk_auth_email_challenge_verification_id"},
		{`INSERT INTO t_auth_email_outbox(ticket_id,purpose,user_id,challenge_id,recipient,credential_version,expired_at,delivery_mac)
            SELECT ticket_id,purpose,user_id,challenge_id,recipient,credential_version,expired_at,delivery_mac FROM t_auth_email_outbox WHERE ticket_id=$1`, "23505", "uk_auth_email_outbox_ticket_id"},
		{`INSERT INTO t_auth_email_cooldown(cooldown_key,retry_at) SELECT cooldown_key,retry_at FROM t_auth_email_cooldown WHERE $1 <> '' LIMIT 1`, "23505", "uk_auth_email_cooldown_key"},
		{`INSERT INTO t_auth_email_cooldown(cooldown_key,retry_at) SELECT '   ', 1000 WHERE $1 <> ''`, "23514", "ck_auth_email_cooldown_key"},
		{`INSERT INTO t_auth_email_cooldown(cooldown_key,retry_at) SELECT 'zero-retry', 0 WHERE $1 <> ''`, "23514", "ck_auth_email_cooldown_retry_at"},
	} {
		_, err = store.DB.Exec(ctx, check.query, ticket.VerificationID)
		var constraint *pgconn.PgError
		if !errors.As(err, &constraint) || string(constraint.Code) != check.code || constraint.ConstraintName != check.constraint {
			t.Fatalf("expected %s, got %v", check.constraint, err)
		}
	}
	stop, err := codes.StartWorkers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	for deadline := time.Now().Add(45 * time.Second); time.Now().Before(deadline); {
		var status int16
		var attempts int
		if err = store.DB.QueryRow(ctx, `SELECT status, attempts FROM t_auth_email_outbox WHERE ticket_id=$1`, ticket.VerificationID).Scan(&status, &attempts); err != nil {
			t.Fatal(err)
		}
		if status == 2 {
			if attempts != 5 || sink.attempts.Load() != 5 {
				t.Fatal("wrong retry outcome", status, attempts)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("fifth SMTP attempt did not complete")
}
