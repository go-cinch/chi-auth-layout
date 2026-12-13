package tests

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/jackc/pgx/v5/pgconn"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/config"
	"{{ .Computed.module_name_final }}/internal/common/idempotency"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/common/server"
	"{{ .Computed.module_name_final }}/internal/modules/audit"
	"{{ .Computed.module_name_final }}/internal/modules/auth"
	"{{ .Computed.module_name_final }}/internal/modules/dictionary"
)

func TestEmailRecoveryReservationAndChainPostgres(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	ctx := t.Context()
	now := time.Now().UnixMilli()
	exp := now + (30 * 24 * time.Hour).Milliseconds()

	hash := func(label string) []byte {
		sum := sha256.Sum256([]byte(label))
		return sum[:]
	}

	// Seed 3 linear recovery records for user 1: email1 -> email2 -> email3 -> email4.
	var id1, id2, id3 int64
	if err := store.DB.QueryRow(ctx, `INSERT INTO t_auth_email_recovery
		(created_at, updated_at, user_id, action, old_email, new_email, token_hash, status, expired_at)
		VALUES ($1, $1, 1, 1, 'email1@example.test', 'email2@example.test', $2, 1, $3)
		RETURNING id`, now, hash("token-1"), exp).Scan(&id1); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow(ctx, `INSERT INTO t_auth_email_recovery
		(created_at, updated_at, user_id, action, old_email, new_email, token_hash, status, expired_at)
		VALUES ($1, $1, 1, 1, 'email2@example.test', 'email3@example.test', $2, 1, $3)
		RETURNING id`, now+1, hash("token-2"), exp).Scan(&id2); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow(ctx, `INSERT INTO t_auth_email_recovery
		(created_at, updated_at, user_id, action, old_email, new_email, token_hash, status, expired_at)
		VALUES ($1, $1, 1, 1, 'email3@example.test', 'email4@example.test', $2, 1, $3)
		RETURNING id`, now+2, hash("token-3"), exp).Scan(&id3); err != nil {
		t.Fatal(err)
	}

	// Another user cannot claim reserved old_email as username or email via trigger.
	if _, err := store.DB.Exec(ctx, `INSERT INTO t_user (username, code, status) VALUES ('email1@example.test', 'RSVD0001', 1)`); err == nil {
		t.Fatal("trigger allowed another user to register reserved old_email as username")
	}
	if _, err := store.DB.Exec(ctx, `INSERT INTO t_user (username, email, email_verified_at, code, status) VALUES ('other_user', 'email2@example.test', $1, 'RSVD0002', 1)`, now+2); err == nil {
		t.Fatal("trigger allowed another user to bind reserved old_email")
	}

	// User 1 (owner) is allowed to restore email2 while active reservation exists.
	if _, err := store.DB.Exec(ctx, `UPDATE t_user SET email = 'email2@example.test', email_verified_at = $1, updated_at = $1 WHERE id = 1`, now+3); err != nil {
		t.Fatalf("owner must be allowed to restore own reserved email: %v", err)
	}

	// Simulate email2 recovery: mark id2 reverted (2) and invalidate strictly downstream (id > id2 -> 3).
	if _, err := store.DB.Exec(ctx, `UPDATE t_auth_email_recovery SET status = 2, updated_at = $2 WHERE id = $1`, id2, now+4); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(ctx, `UPDATE t_auth_email_recovery SET status = 3, updated_at = $3 WHERE user_id = $1 AND id > $2 AND status = 1`, 1, id2, now+4); err != nil {
		t.Fatal(err)
	}

	var st1, st2, st3 int16
	if err := store.DB.QueryRow(ctx, `SELECT status FROM t_auth_email_recovery WHERE id = $1`, id1).Scan(&st1); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow(ctx, `SELECT status FROM t_auth_email_recovery WHERE id = $1`, id2).Scan(&st2); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow(ctx, `SELECT status FROM t_auth_email_recovery WHERE id = $1`, id3).Scan(&st3); err != nil {
		t.Fatal(err)
	}
	if st1 != 1 || st2 != 2 || st3 != 3 {
		t.Fatalf("unexpected chain statuses: id1=%d id2=%d id3=%d", st1, st2, st3)
	}

	// Verify recovery mail templates and outbox schema for recovery notices.
	var count int
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_mail_template WHERE category = 5`).Scan(&count); err != nil || count != 3 {
		t.Fatalf("expected 3 seeded recovery mail templates, got %d (%v)", count, err)
	}
	if _, err := store.DB.Exec(ctx, `INSERT INTO t_auth_email_outbox
		(ticket_id, purpose, user_id, recipient, credential_version, expired_at, delivery_mac)
		VALUES ('rec-notice', 12, 1, 'email1@example.test', 1, $1, decode(repeat('ab', 32), 'hex'))`, exp); err != nil {
		t.Fatal(err)
	}
	tooLongEmail := strings.Repeat("a", 245) + "@example.com"
	for _, tc := range []struct {
		query      string
		args       []any
		constraint string
	}{
		{`INSERT INTO t_auth_email_recovery (user_id, action, old_email, new_email, token_hash, expired_at) VALUES (1, 2, $1, NULL, decode(repeat('aa', 32), 'hex'), $2)`, []any{tooLongEmail, exp}, "ck_auth_email_recovery_old_email"},
		{`INSERT INTO t_auth_email_recovery (user_id, action, old_email, new_email, token_hash, expired_at) VALUES (1, 1, 'ok@example.test', $1, decode(repeat('bb', 32), 'hex'), $2)`, []any{tooLongEmail, exp}, "ck_auth_email_recovery_new_email"},
	} {
		_, err := store.DB.Exec(ctx, tc.query, tc.args...)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != tc.constraint {
			t.Fatalf("expected %s, got %v", tc.constraint, err)
		}
	}
}

type capturedEmail struct {
	recipient string
	subject   string
	plain     string
	html      string
}

type recoveryEmailSink struct {
	mu       sync.Mutex
	messages []capturedEmail
}

func (*recoveryEmailSink) Ready() bool { return true }

func (s *recoveryEmailSink) SendHTML(_ context.Context, recipient, subject, plain, html string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = append(s.messages, capturedEmail{
		recipient: recipient,
		subject:   subject,
		plain:     plain,
		html:      html,
	})
	return nil
}

func (s *recoveryEmailSink) waitFor(t *testing.T, startIdx int, match func(capturedEmail) bool) (capturedEmail, int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		for i := startIdx; i < len(s.messages); i++ {
			if match(s.messages[i]) {
				msg := s.messages[i]
				s.mu.Unlock()
				return msg, i + 1
			}
		}
		s.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t.Fatalf("timed out waiting for expected email after index %d (captured=%d)", startIdx, len(s.messages))
	return capturedEmail{}, 0
}

func (s *recoveryEmailSink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.messages)
}

func encryptTestRecoveryJWE(t *testing.T, challenge *auth.CredentialChallenge, typ string, payload any) auth.EncryptedLoginInput {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	jwkJSON, err := json.Marshal(challenge.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	var jwk jose.JSONWebKey
	if err := json.Unmarshal(jwkJSON, &jwk); err != nil {
		t.Fatal(err)
	}
	opts := (&jose.EncrypterOptions{}).WithType(jose.ContentType(typ))
	encrypter, err := jose.NewEncrypter(jose.A256GCM, jose.Recipient{
		Algorithm: jose.RSA_OAEP_256,
		Key:       jwk.Key,
		KeyID:     challenge.KeyID,
	}, opts)
	if err != nil {
		t.Fatal(err)
	}
	obj, err := encrypter.Encrypt(raw)
	if err != nil {
		t.Fatal(err)
	}
	compact, err := obj.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return auth.EncryptedLoginInput{ChallengeID: challenge.ChallengeID, Credential: compact}
}

func TestEmailChangeAndRecoveryEndToEndPostgres(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	ctx := t.Context()
	localizer := testLocalization(t, store)
	mustExec := func(query string, args ...any) {
		t.Helper()
		if _, err := store.DB.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}

	limits, _ := pagination.New(100, 100)
	dictionaries, err := dictionary.New(store, dictionary.NewMemoryValueCache(), testDictionaryCacheTTL, limits)
	if err != nil {
		t.Fatal(err)
	}
	captcha, err := auth.NewPointCaptcha(auth.NewMemoryPointCaptchaStore(), dictionaries, 5, time.Minute, 300, 180, 22, false)
	if err != nil {
		t.Fatal(err)
	}
	guard, err := auth.NewPasswordChangeGuard(auth.NewMemoryPasswordFailureStore(), captcha, 3, 6, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	slider, err := auth.NewSliderCaptcha(auth.NewMemoryPointCaptchaStore(), auth.SliderCaptchaConfig{TTL: time.Minute, MinimumDuration: 100 * time.Millisecond, SkipDuration: true})
	if err != nil {
		t.Fatal(err)
	}
	memorySessions := auth.NewMemorySessionStore()
	t.Cleanup(func() { _ = memorySessions.Close() })
	key := strings.Repeat("k", 64)
	sessions, err := auth.NewSessions(memorySessions, auth.SessionConfig{
		Issuer:           "email-recovery-e2e",
		Key:              key,
		SessionLifetime:  time.Hour,
		RememberLifetime: 24 * time.Hour,
		RetryWindow:      time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	credentials, err := auth.NewCredentials("email-recovery-e2e", "", time.Minute, auth.NewMemoryChallengeStore())
	if err != nil {
		t.Fatal(err)
	}
	manager, err := authn.New("email-recovery-e2e", key, time.Hour, auth.NewIdentityValidator(store, sessions))
	if err != nil {
		t.Fatal(err)
	}
	module := auth.New(store, manager, credentials, sessions, captcha, slider, guard, localizer, nil, &auth.Verification{})
	module.SetRegistrationEnabled(true)
	manager.SetHTTPSecurityPolicy(module.CheckHTTPSecurity)

	sink := &recoveryEmailSink{}
	codes, err := newTemplateEmailCodes(store, sink, auth.EmailConfig{
		UnlinkURL:              "https://pc.example.test/auth/unbind-email",
		RecoveryURL:            "https://pc.example.test/auth/recover-email",
		RecoveryTTL:            30 * 24 * time.Hour,
		RecoveryFreezeDuration: 7 * 24 * time.Hour,
		CodeTTL:                time.Minute,
		ResendInterval:         time.Minute,
		SendLimit:              20,
		MaxAttempts:            5,
	}, key)
	if err != nil {
		t.Fatal(err)
	}
	module.SetEmailCodes(codes)

	stopWorkers, err := codes.StartWorkers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stopWorkers)

	httpConfig := &config.Config{Audit: config.DefaultAudit()}
	httpConfig.Auth.Authorization.Enabled = true
	httpConfig.Idempotency.TTL = time.Minute
	auditModule := audit.New(store, limits, config.DefaultAudit())
	router, err := server.NewRouter(httpConfig, manager, idempotency.NewMemoryStore(), module, auditModule)
	if err != nil {
		t.Fatal(err)
	}

	initialPass := "InitialPass123!"
	recoveredPass := "RecoveredPass456!"
	initialHash, err := auth.HashPassword(initialPass)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(`INSERT INTO t_user (id, username, code, status, email, email_verified_at) VALUES
		(201, 'e2e_owner', 'E2E00201', 1, 'a@example.test', 1),
		(202, 'e2e_other', 'E2E00202', 1, NULL, NULL),
		(203, 'e2e_circular', 'E2E00203', 1, 'circ-a@example.test', 1)`)
	mustExec(`INSERT INTO t_user_action_relation (user_id, action_id)
		SELECT u.id, a.id FROM (VALUES (201), (202), (203)) AS u(id)
		CROSS JOIN t_action a WHERE a.word = 'admin:default:system:default'`)
	mustExec(`INSERT INTO t_user_security (user_id, password_hash, login_count) VALUES (201, $1, 1), (202, $1, 1), (203, $1, 1)`, string(initialHash))

	callHTTP := func(method, path string, body any, accessToken string) *httptest.ResponseRecorder {
		t.Helper()
		var reader *strings.Reader
		if body != nil {
			encoded, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			reader = strings.NewReader(string(encoded))
		} else {
			reader = strings.NewReader("")
		}
		req := httptest.NewRequest(method, path, reader)
		req.Header.Set("X-Auth-Scope", "admin")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if accessToken != "" {
			req.Header.Set("Authorization", "Bearer "+accessToken)
		}
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		return res
	}

	login := func(username, password string) *auth.LoginResult {
		t.Helper()
		input, err := sliderLoginInput(ctx, slider, username, password, false)
		if err != nil {
			t.Fatal(err)
		}
		res, err := module.Login(ctx, input)
		if err != nil {
			t.Fatalf("login(%s): %v", username, err)
		}
		return res
	}

	extractCode := func(plain string) string {
		t.Helper()
		code := regexp.MustCompile(`[0-9]{6}`).FindString(plain)
		if code == "" {
			t.Fatalf("no 6-digit verification code found in body: %q", plain)
		}
		return code
	}

	extractRecoveryToken := func(plain string) string {
		t.Helper()
		_, frag, ok := strings.Cut(plain, "https://pc.example.test/auth/recover-email#token=")
		if !ok {
			t.Fatalf("recovery link missing from email body: %q", plain)
		}
		tok, _, _ := strings.Cut(frag, "\n")
		tok = strings.TrimSpace(tok)
		if tok == "" {
			t.Fatalf("empty recovery token in email body: %q", plain)
		}
		return tok
	}

	browserUUID := "d6eefc2b-1e8d-4446-9f69-3f2bd62d8a75"

	changeEmailE2E := func(accessToken, password, oldEmail, newEmail string, expectRecovery bool) (*auth.LoginResult, string) {
		t.Helper()
		mustExec(`DELETE FROM t_auth_email_cooldown`)

		// 1. Challenge + verify identity via password fallback.
		chRes := callHTTP(http.MethodPost, "/challenge", auth.ChallengeInput{Purpose: "email_change_verify"}, accessToken)
		if chRes.Code != http.StatusOK {
			t.Fatalf("email_change_verify challenge = %d: %s", chRes.Code, chRes.Body.String())
		}
		var verifyCh auth.CredentialChallenge
		if err := json.Unmarshal(chRes.Body.Bytes(), &verifyCh); err != nil {
			t.Fatal(err)
		}
		verifyJWE := encryptTestRecoveryJWE(t, &verifyCh, "email-change-verify+jwe", map[string]any{
			"challenge_id": verifyCh.ChallengeID,
			"password":     password,
		})
		verifyRes := callHTTP(http.MethodPost, "/email/change/verify", verifyJWE, accessToken)
		if verifyRes.Code != http.StatusOK {
			t.Fatalf("POST /email/change/verify = %d: %s", verifyRes.Code, verifyRes.Body.String())
		}
		var verified auth.EmailChangeVerifyResult
		if err := json.Unmarshal(verifyRes.Body.Bytes(), &verified); err != nil || verified.ChangeToken == "" {
			t.Fatalf("unexpected verify response: %s (%v)", verifyRes.Body.String(), err)
		}

		// 2. Request verification code to newEmail and wait for River worker delivery.
		beforeCode := sink.count()
		codeRes := callHTTP(http.MethodPost, "/email/change/code", auth.EmailChangeCodeInput{
			ChangeToken: verified.ChangeToken,
			BrowserUUID: browserUUID,
			Email:       newEmail,
		}, accessToken)
		if codeRes.Code != http.StatusOK {
			t.Fatalf("POST /email/change/code = %d: %s", codeRes.Code, codeRes.Body.String())
		}
		var codeState auth.EmailCodeStatus
		if err := json.Unmarshal(codeRes.Body.Bytes(), &codeState); err != nil || codeState.VerificationID == "" {
			t.Fatalf("unexpected code state: %s (%v)", codeRes.Body.String(), err)
		}
		codeMsg, _ := sink.waitFor(t, beforeCode, func(m capturedEmail) bool {
			return m.recipient == newEmail && regexp.MustCompile(`[0-9]{6}`).MatchString(m.plain)
		})
		code := extractCode(codeMsg.plain)

		// 3. Challenge + confirm email change with JWE.
		beforeConfirm := sink.count()
		changeChRes := callHTTP(http.MethodPost, "/challenge", auth.ChallengeInput{Purpose: "email_change"}, accessToken)
		if changeChRes.Code != http.StatusOK {
			t.Fatalf("email_change challenge = %d: %s", changeChRes.Code, changeChRes.Body.String())
		}
		var changeCh auth.CredentialChallenge
		if err := json.Unmarshal(changeChRes.Body.Bytes(), &changeCh); err != nil {
			t.Fatal(err)
		}
		changeJWE := encryptTestRecoveryJWE(t, &changeCh, "email-change+jwe", auth.EmailChangeInput{
			ChallengeID:      changeCh.ChallengeID,
			ChangeToken:      verified.ChangeToken,
			Email:            newEmail,
			BrowserUUID:      browserUUID,
			VerificationID:   codeState.VerificationID,
			VerificationCode: code,
		})
		changeRes := callHTTP(http.MethodPost, "/email/change", changeJWE, accessToken)
		if changeRes.Code != http.StatusOK {
			t.Fatalf("POST /email/change (%s -> %s) = %d: %s", oldEmail, newEmail, changeRes.Code, changeRes.Body.String())
		}
		var rotated auth.LoginResult
		if err := json.Unmarshal(changeRes.Body.Bytes(), &rotated); err != nil || rotated.AccessToken == "" {
			t.Fatalf("missing rotated login result: %s (%v)", changeRes.Body.String(), err)
		}

		// Wait for linked notice on newEmail.
		sink.waitFor(t, beforeConfirm, func(m capturedEmail) bool {
			return m.recipient == newEmail && (strings.Contains(m.subject, "邮箱已绑定") || strings.Contains(m.subject, "Email linked"))
		})

		if !expectRecovery {
			sink.waitFor(t, beforeConfirm, func(m capturedEmail) bool {
				return m.recipient == oldEmail && (strings.Contains(m.subject, "邮箱已解绑") || strings.Contains(m.subject, "Email unlinked"))
			})
			return &rotated, ""
		}

		recMsg, _ := sink.waitFor(t, beforeConfirm, func(m capturedEmail) bool {
			return m.recipient == oldEmail && strings.Contains(m.plain, "https://pc.example.test/auth/recover-email#token=")
		})
		return &rotated, extractRecoveryToken(recMsg.plain)
	}

	// Step 1: Perform chained email changes A -> B -> C -> D through real HTTP + River + PostgreSQL.
	session := login("e2e_owner", initialPass)
	session, tokenA := changeEmailE2E(session.AccessToken, initialPass, "a@example.test", "b@example.test", true)
	session, tokenB := changeEmailE2E(session.AccessToken, initialPass, "b@example.test", "c@example.test", true)
	session, tokenC := changeEmailE2E(session.AccessToken, initialPass, "c@example.test", "d@example.test", true)

	// Verify River worker scrubbed notice_detail on delivered recovery emails and routed them to the notice queue.
	var unScrubbed int
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_auth_email_outbox
		WHERE user_id = 201 AND purpose = 12 AND status = 2 AND notice_detail IS NOT NULL`).Scan(&unScrubbed); err != nil || unScrubbed != 0 {
		t.Fatalf("delivered recovery email retained notice_detail: count=%d err=%v", unScrubbed, err)
	}
	var noticeJobs int
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_auth_email_outbox o
		JOIN river_job j ON j.kind = 'auth_email_deliver' AND j.args->>'ticket_id' = o.ticket_id
		WHERE o.user_id = 201 AND o.purpose = 12 AND j.queue = 'auth_email_notice'`).Scan(&noticeJobs); err != nil || noticeJobs != 3 {
		t.Fatalf("email_change_recovery notice jobs = %d, err=%v", noticeJobs, err)
	}

	// Step 2: Displaced old emails remain reserved against other accounts via HTTP APIs.
	availRes := callHTTP(http.MethodGet, "/pub/register/username?username=a@example.test", nil, "")
	if availRes.Code != http.StatusOK || !strings.Contains(availRes.Body.String(), `"available":false`) {
		t.Fatalf("reserved old_email should be unavailable for registration: %d %s", availRes.Code, availRes.Body.String())
	}
	otherSession := login("e2e_other", initialPass)
	bindReserved := callHTTP(http.MethodPost, "/email/code", auth.EmailCodeInput{
		BrowserUUID: browserUUID,
		Email:       "b@example.test",
	}, otherSession.AccessToken)
	if bindReserved.Code != http.StatusConflict || !strings.Contains(bindReserved.Body.String(), "AUTH_EMAIL_OCCUPIED") {
		t.Fatalf("other user binding reserved old_email = %d %s, want 409 AUTH_EMAIL_OCCUPIED", bindReserved.Code, bindReserved.Body.String())
	}

	// Seed an active TOTP factor + recovery code to verify recovery clears both.
	rcSum := sha256.Sum256([]byte("recovery-code-e2e"))
	mustExec(`INSERT INTO t_user_totp (user_id, secret_ciphertext, last_used_step, period_seconds) VALUES (201, 'ciphertext', 0, 30)`)
	mustExec(`INSERT INTO t_user_recovery_code (user_id, code_hash) VALUES (201, $1)`, rcSum[:])

	// Step 3: Inspect middle recovery tokenB (B -> C), then confirm recovery to B.
	inspectRes := callHTTP(http.MethodPost, "/pub/email/recovery/inspect", auth.EmailRecoveryInspectInput{Token: tokenB}, "")
	if inspectRes.Code != http.StatusOK {
		t.Fatalf("POST /pub/email/recovery/inspect = %d: %s", inspectRes.Code, inspectRes.Body.String())
	}
	var inspected auth.EmailRecoveryInspectResult
	if err := json.Unmarshal(inspectRes.Body.Bytes(), &inspected); err != nil {
		t.Fatal(err)
	}
	if inspected.Status != "active" || inspected.Action != "change" || inspected.Account != "e2e_owner" ||
		inspected.RestoreEmail != "b@example.test" || inspected.CurrentEmail != "d@example.test" || inspected.FreezeDurationMs <= 0 {
		t.Fatalf("unexpected inspect result: %+v", inspected)
	}

	pubChRes := callHTTP(http.MethodPost, "/pub/challenge", auth.ChallengeInput{Purpose: "email_recovery"}, "")
	if pubChRes.Code != http.StatusOK {
		t.Fatalf("POST /pub/challenge (email_recovery) = %d: %s", pubChRes.Code, pubChRes.Body.String())
	}
	var recCh auth.CredentialChallenge
	if err := json.Unmarshal(pubChRes.Body.Bytes(), &recCh); err != nil {
		t.Fatal(err)
	}
	beforeRecovery := sink.count()
	confirmJWE := encryptTestRecoveryJWE(t, &recCh, "email-recovery+jwe", auth.EmailRecoveryConfirmInput{
		ChallengeID: recCh.ChallengeID,
		Token:       tokenB,
		NewPassword: recoveredPass,
	})
	confirmRes := callHTTP(http.MethodPost, "/pub/email/recovery/confirm", confirmJWE, "")
	if confirmRes.Code != http.StatusOK {
		t.Fatalf("POST /pub/email/recovery/confirm = %d: %s", confirmRes.Code, confirmRes.Body.String())
	}
	var confirmed auth.EmailRecoveryConfirmResult
	if err := json.Unmarshal(confirmRes.Body.Bytes(), &confirmed); err != nil {
		t.Fatal(err)
	}
	if confirmed.Account != "e2e_owner" || confirmed.RestoredEmail != "b@example.test" || !confirmed.TOTPReset || confirmed.FrozenUntil <= time.Now().UnixMilli() {
		t.Fatalf("unexpected confirm result: %+v", confirmed)
	}

	// Verify River worker delivered recovery confirmation to B and unlink notice to D.
	sink.waitFor(t, beforeRecovery, func(m capturedEmail) bool {
		return m.recipient == "b@example.test" && (strings.Contains(m.subject, "邮箱已恢复") || strings.Contains(m.subject, "Email restored"))
	})
	sink.waitFor(t, beforeRecovery, func(m capturedEmail) bool {
		return m.recipient == "d@example.test" && (strings.Contains(m.subject, "邮箱已解绑") || strings.Contains(m.subject, "Email unlinked"))
	})

	// Step 4: Verify side effects: session revoked, TOTP cleared, password rotated, chain statuses, audit logged.
	if oldInfo := callHTTP(http.MethodGet, "/info?f=metadata", nil, session.AccessToken); oldInfo.Code != http.StatusUnauthorized {
		t.Fatalf("pre-recovery session should be invalidated (401), got %d: %s", oldInfo.Code, oldInfo.Body.String())
	}
	if badLogin, err := sliderLoginInput(ctx, slider, "e2e_owner", initialPass, false); err != nil {
		t.Fatal(err)
	} else if _, err := module.Login(ctx, badLogin); err == nil {
		t.Fatal("old password must not work after recovery")
	}

	var totpRows, rcRows int
	var totpEverBound, totpPending bool
	if err := store.DB.QueryRow(ctx, `SELECT
		(SELECT COUNT(*) FROM t_user_totp WHERE user_id = 201),
		(SELECT COUNT(*) FROM t_user_recovery_code WHERE user_id = 201),
		totp_ever_bound,
		totp_recovery_pending
		FROM t_user_security WHERE user_id = 201`).Scan(&totpRows, &rcRows, &totpEverBound, &totpPending); err != nil {
		t.Fatal(err)
	}
	if totpRows != 0 || rcRows != 0 || !totpEverBound || !totpPending {
		t.Fatalf("unexpected TOTP state after recovery: totp=%d rc=%d ever=%t pending=%t", totpRows, rcRows, totpEverBound, totpPending)
	}

	// Verify chain statuses through inspect HTTP endpoint: tokenA=active, tokenB=reverted, tokenC=invalidated.
	for _, tc := range []struct {
		name  string
		token string
		want  string
	}{
		{"upstream A preserved", tokenA, "active"},
		{"restored B reverted", tokenB, "reverted"},
		{"downstream C invalidated", tokenC, "invalidated"},
	} {
		res := callHTTP(http.MethodPost, "/pub/email/recovery/inspect", auth.EmailRecoveryInspectInput{Token: tc.token}, "")
		var st auth.EmailRecoveryInspectResult
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &st) != nil || st.Status != tc.want {
			t.Fatalf("%s: status=%d got=%+v want=%s", tc.name, res.Code, st, tc.want)
		}
	}

	// Downstream tokenC must be rejected on confirm.
	pubCh2 := callHTTP(http.MethodPost, "/pub/challenge", auth.ChallengeInput{Purpose: "email_recovery"}, "")
	var recCh2 auth.CredentialChallenge
	if pubCh2.Code != http.StatusOK || json.Unmarshal(pubCh2.Body.Bytes(), &recCh2) != nil {
		t.Fatalf("second recovery challenge failed: %d %s", pubCh2.Code, pubCh2.Body.String())
	}
	invalidConfirmJWE := encryptTestRecoveryJWE(t, &recCh2, "email-recovery+jwe", auth.EmailRecoveryConfirmInput{
		ChallengeID: recCh2.ChallengeID,
		Token:       tokenC,
		NewPassword: "AnotherPass789!",
	})
	if res := callHTTP(http.MethodPost, "/pub/email/recovery/confirm", invalidConfirmJWE, ""); res.Code != http.StatusConflict || !strings.Contains(res.Body.String(), "AUTH_EMAIL_RECOVERY_INVALID") {
		t.Fatalf("invalidated downstream tokenC confirm = %d %s, want 409 AUTH_EMAIL_RECOVERY_INVALID", res.Code, res.Body.String())
	}

	// Verify recovery confirmation was audited with omitted payload.
	var auditCount int
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_audit_event
		WHERE kind = 2 AND module = 'auth' AND operation = 'confirm_email_recovery'
		  AND status = 200 AND user_id = 201 AND resource_id = '201'
		  AND request_params IS NULL AND response_params IS NULL`).Scan(&auditCount); err != nil || auditCount != 1 {
		t.Fatalf("expected 1 redacted confirm_email_recovery audit event, got %d (%v)", auditCount, err)
	}

	// Step 5: Re-login with recovered password and verify protective freeze blocks email change and unlink.
	recoveredSession := login("e2e_owner", recoveredPass)
	infoRes := callHTTP(http.MethodGet, "/info?f=metadata", nil, recoveredSession.AccessToken)
	if infoRes.Code != http.StatusOK {
		t.Fatalf("GET /info?f=metadata = %d: %s", infoRes.Code, infoRes.Body.String())
	}
	var infoOut struct {
		Metadata struct {
			SecurityFrozenUntil int64 `json:"security_frozen_until"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(infoRes.Body.Bytes(), &infoOut); err != nil || infoOut.Metadata.SecurityFrozenUntil != confirmed.FrozenUntil {
		t.Fatalf("metadata.security_frozen_until = %d, want %d (body=%s err=%v)", infoOut.Metadata.SecurityFrozenUntil, confirmed.FrozenUntil, infoRes.Body.String(), err)
	}

	if res := callHTTP(http.MethodPost, "/email/change/verify", map[string]any{}, recoveredSession.AccessToken); res.Code != http.StatusForbidden || !strings.Contains(res.Body.String(), "AUTH_EMAIL_CHANGE_FROZEN") {
		t.Fatalf("frozen /email/change/verify = %d %s, want 403 AUTH_EMAIL_CHANGE_FROZEN", res.Code, res.Body.String())
	}
	if res := callHTTP(http.MethodPost, "/email/unbind/request", map[string]string{"browser_uuid": browserUUID}, recoveredSession.AccessToken); res.Code != http.StatusForbidden || !strings.Contains(res.Body.String(), "AUTH_EMAIL_CHANGE_FROZEN") {
		t.Fatalf("frozen /email/unbind/request = %d %s, want 403 AUTH_EMAIL_CHANGE_FROZEN", res.Code, res.Body.String())
	}
	unbindChRes := callHTTP(http.MethodPost, "/challenge", auth.ChallengeInput{Purpose: "email_unbind"}, recoveredSession.AccessToken)
	var unbindCh auth.CredentialChallenge
	if unbindChRes.Code != http.StatusOK || json.Unmarshal(unbindChRes.Body.Bytes(), &unbindCh) != nil {
		t.Fatalf("email_unbind challenge = %d: %s", unbindChRes.Code, unbindChRes.Body.String())
	}
	unbindJWE := encryptTestRecoveryJWE(t, &unbindCh, "email-unbind+jwe", map[string]any{
		"challenge_id": unbindCh.ChallengeID,
		"password":     recoveredPass,
	})
	if res := callHTTP(http.MethodPost, "/email/unbind", unbindJWE, recoveredSession.AccessToken); res.Code != http.StatusForbidden || !strings.Contains(res.Body.String(), "AUTH_EMAIL_CHANGE_FROZEN") {
		t.Fatalf("frozen /email/unbind = %d %s, want 403 AUTH_EMAIL_CHANGE_FROZEN", res.Code, res.Body.String())
	}

	// Step 6: Circular email return (circ-a -> circ-b -> circ-a) invalidates intermediate recovery without creating a new one.
	t.Run("circular email return invalidates intermediate recovery", func(t *testing.T) {
		circSession := login("e2e_circular", initialPass)
		circSession, tokenCircA := changeEmailE2E(circSession.AccessToken, initialPass, "circ-a@example.test", "circ-b@example.test", true)
		_, _ = changeEmailE2E(circSession.AccessToken, initialPass, "circ-b@example.test", "circ-a@example.test", false)

		var totalRecs, activeRecs int
		if err := store.DB.QueryRow(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE status = 1)
			FROM t_auth_email_recovery WHERE user_id = 203`).Scan(&totalRecs, &activeRecs); err != nil {
			t.Fatal(err)
		}
		if totalRecs != 1 || activeRecs != 0 {
			t.Fatalf("circular return recovery counts: total=%d active=%d, want total=1 active=0", totalRecs, activeRecs)
		}
		res := callHTTP(http.MethodPost, "/pub/email/recovery/inspect", auth.EmailRecoveryInspectInput{Token: tokenCircA}, "")
		var st auth.EmailRecoveryInspectResult
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &st) != nil || st.Status != "invalidated" {
			t.Fatalf("circular return inspect = %d %+v, want invalidated", res.Code, st)
		}
	})
}
