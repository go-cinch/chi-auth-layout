package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestUnlinkProofUsesAccountHistory(t *testing.T) {
	t.Parallel()
	const address = "owner@example.test"
	m, store, ctx, identity, _ := newVerificationTest(t)
	dbtest.Exec(t, store, `UPDATE t_user_security SET password_hash=$1 WHERE user_id=3`, passwordHash(t, "pw"))

	for _, tc := range []struct {
		name, address, password, code string
		totpBound, everBound          bool
		want                          error
	}{
		{"already unbound", "", "pw", "", false, false, ErrUnlinkInvalid},
		{"factor required", address, "pw", "", true, true, ErrVerificationInvalid},
		{"previous factor", address, "pw", "", false, true, ErrUnlinkFactor},
		{"password required", address, "", "123456", false, false, ErrIncorrectPassword},
		{"wrong password", address, "wrong", "", false, false, ErrIncorrectPassword},
		{"correct password", address, "pw", "", false, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setUserEmail(t, store, 3, tc.address, tc.address != "")
			if tc.totpBound {
				secret, err := newTOTPSecret()
				if err != nil {
					t.Fatal(err)
				}
				setUserTOTP(t, store, m, 3, secret, true, -1)
			} else {
				setUserTOTP(t, store, m, 3, "", false, -1)
			}
			dbtest.Exec(t, store, `UPDATE t_user_security SET totp_ever_bound=$1, password_change_fail_count=0 WHERE user_id=3`, tc.everBound)
			_ = m.passwordGuard.Clear(ctx, 3)

			err := m.verifyUnlinkProof(ctx, identity, EmailUnlinkProof{Password: tc.password, VerificationCode: tc.code})
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestUnlinkLinkStateAndNotification(t *testing.T) {
	t.Parallel()
	m, store, ctx, _, _ := newVerificationTest(t)
	attachTestEmail(t, m)
	for _, tc := range []struct {
		name                           string
		offset                         time.Duration
		version                        int64
		consumed, confirmed, delivered bool
		want                           error
	}{
		{"initial", time.Minute, 1, false, false, true, nil},
		{"replayed", time.Minute, 1, true, true, true, nil},
		{"superseded", time.Minute, 1, true, false, true, ErrUnlinkInvalid},
		{"expired", -time.Minute, 1, false, false, true, ErrUnlinkInvalid},
		{"credential changed", time.Minute, 2, false, false, true, ErrUnlinkInvalid},
		{"smtp pending", time.Minute, 1, false, false, false, ErrEmailUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setUserEmail(t, store, 3, "owner@example.test", true)
			dbtest.Exec(t, store, `UPDATE t_user_security SET credential_version=1, frozen_until=NULL WHERE user_id=3`)
			id, err := randomSessionValue()
			if err != nil {
				t.Fatal(err)
			}
			token := id + "." + m.emailCodes.digest("unlink-link", id)
			now := time.Now().UnixMilli()
			exp := now + tc.offset.Milliseconds()
			created := min(now-1000, exp-1000)
			var cid int64
			if err := store.DB.QueryRow(t.Context(), `
				INSERT INTO t_auth_email_challenge (created_at, verification_id, browser_uuid, purpose, identifier, recipient, user_id, credential_version, code_hash, consumed, unlink_confirmed, expired_at)
				VALUES ($1, $2, $3, $4, 'owner@example.test', 'owner@example.test', 3, $5, $6, $7, $8, $9)
				RETURNING id
			`, created, id, emailTestUUID, emailPurposeUnlink, tc.version, m.emailCodes.mac(id, "123456"), tc.consumed, tc.confirmed, exp).Scan(&cid); err != nil {
				t.Fatal(err)
			}
			outboxStatus := emailOutboxStatusPending
			if tc.delivered {
				outboxStatus = emailOutboxStatusDelivered
			}
			dbtest.Exec(t, store, `
				INSERT INTO t_auth_email_outbox (created_at, ticket_id, user_id, challenge_id, expired_at, credential_version, purpose, status, recipient, delivery_account, delivery_language, delivery_mac)
				VALUES ($1, $2, 3, $3, $4, $5, $6, $7, 'owner@example.test', 'readonly', 'en-US', $8)
			`, created, id, cid, exp, tc.version, emailPurposeUnlink, outboxStatus, m.emailCodes.mac(id, "123456"))

			r, err := m.confirmUnlinkToken(ctx, token)
			if !errors.Is(err, tc.want) || r.AlreadyConfirmed != tc.confirmed {
				t.Fatalf("r=%+v err=%v want=%v", r, err, tc.want)
			}
		})
	}
}

func TestUnlinkPublicAndCredentialBoundaries(t *testing.T) {
	t.Parallel()
	m, _, ctx, _, _ := newVerificationTest(t)
	attachTestEmail(t, m)
	for _, input := range []any{map[string]string{"token": "invalid"}, map[string]string{"password": "pw"}} {
		res := emailHTTP(t, m, ctx, http.MethodPost, "/pub/email/unbind", input)
		if res.Code < 400 || res.Code >= 500 {
			t.Fatal(res.Code)
		}
	}
	for _, path := range []string{"/email/unbind", "/email/unbind/request"} {
		if r := emailHTTP(t, m, t.Context(), http.MethodPost, path, map[string]string{}); r.Code != 401 {
			t.Fatal(path, r.Code)
		}
	}
	r := emailHTTP(t, m, ctx, http.MethodPost, "/email/unbind", map[string]string{"password": "pw"})
	if r.Code != 400 {
		t.Fatal(r.Code)
	}
	for _, bad := range []string{"http://example.test/unbind", "https://user@host.test/unbind", "/relative", "https://host.test/#token=x"} {
		if validUnlinkURL(bad) {
			t.Fatal(bad)
		}
	}
	for _, good := range []string{"http://127.0.0.1:3000/auth/unbind-email", "https://host.test/#/auth/unbind-email"} {
		if !validUnlinkURL(good) {
			t.Fatal(good)
		}
	}
}

func TestProfileUnlinkStatusAndRequest(t *testing.T) {
	t.Parallel()
	m, store, ctx, _, _ := newVerificationTest(t)
	sender := attachTestEmail(t, m)
	m.emailCodes.config.UnlinkURL = "https://pc.example.test/#/auth/unbind-email"
	const address = "owner@example.test"
	path := "/status?purpose=email_unbind&f=email_code,methods&browser_uuid=" + emailTestUUID

	secret, err := newTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	setUserTOTP(t, store, m, 3, secret, true, -1)
	setUserEmail(t, store, 3, address, true)
	req := EmailUnlinkRequest{BrowserUUID: emailTestUUID}

	sender.disabled = true
	if r := emailHTTP(t, m, ctx, "POST", "/email/unbind/request", req); r.Code != 503 {
		t.Fatal(r.Code)
	}
	sender.disabled = false
	if r := emailHTTP(t, m, ctx, "POST", "/email/unbind/request", map[string]string{"browser_uuid": emailTestUUID, "email": "other@example.test"}); r.Code != 400 {
		t.Fatal(r.Code)
	}

	r := emailHTTP(t, m, ctx, "POST", "/email/unbind/request", req)
	var issued EmailCodeStatus
	if err := json.Unmarshal(r.Body.Bytes(), &issued); err != nil || r.Code != 200 || !validSessionID(issued.VerificationID) {
		t.Fatal(err, r.Code, r.Body.String())
	}
	_, body, _, err := m.emailCodes.deliveryMessage(t.Context(), issued.VerificationID, emailAttempt{purpose: "unlink", account: "tester"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, "/#/auth/unbind-email#token="+issued.VerificationID+".") || strings.Contains(r.Body.String(), m.emailCodes.digest("unlink-link", issued.VerificationID)) {
		t.Fatal("incorrect link or exposed email proof")
	}

	r = emailHTTP(t, m, ctx, "GET", path, nil)
	var state StatusResult
	if err := json.Unmarshal(r.Body.Bytes(), &state); err != nil || r.Code != 200 || state.Methods == nil || !state.Methods.Email || state.Methods.Fallback != "verification" || state.EmailCode == nil || state.EmailCode.VerificationID != issued.VerificationID {
		t.Fatal(state, r.Code, err)
	}

	// Unbound user gets completed=true on status and 409 on request.
	setUserEmail(t, store, 3, "", false)
	r = emailHTTP(t, m, ctx, "GET", path, nil)
	state = StatusResult{}
	if err := json.Unmarshal(r.Body.Bytes(), &state); err != nil || r.Code != 200 || state.Methods == nil || state.Methods.Email || state.EmailCode == nil || !state.EmailCode.Completed || state.EmailCode.VerificationID != "" {
		t.Fatal(state, r.Code, err)
	}
	if r = emailHTTP(t, m, ctx, "POST", "/email/unbind/request", req); r.Code != 409 {
		t.Fatal(r.Code)
	}
}

func TestUnlinkTOTPHeaderTransport(t *testing.T) {
	t.Parallel()
	m, store, ctx, _, _ := newVerificationTest(t)
	const address = "owner@example.test"
	const path = "/email/unbind"
	body := map[string]string{}
	for _, tc := range []struct {
		name  string
		data  any
		codes []string
	}{
		{"missing code", body, nil},
		{"empty code", body, []string{""}},
		{"duplicate header", body, []string{"123456", "654321"}},
		{"malformed code", body, []string{"12345x"}},
		{"null body", nil, []string{"123456"}},
		{"caller-supplied address", map[string]string{"email": "other@example.test"}, []string{"123456"}},
		{"plaintext password", map[string]string{"password": "pw"}, nil},
		{"code in body", map[string]string{"verification_code": "123456"}, nil},
		{"mixed proofs", map[string]string{"credential": "unused", "challenge_id": "unused"}, []string{"123456"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if r := emailHTTP(t, m, ctx, "POST", path, tc.data, tc.codes...); r.Code != 400 {
				t.Fatal(r.Code)
			}
		})
	}
	secret, err := newTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	step := time.Now().Unix() / 30
	code, err := totpCode(secret, step)
	if err != nil {
		t.Fatal(err)
	}
	setUserTOTP(t, store, m, 3, secret, true, -1)
	setUserEmail(t, store, 3, address, true)
	if r := emailHTTP(t, m, ctx, "POST", path, body, code); r.Code != 200 {
		t.Fatal("initial TOTP unlink failed:", r.Code, r.Body.String())
	}
	// Replay same TOTP step after re-binding email must fail.
	setUserEmail(t, store, 3, address, true)
	if r := emailHTTP(t, m, ctx, "POST", path, body, code); r.Code != 400 {
		t.Fatal("replayed TOTP step accepted:", r.Code)
	}
}

func TestUnlinkPasswordChallengeTransport(t *testing.T) {
	t.Parallel()
	m, store, ctx, _, _ := newVerificationTest(t)
	attachTestEmail(t, m)
	const address = "owner@example.test"
	setUserEmail(t, store, 3, address, true)
	dbtest.Exec(t, store, `UPDATE t_user_security SET password_hash=$1 WHERE user_id=3`, passwordHash(t, "pw"))
	challenge, err := m.credentials.challenge(ctx, unlinkCredentialType, 3)
	if err != nil {
		t.Fatal(err)
	}
	payload := map[string]string{"challenge_id": challenge.ChallengeID, "verification_code": "123456"}
	send := func() int {
		input := encryptedEmailInput(t, m, challenge.ChallengeID, unlinkCredentialType, payload)
		return emailHTTP(t, m, ctx, "POST", "/email/unbind", input).Code
	}
	if status := send(); status != 400 {
		t.Fatalf("encrypted Verification code: %d", status)
	}
	delete(payload, "verification_code")
	payload["password"] = "pw"
	payload["email"] = "other@example.test"
	if status := send(); status != 400 {
		t.Fatalf("address in password credential: %d", status)
	}
	delete(payload, "email")
	if status := send(); status != 200 {
		t.Fatal(status)
	}
	if status := send(); status != 400 {
		t.Fatalf("reused password challenge: %d", status)
	}
}

func TestUnlinkFrozenEnforcedWithoutRecoveryConfig(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, _ := newVerificationTest(t)
	sender := attachTestEmail(t, m)
	sender.disabled = true
	m.emailCodes.config.UnlinkURL = "https://pc.example.test/auth/unbind-email"
	setUserEmail(t, store, 3, "owner@example.test", true)
	dbtest.Exec(t, store, `UPDATE t_user_security SET frozen_until=$1 WHERE user_id=3`, time.Now().Add(time.Hour).UnixMilli())

	if err := m.verifyUnlinkProof(ctx, identity, EmailUnlinkProof{Password: "pw"}); !errors.Is(err, ErrEmailChangeFrozen) {
		t.Fatalf("verifyUnlinkProof frozen err = %v", err)
	}

	sender.disabled = false
	r := emailHTTP(t, m, ctx, "POST", "/email/unbind/request", EmailUnlinkRequest{BrowserUUID: emailTestUUID})
	if r.Code != http.StatusForbidden || !strings.Contains(r.Body.String(), "AUTH_EMAIL_CHANGE_FROZEN") {
		t.Fatalf("requestUnlink frozen = %d %s", r.Code, r.Body.String())
	}

	sender.disabled = true
	id, err := randomSessionValue()
	if err != nil {
		t.Fatal(err)
	}
	token := id + "." + m.emailCodes.digest("unlink-link", id)
	now := time.Now().UnixMilli()
	var cid int64
	if err := store.DB.QueryRow(t.Context(), `
		INSERT INTO t_auth_email_challenge (created_at, verification_id, browser_uuid, purpose, identifier, recipient, user_id, credential_version, code_hash, expired_at)
		VALUES ($1, $2, $3, $4, 'owner@example.test', 'owner@example.test', 3, 1, $5, $6)
		RETURNING id
	`, now-1000, id, emailTestUUID, emailPurposeUnlink, m.emailCodes.mac(id, "123456"), now+60000).Scan(&cid); err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, store, `
		INSERT INTO t_auth_email_outbox (created_at, ticket_id, user_id, challenge_id, expired_at, credential_version, purpose, status, recipient, delivery_account, delivery_language, delivery_mac)
		VALUES ($1, $2, 3, $3, $4, 1, $5, $6, 'owner@example.test', 'readonly', 'en-US', $7)
	`, now-1000, id, cid, now+60000, emailPurposeUnlink, emailOutboxStatusDelivered, m.emailCodes.mac(id, "123456"))

	if _, err := m.confirmUnlinkToken(ctx, token); !errors.Is(err, ErrEmailChangeFrozen) {
		t.Fatalf("confirmUnlinkToken frozen err = %v", err)
	}
}

func TestInspectEmailUnlinkStatesAndHTTP(t *testing.T) {
	t.Parallel()
	m, _, store := newAuthTestModule(t)
	attachTestEmail(t, m)

	res, err := m.InspectEmailUnlink(t.Context(), "invalid-token")
	if err != nil || res.Status != "invalid" {
		t.Fatalf("malformed token = %#v, %v", res, err)
	}

	id, err := randomSessionValue()
	if err != nil {
		t.Fatal(err)
	}
	token := id + "." + m.emailCodes.digest("unlink-link", id)

	res, err = m.InspectEmailUnlink(t.Context(), token)
	if err != nil || res.Status != "invalid" {
		t.Fatalf("missing row = %#v, %v", res, err)
	}

	now := time.Now().UnixMilli()
	setUserEmail(t, store, 3, "alice@example.test", true)
	dbtest.Exec(t, store, `UPDATE t_user SET metadata='{"language":"zh-CN","ui_preferences":{"vben_pc":{"theme":{"mode":"light"}}}}'::jsonb WHERE id=3`)
	var cid int64
	if err := store.DB.QueryRow(t.Context(), `
		INSERT INTO t_auth_email_challenge (created_at, verification_id, browser_uuid, purpose, identifier, recipient, user_id, credential_version, code_hash, expired_at)
		VALUES ($1, $2, $3, $4, 'alice@example.test', 'alice@example.test', 3, 1, $5, $6)
		RETURNING id
	`, now-1000, id, emailTestUUID, emailPurposeUnlink, m.emailCodes.mac(id, "123456"), now+60000).Scan(&cid); err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, store, `
		INSERT INTO t_auth_email_outbox (created_at, ticket_id, user_id, challenge_id, expired_at, credential_version, purpose, status, recipient, delivery_account, delivery_language, delivery_mac)
		VALUES ($1, $2, 3, $3, $4, 1, $5, $6, 'alice@example.test', 'readonly', 'zh-CN', $7)
	`, now-1000, id, cid, now+60000, emailPurposeUnlink, emailOutboxStatusDelivered, m.emailCodes.mac(id, "123456"))

	// Active record via HTTP endpoint.
	httpRes := emailHTTP(t, m, t.Context(), http.MethodPost, "/pub/email/unbind/inspect?ui=vben_pc", EmailUnlinkConfirmation{Token: token})
	if httpRes.Code != http.StatusOK {
		t.Fatalf("inspect HTTP = %d %s", httpRes.Code, httpRes.Body.String())
	}
	var out EmailUnlinkInspectResult
	if err := json.Unmarshal(httpRes.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	themeMap, _ := out.UIPreferences["vben_pc"]["theme"].(map[string]any)
	if out.Status != "active" || out.Account != "readonly" || out.Email != "alice@example.test" || out.Language != "zh-CN" || themeMap["mode"] != "light" {
		t.Fatalf("unexpected active inspect = %#v", out)
	}

	// Undelivered record -> ErrEmailUnavailable.
	dbtest.Exec(t, store, `UPDATE t_auth_email_outbox SET status=$1 WHERE ticket_id=$2`, emailOutboxStatusPending, id)
	if _, err := m.InspectEmailUnlink(t.Context(), token); !errors.Is(err, ErrEmailUnavailable) {
		t.Fatalf("undelivered inspect err = %v", err)
	}
	dbtest.Exec(t, store, `UPDATE t_auth_email_outbox SET status=$1 WHERE ticket_id=$2`, emailOutboxStatusDelivered, id)

	// Already confirmed -> used, without leaking PII.
	dbtest.Exec(t, store, `UPDATE t_auth_email_challenge SET consumed=TRUE, unlink_confirmed=TRUE WHERE id=$1`, cid)
	res, err = m.InspectEmailUnlink(t.Context(), token, "vben_pc")
	if err != nil || res.Status != "used" || res.Account != "" || res.Email != "" || res.Language != "" || len(res.UIPreferences) != 0 {
		t.Fatalf("used inspect = %#v, %v", res, err)
	}

	// Expired record -> expired, without leaking PII.
	dbtest.Exec(t, store, `UPDATE t_auth_email_challenge SET consumed=FALSE, unlink_confirmed=FALSE, created_at=$1, expired_at=$2 WHERE id=$3`, now-5000, now-1000, cid)
	res, err = m.InspectEmailUnlink(t.Context(), token)
	if err != nil || res.Status != "expired" || res.Account != "" || res.Email != "" {
		t.Fatalf("expired inspect = %#v, %v", res, err)
	}

	// HTTP input validation: invalid ui query and invalid JSON body -> 400.
	if r := emailHTTP(t, m, t.Context(), http.MethodPost, "/pub/email/unbind/inspect?ui=unknown", EmailUnlinkConfirmation{Token: token}); r.Code != http.StatusBadRequest {
		t.Fatalf("bad ui query = %d", r.Code)
	}
	if r := emailHTTP(t, m, t.Context(), http.MethodPost, "/pub/email/unbind/inspect", "{"); r.Code != http.StatusBadRequest {
		t.Fatalf("bad body = %d", r.Code)
	}
}

func TestUnlinkPasswordGuardPersistenceAndNilSafety(t *testing.T) {
	t.Parallel()
	const address = "owner@example.test"
	m, store, ctx, identity, _ := newVerificationTest(t)
	dbtest.Exec(t, store, `UPDATE t_user_security SET password_hash=$1 WHERE user_id=3`, passwordHash(t, "pw"))

	t.Run("persisted lock blocks unlink even when counter is zero", func(t *testing.T) {
		setUserEmail(t, store, 3, address, true)
		dbtest.Exec(t, store, `UPDATE t_user_security SET password_change_fail_count=$1 WHERE user_id=3`, m.passwordGuard.LockThreshold())
		if err := m.verifyUnlinkProof(ctx, identity, EmailUnlinkProof{Password: "pw"}); !errors.Is(err, ErrUnlinkThrottled) {
			t.Fatalf("persisted lock err = %v, want ErrUnlinkThrottled", err)
		}
	})

	t.Run("reaching threshold persists lock outside rolled-back tx", func(t *testing.T) {
		setUserEmail(t, store, 3, address, true)
		dbtest.Exec(t, store, `UPDATE t_user_security SET password_change_fail_count=0 WHERE user_id=3`)
		_ = m.passwordGuard.Clear(ctx, identity.UserID)
		threshold := m.passwordGuard.LockThreshold()
		for range threshold - 1 {
			if _, err := m.passwordGuard.RecordFailure(ctx, identity.UserID); err != nil {
				t.Fatal(err)
			}
		}
		if err := m.verifyUnlinkProof(ctx, identity, EmailUnlinkProof{Password: "wrong"}); !errors.Is(err, ErrUnlinkThrottled) {
			t.Fatalf("threshold lock err = %v, want ErrUnlinkThrottled", err)
		}
		if count, err := m.passwordGuard.FailureCount(ctx, identity.UserID); err != nil || count != 0 {
			t.Fatalf("expected short-lived counter cleared after persisting lock, got %d err=%v", count, err)
		}
	})

	t.Run("successful unlink clears accumulated password failures", func(t *testing.T) {
		setUserEmail(t, store, 3, address, true)
		dbtest.Exec(t, store, `UPDATE t_user_security SET password_change_fail_count=0 WHERE user_id=3`)
		if _, err := m.passwordGuard.RecordFailure(ctx, identity.UserID); err != nil {
			t.Fatal(err)
		}
		if err := m.verifyUnlinkProof(ctx, identity, EmailUnlinkProof{Password: "pw"}); err != nil {
			t.Fatalf("valid password unlink err = %v", err)
		}
		if count, err := m.passwordGuard.FailureCount(ctx, identity.UserID); err != nil || count != 0 {
			t.Fatalf("expected password failures cleared after unlink, got %d err=%v", count, err)
		}
	})

	t.Run("nil passwordGuard does not panic", func(t *testing.T) {
		setUserEmail(t, store, 3, address, true)
		dbtest.Exec(t, store, `UPDATE t_user_security SET password_change_fail_count=0 WHERE user_id=3`)
		m.passwordGuard = nil
		if err := m.verifyUnlinkProof(ctx, identity, EmailUnlinkProof{Password: "wrong"}); !errors.Is(err, ErrIncorrectPassword) {
			t.Fatalf("nil guard wrong password err = %v, want ErrIncorrectPassword", err)
		}
		if err := m.verifyUnlinkProof(ctx, identity, EmailUnlinkProof{Password: "pw"}); err != nil {
			t.Fatalf("nil guard valid password err = %v", err)
		}
	})
}
