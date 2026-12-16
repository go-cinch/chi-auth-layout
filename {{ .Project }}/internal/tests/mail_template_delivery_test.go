package tests

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
	"{{ .Computed.module_name_final }}/internal/common/i18n"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/modules/auth"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
	"{{ .Computed.module_name_final }}/internal/modules/mailtemplate"
)

func newTemplateEmailCodes(store *db.Store, sender auth.EmailSender, cfg auth.EmailConfig, key string) (*auth.EmailCodes, error) {
	cfg.Templates = auth.EmailTemplateIDs{
		EmailLinked:                    "auth.email_linked",
		EmailChangedRecovery:           "auth.email_changed_recovery",
		EmailUnlinkedRecovery:          "auth.email_unlinked_recovery",
		EmailRecovered:                 "auth.email_recovered",
		SignInCode:                     "auth.sign_in_code",
		EmailBindingCode:               "auth.email_binding_code",
		SensitiveOperationCode:         "auth.sensitive_operation_code",
		AuthenticatorResetCode:         "auth.totp_reset_code",
		ConfirmEmailUnlinking:          "auth.confirm_email_unlinking",
		EmailUnlinked:                  "auth.email_unlinked",
		AuthenticatorLinked:            "auth.totp_linked",
		AuthenticatorRelinked:          "auth.totp_relinked",
		SensitiveOperationNotification: "auth.sensitive_operation_notification",
	}
	codes, err := auth.NewEmailCodes(store, sender, cfg, key)
	if err == nil {
		limits, _ := pagination.New(100, 100)
		codes.SetEmailTemplates(mailtemplate.New(store, limits))
		sum := sha256.Sum256([]byte("test-recovery-cipher:" + key))
		if block, cipherErr := aes.NewCipher(sum[:]); cipherErr == nil {
			if aead, gcmErr := cipher.NewGCM(block); gcmErr == nil {
				codes.SetRecoveryCipher(aead)
			}
		}
	}
	return codes, err
}

func TestPublishedEmailDeliveryUsesLatestSnapshot(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	limits, _ := pagination.New(100, 100)
	module := mailtemplate.New(store, limits)
	ctx := t.Context()
	var id int64
	if err := store.DB.QueryRow(ctx, `SELECT id FROM t_mail_template WHERE template_id='auth.sign_in_code'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	values := map[string]string{"account": "<owner>", "code": "765432", "expires_at": "2030-01-01T00:00:00Z"}
	subject, plain, html, err := module.RenderPublished(ctx, "auth.sign_in_code", "zh-CN", values)
	if err != nil || !strings.Contains(plain, "765432") || !strings.Contains(html, "&lt;o***") || strings.Contains(plain, "482916") {
		t.Fatal("initial rendering", err)
	}
	current, err := module.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	for locale, translation := range current.Content {
		translation.Subject = "Updated publication"
		current.Content[locale] = translation
	}
	draft, err := module.Update(ctx, id, mailtemplate.UpdateInput{Revision: current.Revision, Content: &current.Content})
	if err != nil {
		t.Fatal(err)
	}
	got, _, _, err := module.RenderPublished(ctx, "auth.sign_in_code", "zh-CN", values)
	if err != nil || got != subject {
		t.Fatal("draft affected delivery", err)
	}
	if _, err = module.Publish(ctx, id, mailtemplate.PublishInput{Revision: draft.Revision}); err != nil {
		t.Fatal(err)
	}
	got, _, _, err = module.RenderPublished(ctx, "auth.sign_in_code", "zh-CN", values)
	if err != nil || !strings.Contains(got, "Updated publication") {
		t.Fatal("publication not live", err)
	}
	if _, _, _, err = module.RenderPublished(ctx, "auth.sign_in_code", "zh-CN", map[string]string{"account": "owner"}); err == nil {
		t.Fatal("preview values used")
	}
	if err = module.Delete(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = module.RenderPublished(ctx, "auth.sign_in_code", "zh-CN", values); err == nil {
		t.Fatal("deleted template rendered")
	}
}

// Exercise every seeded template through the real outbox/River worker. The sink
// rejects incomplete MIME inputs and verifies delivery is finalized only afterward.
type templateDeliverySink struct {
	emailSink
	language string
}

func (s *templateDeliverySink) SendHTML(ctx context.Context, recipient, subject, plain, html string) error {
	if !strings.Contains(html, `<div lang="`+s.language+`">`) || strings.Contains(html, `<div lang="`+map[string]string{"en-US": "zh-CN", "zh-CN": "en-US"}[s.language]+`">`) || subject == "" || plain == "" || !strings.Contains(html, "<div") || strings.Contains(plain, "example-user") || strings.Contains(plain, "482916") {
		return mailtemplate.ErrInvalid
	}
	return s.emailSink.SendHTML(ctx, recipient, subject, plain, html)
}

func TestAllAuthEmailTemplatesThroughRiver(t *testing.T) {
	t.Parallel()
	for _, metadata := range []string{`{}`, `{"language":null}`, `{"language":""}`, `{"language":"zh-CN"}`, `{"language":"en-US"}`, `{"language":"fr-FR"}`} {
		t.Run(metadata, func(t *testing.T) { testAuthEmailLanguageThroughRiver(t, metadata) })
	}
}

func testAuthEmailLanguageThroughRiver(t *testing.T, metadata string) {
	store := permissionDatabase(t)
	ctx := t.Context()
	language := "zh-CN"
	if strings.Contains(metadata, "en-US") {
		language = "en-US"
	}
	if _, err := store.DB.Exec(ctx, `UPDATE t_user SET metadata=$1::jsonb WHERE id=1`, metadata); err != nil {
		t.Fatal(err)
	}
	sink := &templateDeliverySink{language: language}
	codes, err := newTemplateEmailCodes(store, sink, auth.EmailConfig{UnlinkURL: "https://example.test/auth/unbind-email", CodeTTL: time.Minute, ResendInterval: time.Minute, MaxAttempts: 3, SendLimit: 1, SensitiveLifetime: 10 * time.Minute}, strings.Repeat("k", 64))
	if err != nil {
		t.Fatal(err)
	}
	purposes := []struct {
		name string
		code int16
	}{
		{"login", 1}, {"bind", 2}, {"sensitive", 4}, {"totp_reset", 6}, {"unlink", 5},
		{"unlink_notice", 7}, {"email_linked", 11}, {"totp_bound", 8}, {"totp_rebound", 9}, {"sensitive_notice", 10},
	}
	for _, purpose := range purposes {
		var detail any
		if purpose.code == 10 {
			detail = `{"version":2,"create_count":1,"delete_count":1,"update_count":1,"permission_count":1,"started_at":1700000000000,"ended_at":1700000300000}`
		}
		expiresAt := time.Now().Add(time.Minute).UnixMilli()
		ticketID := "template-" + purpose.name
		var challengeID any
		if purpose.code <= 6 {
			var id int64
			if err = store.DB.QueryRow(ctx, `INSERT INTO t_auth_email_challenge(verification_id,browser_uuid,purpose,identifier,user_id,recipient,credential_version,code_hash,expired_at) VALUES($1,'836be6df-8db4-4890-a888-a6c02b371b2c',$2,'sink@example.test',1,'sink@example.test',1,$3,$4) RETURNING id`, ticketID, purpose.code, make([]byte, 32), expiresAt).Scan(&id); err != nil {
				t.Fatal(err)
			}
			challengeID = id
		}
		_, err = store.DB.Exec(ctx, `INSERT INTO t_auth_email_outbox(ticket_id,user_id,challenge_id,purpose,recipient,credential_version,expired_at,delivery_mac,notice_detail) VALUES($1,1,$2,$3,'sink@example.test',1,$4,decode(repeat('00',32),'hex'),$5::jsonb)`, ticketID, challengeID, purpose.code, expiresAt, detail)
		if err != nil {
			t.Fatal(err)
		}
	}
	sealFixtureEmails(t, store)
	stop, err := codes.StartWorkers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		var count int
		if err = store.DB.QueryRow(ctx, `SELECT count(*) FROM t_auth_email_outbox WHERE ticket_id LIKE 'template-%' AND status = 2`).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count == len(purposes) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("not all template purposes delivered")
}

// Sign synthetic renderer fixtures using their known test key and enqueue their River jobs.
// Production writes seal and enqueue in the insertion transaction; this helper is never available to the app.
func sealFixtureEmails(t *testing.T, store *db.Store) {
	t.Helper()
	rows, err := store.DB.Query(t.Context(), `SELECT o.ticket_id,o.user_id,o.recipient,o.purpose,o.created_at,o.expired_at,COALESCE(o.notice_detail::text, ''),u.username,COALESCE(u.metadata->>'language','') FROM t_auth_email_outbox o JOIN t_user u ON u.id=o.user_id WHERE o.ticket_id LIKE 'template-%'`)
	if err != nil {
		t.Fatal(err)
	}
	type fixture struct {
		id, account, language, queue string
		signature                    []byte
	}
	var fixtures []fixture
	purposeNames := map[int16]string{
		1: "login", 2: "bind", 3: "email_change", 4: "sensitive", 5: "unlink", 6: "totp_reset",
		7: "unlink_notice", 8: "totp_bound", 9: "totp_rebound", 10: "sensitive_notice",
		11: "email_linked", 12: "email_change_recovery", 13: "email_unlink_recovery", 14: "email_recovered",
	}
	for rows.Next() {
		var f fixture
		var uid, created, expires int64
		var purposeCode int16
		var recipient, detail string
		if err = rows.Scan(&f.id, &uid, &recipient, &purposeCode, &created, &expires, &detail, &f.account, &f.language); err != nil {
			t.Fatal(err)
		}
		purpose := purposeNames[purposeCode]
		canonicalDetail := detail
		if strings.TrimSpace(detail) != "" {
			var parsed any
			dec := json.NewDecoder(strings.NewReader(detail))
			dec.UseNumber()
			if dec.Decode(&parsed) == nil {
				if encoded, err := json.Marshal(parsed); err == nil {
					canonicalDetail = string(encoded)
				}
			}
		}
		raw, _ := json.Marshal([]any{f.id, uid, recipient, purpose, created, expires, canonicalDetail, f.account, f.language})
		mac := hmac.New(sha256.New, []byte(strings.Repeat("k", 64)))
		mac.Write([]byte("auth-email\x00delivery-v1\x00" + string(raw)))
		f.signature = mac.Sum(nil)
		f.queue = "auth_email_interactive"
		if purposeCode >= 7 {
			f.queue = "auth_email_notice"
		}
		fixtures = append(fixtures, f)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fixtures {
		if _, err = store.DB.Exec(t.Context(), `UPDATE t_auth_email_outbox SET delivery_account=$2,delivery_language=$3,delivery_mac=$4 WHERE ticket_id=$1`, f.id, f.account, f.language, f.signature); err != nil {
			t.Fatal(err)
		}
		if _, err = store.DB.Exec(t.Context(), `INSERT INTO river_job (kind, queue, args, max_attempts) VALUES ('auth_email_deliver', $2, jsonb_build_object('ticket_id', $1::text), 25)`, f.id, f.queue); err != nil {
			t.Fatal(err)
		}
	}
}

type recordingHTMLSink struct {
	mu      sync.Mutex
	subject string
	html    string
	sent    int
}

func (*recordingHTMLSink) Ready() bool { return true }

func (s *recordingHTMLSink) SendHTML(_ context.Context, _, subject, _, html string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subject = subject
	s.html = html
	s.sent++
	return nil
}

func TestEmailDeliveryAcceptLanguageAndMissingDefaultLocaleSkip(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	ctx := t.Context()
	localizer := localization.New()
	if err := localizer.Install([]byte(`{
		"schema_version":2,
		"default_locale":"zh-CN",
		"locales":[
			{"tag":"zh-CN","name":"简体中文","enabled":true},
			{"tag":"en-US","name":"English","enabled":true},
			{"tag":"ja-JP","name":"日本語","enabled":true}
		],
		"messages":{
			"zh-CN":{"backend":{},"frontend":{}},
			"en-US":{"backend":{},"frontend":{}},
			"ja-JP":{"backend":{},"frontend":{}}
		}
	}`)); err != nil {
		t.Fatal(err)
	}
	limits, _ := pagination.New(100, 100)
	templates := mailtemplate.New(store, limits)
	templates.SetLocales(localizer)
	sink := &recordingHTMLSink{}
	codes, err := auth.NewEmailCodes(store, sink, auth.EmailConfig{
		Templates: auth.EmailTemplateIDs{
			SignInCode:                     "auth.sign_in_code",
			SensitiveOperationNotification: "auth.sensitive_operation_notification",
		},
		CodeTTL:        time.Minute,
		ResendInterval: time.Second,
		MaxAttempts:    3,
		SendLimit:      3,
		AlertTiers:     []auth.AlertTier{ {Window: time.Minute, Count: 1}},
	}, strings.Repeat("k", 64))
	if err != nil {
		t.Fatal(err)
	}
	codes.SetEmailTemplates(templates)
	codes.SetLocales(localizer)
	stop, err := codes.StartWorkers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	waitStatus := func(ticketID string, want int16) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
			var status int16
			if err := store.DB.QueryRow(ctx, `SELECT status FROM t_auth_email_outbox WHERE ticket_id=$1`, ticketID).Scan(&status); err != nil {
				t.Fatal(err)
			}
			if status == want {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("ticket %s did not reach status %d", ticketID, want)
	}

	// 1. User has no language -> falls back to Accept-Language (en-US).
	if _, err := store.DB.Exec(ctx, `UPDATE t_user SET metadata='{}'::jsonb WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	reqCtx := i18n.WithAcceptLanguage(ctx, "en-US,zh-CN;q=0.5")
	state, err := codes.Send(reqCtx, "836be6df-8db4-4890-a888-a6c02b371b2c", "198.51.100.1", "login", "sink1@example.test", "sink1@example.test", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(state.VerificationID, 2)
	sink.mu.Lock()
	if !strings.Contains(sink.html, `<div lang="en-US">`) {
		sink.mu.Unlock()
		t.Fatalf("expected en-US from Accept-Language, got %s", sink.html)
	}
	sink.mu.Unlock()

	// 2. User has language set (zh-CN) -> overrides Accept-Language (en-US).
	if _, err := store.DB.Exec(ctx, `UPDATE t_user SET metadata='{"language":"zh-CN"}'::jsonb WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	state, err = codes.Send(reqCtx, "836be6df-8db4-4890-a888-a6c02b371b2d", "198.51.100.2", "login", "sink2@example.test", "sink2@example.test", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(state.VerificationID, 2)
	sink.mu.Lock()
	if !strings.Contains(sink.html, `<div lang="zh-CN">`) {
		sink.mu.Unlock()
		t.Fatalf("expected zh-CN from user preference, got %s", sink.html)
	}
	sink.mu.Unlock()

	// 3. Admin switches default locale to ja-JP (absent from seeded templates).
	// User unset + unsupported Accept-Language -> falls back to default (ja-JP) -> skipped immediately (status=3, attempts=1, 0 SMTP calls).
	if err := localizer.Install([]byte(`{
		"schema_version":2,
		"default_locale":"ja-JP",
		"locales":[
			{"tag":"ja-JP","name":"日本語","enabled":true},
			{"tag":"zh-CN","name":"简体中文","enabled":true},
			{"tag":"en-US","name":"English","enabled":true}
		],
		"messages":{
			"ja-JP":{"backend":{},"frontend":{}},
			"zh-CN":{"backend":{},"frontend":{}},
			"en-US":{"backend":{},"frontend":{}}
		}
	}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(ctx, `UPDATE t_user SET metadata='{}'::jsonb WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	sink.mu.Lock()
	beforeCount := sink.sent
	sink.mu.Unlock()
	unsupportedCtx := i18n.WithAcceptLanguage(ctx, "fr-FR")
	state, err = codes.Send(unsupportedCtx, "836be6df-8db4-4890-a888-a6c02b371b2e", "198.51.100.3", "login", "sink3@example.test", "sink3@example.test", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(state.VerificationID, 3)
	var attempts int
	if err := store.DB.QueryRow(ctx, `SELECT attempts FROM t_auth_email_outbox WHERE ticket_id=$1`, state.VerificationID).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	sink.mu.Lock()
	afterCount := sink.sent
	sink.mu.Unlock()
	if attempts != 1 || afterCount != beforeCount {
		t.Fatalf("expected immediate skip without SMTP or retries, attempts=%d sent=%d", attempts, afterCount-beforeCount)
	}

	// 4. Background security alert (no HTTP header) follows same rule -> skipped when default ja-JP template is missing.
	if _, err := store.DB.Exec(ctx, `UPDATE t_user SET email='sink4@example.test', email_verified_at=1 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(ctx, `UPDATE t_sensitive_scan SET slot=-id`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(ctx, `INSERT INTO t_sensitive_operation(user_id, operation_kind, permission_related) VALUES (1, 3, true)`); err != nil {
		t.Fatal(err)
	}
	if err := codes.ScanSensitiveOperations(ctx); err != nil {
		t.Fatal(err)
	}
	var noticeTicket string
	if err := store.DB.QueryRow(ctx, `SELECT ticket_id FROM t_auth_email_outbox WHERE purpose=10 ORDER BY id DESC LIMIT 1`).Scan(&noticeTicket); err != nil {
		t.Fatal(err)
	}
	waitStatus(noticeTicket, 3)
	sink.mu.Lock()
	afterNoticeCount := sink.sent
	sink.mu.Unlock()
	if afterNoticeCount != beforeCount {
		t.Fatalf("expected security alert skipped without SMTP, sent=%d", afterNoticeCount-beforeCount)
	}

	// 5. Background security alert with user language set (en-US) still delivers in en-US even without HTTP header.
	if _, err := store.DB.Exec(ctx, `UPDATE t_user SET metadata='{"language":"en-US"}'::jsonb WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(ctx, `DELETE FROM t_sensitive_operation`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(ctx, `UPDATE t_sensitive_scan SET slot=-id`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(ctx, `INSERT INTO t_sensitive_operation(user_id, operation_kind, permission_related) VALUES (1, 3, true)`); err != nil {
		t.Fatal(err)
	}
	if err := codes.ScanSensitiveOperations(ctx); err != nil {
		t.Fatal(err)
	}
	var userNoticeTicket string
	if err := store.DB.QueryRow(ctx, `SELECT ticket_id FROM t_auth_email_outbox WHERE purpose=10 AND ticket_id<>$1 ORDER BY id DESC LIMIT 1`, noticeTicket).Scan(&userNoticeTicket); err != nil {
		t.Fatal(err)
	}
	waitStatus(userNoticeTicket, 2)
	sink.mu.Lock()
	if sink.sent != beforeCount+1 || !strings.Contains(sink.html, `<div lang="en-US">`) {
		sink.mu.Unlock()
		t.Fatalf("expected en-US security alert delivery, sent=%d html=%s", sink.sent-beforeCount, sink.html)
	}
	sink.mu.Unlock()
}

func TestEmailDeliverySubjectPrefixByServerEnv(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	ctx := t.Context()
	limits, _ := pagination.New(100, 100)
	templates := mailtemplate.New(store, limits)
	sink := &recordingHTMLSink{}
	codes, err := auth.NewEmailCodes(store, sink, auth.EmailConfig{
		Templates:      auth.EmailTemplateIDs{SignInCode: "auth.sign_in_code"},
		CodeTTL:        time.Minute,
		ResendInterval: time.Second,
		MaxAttempts:    3,
		SendLimit:      3,
	}, strings.Repeat("k", 64))
	if err != nil {
		t.Fatal(err)
	}
	codes.SetEmailTemplates(templates)
	stop, err := codes.StartWorkers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	waitDelivered := func(ticketID string) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
			var status int16
			if err := store.DB.QueryRow(ctx, `SELECT status FROM t_auth_email_outbox WHERE ticket_id=$1`, ticketID).Scan(&status); err != nil {
				t.Fatal(err)
			}
			if status == 2 {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("ticket %s was not delivered", ticketID)
	}

	for i, tc := range []struct {
		env, lang, want string
	}{
		{"staging", "zh-CN", "【staging】登录验证码"},
		{"staging", "en-US", "[staging] Sign-in code"},
		{"prod", "zh-CN", "登录验证码"},
		{"prod", "en-US", "Sign-in code"},
	} {
		templates.SetServerEnv(tc.env)
		if _, err := store.DB.Exec(ctx, `UPDATE t_user SET metadata=jsonb_build_object('language', $1::text) WHERE id=1`, tc.lang); err != nil {
			t.Fatal(err)
		}
		uuid := "836be6df-8db4-4890-a888-a6c02b371b3" + string(rune('0'+i))
		ip := "198.51.100." + string(rune('1'+i))
		recipient := "env" + string(rune('0'+i)) + "@example.test"
		state, err := codes.Send(ctx, uuid, ip, "login", recipient, recipient, 1, 1)
		if err != nil {
			t.Fatal(err)
		}
		waitDelivered(state.VerificationID)
		sink.mu.Lock()
		got := sink.subject
		sink.mu.Unlock()
		if got != tc.want {
			t.Fatalf("env=%q lang=%q: subject=%q, want %q", tc.env, tc.lang, got, tc.want)
		}
	}
}
