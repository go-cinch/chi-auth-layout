package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func encryptTestEmailChangeJWE(t *testing.T, challenge *CredentialChallenge, typ string, payload any) EncryptedLoginInput {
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
	encrypter, err := jose.NewEncrypter(jose.A256GCM, jose.Recipient{Algorithm: jose.RSA_OAEP_256, Key: jwk.Key, KeyID: challenge.KeyID}, opts)
	if err != nil {
		t.Fatal(err)
	}
	object, err := encrypter.Encrypt(raw)
	if err != nil {
		t.Fatal(err)
	}
	compact, err := object.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return EncryptedLoginInput{ChallengeID: challenge.ChallengeID, Credential: compact}
}

func TestEmailChangeStatusMethodsGrantAndCode(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	attachTestEmail(t, m)
	setUserEmail(t, store, 3, "eric.chen@example.com", true)
	ctx := authenticatedContext(t, manager, m.sessions)

	// Unbound TOTP -> fallback=password, masked address, empty grant, browser cooldown
	res := emailHTTP(t, m, ctx, http.MethodGet, "/status?purpose=email_change&f=methods,grant,email_code&browser_uuid="+emailTestUUID, nil)
	if res.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
	var out StatusResult
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Purpose != "email_change" || out.Methods == nil || !out.Methods.Email || out.Methods.TOTP || out.Methods.Fallback != "password" || out.Methods.Address != "er***@example.com" {
		t.Fatalf("unexpected methods: %#v", out.Methods)
	}
	if out.Grant == nil || out.Grant.ExpiredAt != 0 || out.EmailCode == nil {
		t.Fatalf("unexpected grant/email_code: %#v %#v", out.Grant, out.EmailCode)
	}

	// Invalid email query rejected with 400
	bad := emailHTTP(t, m, ctx, http.MethodGet, "/status?purpose=email_change&f=email_code&browser_uuid="+emailTestUUID+"&email=not-an-email", nil)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid email status = %d", bad.Code)
	}

	// Valid email query restores pending email_change ticket
	sent, err := m.emailCodes.Send(t.Context(), emailTestUUID, "192.0.2.1", "email_change", "new@example.com", "new@example.com", 3, 1)
	if err != nil {
		t.Fatal(err)
	}
	res = emailHTTP(t, m, ctx, http.MethodGet, "/status?purpose=email_change&f=email_code&browser_uuid="+emailTestUUID+"&email=new@example.com", nil)
	if res.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
	out = StatusResult{}
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil || out.EmailCode.VerificationID != sent.VerificationID {
		t.Fatalf("restored status=%#v want=%s err=%v", out.EmailCode, sent.VerificationID, err)
	}
}

func TestEmailChangePasswordFallbackFullFlow(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	attachTestEmail(t, m)
	setUserEmail(t, store, 3, "old@example.com", true)
	setUserEmail(t, store, 4, "taken@example.com", true)
	dbtest.Exec(t, store, `UPDATE t_user_security SET password_hash=$1 WHERE user_id=3`, passwordHash(t, "CurrentPass123!"))
	ctx := authenticatedContext(t, manager, m.sessions)

	// 1. Empty body without grant -> 403 AUTH_STEP_UP_REQUIRED + X-Verification-Required
	noGrant := emailHTTP(t, m, ctx, http.MethodPost, "/email/change/verify", map[string]any{})
	if noGrant.Code != http.StatusForbidden || noGrant.Header().Get("X-Verification-Required") != "true" {
		t.Fatalf("expected 403 step-up required, got %d header=%q body=%s", noGrant.Code, noGrant.Header().Get("X-Verification-Required"), noGrant.Body.String())
	}

	// 2. Wrong password fails with 400 AUTH_INCORRECT_PASSWORD
	chRes := emailHTTP(t, m, ctx, http.MethodPost, "/challenge", ChallengeInput{Purpose: "email_change_verify"})
	if chRes.Code != http.StatusOK {
		t.Fatalf("challenge status=%d body=%s", chRes.Code, chRes.Body.String())
	}
	var ch CredentialChallenge
	if err := json.Unmarshal(chRes.Body.Bytes(), &ch); err != nil {
		t.Fatal(err)
	}
	wrongJWE := encryptTestEmailChangeJWE(t, &ch, emailChangeVerifyCredentialType, map[string]any{
		"challenge_id": ch.ChallengeID,
		"password":     "WrongPass!",
	})
	wrongRes := emailHTTP(t, m, ctx, http.MethodPost, "/email/change/verify", wrongJWE)
	if wrongRes.Code != http.StatusBadRequest || !strings.Contains(wrongRes.Body.String(), "AUTH_INCORRECT_PASSWORD") {
		t.Fatalf("expected 400 incorrect password, got %d body=%s", wrongRes.Code, wrongRes.Body.String())
	}

	// 3. Correct password -> 200 change_token and clears passwordGuard failures immediately
	chRes = emailHTTP(t, m, ctx, http.MethodPost, "/challenge", ChallengeInput{Purpose: "email_change_verify"})
	if chRes.Code != http.StatusOK {
		t.Fatalf("challenge status=%d", chRes.Code)
	}
	if err := json.Unmarshal(chRes.Body.Bytes(), &ch); err != nil {
		t.Fatal(err)
	}
	okJWE := encryptTestEmailChangeJWE(t, &ch, emailChangeVerifyCredentialType, map[string]any{
		"challenge_id": ch.ChallengeID,
		"password":     "CurrentPass123!",
	})
	verifyRes := emailHTTP(t, m, ctx, http.MethodPost, "/email/change/verify", okJWE)
	if verifyRes.Code != http.StatusOK {
		t.Fatalf("verify status=%d body=%s", verifyRes.Code, verifyRes.Body.String())
	}
	identity, _ := authn.FromContext(ctx)
	if failures, err := m.passwordGuard.FailureCount(ctx, identity.UserID); err != nil || failures != 0 {
		t.Fatalf("expected passwordGuard failures cleared after verify, got %d err=%v", failures, err)
	}
	var verified EmailChangeVerifyResult
	if err := json.Unmarshal(verifyRes.Body.Bytes(), &verified); err != nil || verified.ChangeToken == "" || verified.ExpiredAt <= time.Now().UnixMilli() {
		t.Fatalf("unexpected verify result: %#v err=%v", verified, err)
	}

	// 4. Send code: same email rejected with 400 AUTH_EMAIL_SAME
	sameRes := emailHTTP(t, m, ctx, http.MethodPost, "/email/change/code", EmailChangeCodeInput{
		ChangeToken: verified.ChangeToken, BrowserUUID: emailTestUUID, Email: "old@example.com",
	})
	if sameRes.Code != http.StatusBadRequest || !strings.Contains(sameRes.Body.String(), "AUTH_EMAIL_SAME") {
		t.Fatalf("expected 400 same email, got %d body=%s", sameRes.Code, sameRes.Body.String())
	}

	// 5. Send code: occupied email rejected with 409 AUTH_EMAIL_OCCUPIED
	occRes := emailHTTP(t, m, ctx, http.MethodPost, "/email/change/code", EmailChangeCodeInput{
		ChangeToken: verified.ChangeToken, BrowserUUID: emailTestUUID, Email: "taken@example.com",
	})
	if occRes.Code != http.StatusConflict || !strings.Contains(occRes.Body.String(), "AUTH_EMAIL_OCCUPIED") {
		t.Fatalf("expected 409 occupied, got %d body=%s", occRes.Code, occRes.Body.String())
	}

	// 6. Send code: valid new email -> 200 EmailCodeStatus
	sendRes := emailHTTP(t, m, ctx, http.MethodPost, "/email/change/code", EmailChangeCodeInput{
		ChangeToken: verified.ChangeToken, BrowserUUID: emailTestUUID, Email: "new@example.com",
	})
	if sendRes.Code != http.StatusOK {
		t.Fatalf("send code status=%d body=%s", sendRes.Code, sendRes.Body.String())
	}
	var codeStatus EmailCodeStatus
	if err := json.Unmarshal(sendRes.Body.Bytes(), &codeStatus); err != nil || codeStatus.VerificationID == "" {
		t.Fatalf("unexpected code status: %#v err=%v", codeStatus, err)
	}
	dbtest.Exec(t, store, `UPDATE t_auth_email_outbox SET status=$1 WHERE ticket_id=$2`, emailOutboxStatusDelivered, codeStatus.VerificationID)
	realCode := m.emailCodes.verificationCode(codeStatus.VerificationID)

	// 7. Confirm change: wrong code -> 400 AUTH_EMAIL_CODE_INVALID; right code -> 200 LoginResult + version rotation
	for _, code := range []string{"000000", realCode} {
		chRes = emailHTTP(t, m, ctx, http.MethodPost, "/challenge", ChallengeInput{Purpose: "email_change"})
		if chRes.Code != http.StatusOK {
			t.Fatalf("email_change challenge status=%d", chRes.Code)
		}
		if err := json.Unmarshal(chRes.Body.Bytes(), &ch); err != nil {
			t.Fatal(err)
		}
		changeJWE := encryptTestEmailChangeJWE(t, &ch, emailChangeCredentialType, EmailChangeInput{
			ChallengeID:      ch.ChallengeID,
			ChangeToken:      verified.ChangeToken,
			Email:            "new@example.com",
			BrowserUUID:      emailTestUUID,
			VerificationID:   codeStatus.VerificationID,
			VerificationCode: code,
		})
		changeRes := emailHTTP(t, m, ctx, http.MethodPost, "/email/change", changeJWE)
		if code == "000000" {
			if changeRes.Code != http.StatusBadRequest || !strings.Contains(changeRes.Body.String(), "AUTH_EMAIL_CODE_INVALID") {
				t.Fatalf("expected 400 code invalid, got %d body=%s", changeRes.Code, changeRes.Body.String())
			}
		} else {
			if changeRes.Code != http.StatusOK {
				t.Fatalf("expected 200 change success, got %d body=%s", changeRes.Code, changeRes.Body.String())
			}
			var loginRes LoginResult
			if err := json.Unmarshal(changeRes.Body.Bytes(), &loginRes); err != nil || loginRes.AccessToken == "" {
				t.Fatalf("missing replacement session: %s", changeRes.Body.String())
			}
			parsed, err := manager.Parse(loginRes.AccessToken)
			if err != nil || parsed.CredentialVersion != 2 {
				t.Fatalf("expected rotated credential_version=2, got %#v err=%v", parsed, err)
			}
			if replay := emailHTTP(t, m, ctx, http.MethodPost, "/email/change", changeJWE); replay.Code != http.StatusBadRequest {
				t.Fatalf("JWE replay accepted: %d", replay.Code)
			}
		}
	}

	// 8. Reusing consumed change_token must fail with 409 AUTH_EMAIL_CHANGE_TOKEN_INVALID
	staleRes := emailHTTP(t, m, ctx, http.MethodPost, "/email/change/code", EmailChangeCodeInput{
		ChangeToken: verified.ChangeToken, BrowserUUID: emailTestUUID, Email: "another@example.com",
	})
	if staleRes.Code != http.StatusConflict || !strings.Contains(staleRes.Body.String(), "AUTH_EMAIL_CHANGE_TOKEN_INVALID") {
		t.Fatalf("expected 409 stale token, got %d body=%s", staleRes.Code, staleRes.Body.String())
	}
}

func TestEmailChangeGuardsAndErrors(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	attachTestEmail(t, m)
	ctx := authenticatedContext(t, manager, m.sessions)

	// Unauthenticated requests return 401
	for _, path := range []string{"/email/change/verify", "/email/change/code", "/email/change"} {
		if got := emailHTTP(t, m, context.Background(), http.MethodPost, path, map[string]any{}).Code; got != http.StatusUnauthorized {
			t.Fatalf("%s unauthenticated = %d", path, got)
		}
	}

	// Unbound user cannot start email change -> 409 AUTH_EMAIL_NOT_BOUND
	unbound := emailHTTP(t, m, ctx, http.MethodPost, "/email/change/verify", map[string]any{})
	if unbound.Code != http.StatusConflict || !strings.Contains(unbound.Body.String(), "AUTH_EMAIL_NOT_BOUND") {
		t.Fatalf("expected 409 not bound, got %d body=%s", unbound.Code, unbound.Body.String())
	}

	// Multiple simultaneous proof types rejected with 400
	setUserEmail(t, store, 3, "old@example.com", true)
	req := httptest.NewRequest(http.MethodPost, "/email/change/verify", strings.NewReader(`{"challenge_id":"a","credential":"b"}`)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(authn.TOTPCodeHeader, "123456")
	rec := httptest.NewRecorder()
	m.HTTP().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("mixed proofs status = %d", rec.Code)
	}
}

func TestEmailChangeTOTPAndGrantVerification(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, _ := newVerificationTest(t)
	attachTestEmail(t, m)
	setUserEmail(t, store, 3, "old@example.com", true)
	secret, err := newTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	setUserTOTP(t, store, m, 3, secret, true, -1)

	// TOTP-bound account cannot use password fallback -> 403 AUTH_EMAIL_CHANGE_PASSWORD_DISALLOWED
	disallowed := emailHTTP(t, m, ctx, http.MethodPost, "/email/change/verify", EmailChangeVerifyInput{
		ChallengeID: "cid", Credential: "cred",
	})
	if disallowed.Code != http.StatusForbidden || !strings.Contains(disallowed.Body.String(), "AUTH_EMAIL_CHANGE_PASSWORD_DISALLOWED") {
		t.Fatalf("expected 403 password disallowed, got %d body=%s", disallowed.Code, disallowed.Body.String())
	}

	// Active sensitive grant allows reusing grant directly with {}
	if _, err := m.grantSensitive(ctx, identity, ""); err != nil {
		t.Fatal(err)
	}
	grantRes := emailHTTP(t, m, ctx, http.MethodPost, "/email/change/verify", map[string]any{})
	if grantRes.Code != http.StatusOK {
		t.Fatalf("expected 200 grant reuse, got %d body=%s", grantRes.Code, grantRes.Body.String())
	}
	var out EmailChangeVerifyResult
	if err := json.Unmarshal(grantRes.Body.Bytes(), &out); err != nil || out.ChangeToken == "" {
		t.Fatalf("unexpected grant verify result: %#v err=%v", out, err)
	}

	// Status returns methods.totp=true, fallback=totp, and active grant
	statusRes := emailHTTP(t, m, ctx, http.MethodGet, "/status?purpose=email_change&f=methods,grant", nil)
	if statusRes.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", statusRes.Code, statusRes.Body.String())
	}
	var st StatusResult
	if err := json.Unmarshal(statusRes.Body.Bytes(), &st); err != nil || st.Methods == nil || !st.Methods.TOTP || st.Methods.Fallback != "totp" || st.Grant == nil || st.Grant.ExpiredAt <= 0 {
		t.Fatalf("unexpected totp+grant status: %#v err=%v", st, err)
	}
}

func TestEmailChangeMemoryTicketReplacementAndCapacity(t *testing.T) {
	m, _, _ := newAuthTestModule(t)
	attachTestEmail(t, m)

	prevCap := emailChangeTicketMemoryCapacity
	emailChangeTicketMemoryCapacity = 2
	t.Cleanup(func() { emailChangeTicketMemoryCapacity = prevCap })

	now := time.Now().UnixMilli()
	id1 := authn.Identity{UserID: 1, SessionID: "s1", CredentialVersion: 1}
	id2 := authn.Identity{UserID: 2, SessionID: "s2", CredentialVersion: 1}
	id3 := authn.Identity{UserID: 3, SessionID: "s3", CredentialVersion: 1}

	tok1a, _ := randomSessionValue()
	tok1b, _ := randomSessionValue()
	tok2, _ := randomSessionValue()
	tok3, _ := randomSessionValue()

	if err := m.putEmailChangeTicket(t.Context(), tok1a, emailChangeTicket{UserID: 1, SessionID: "s1", CredentialVersion: 1, ExpiredAt: now + 60_000}); err != nil {
		t.Fatal(err)
	}
	if err := m.putEmailChangeTicket(t.Context(), tok1b, emailChangeTicket{UserID: 1, SessionID: "s1", CredentialVersion: 1, ExpiredAt: now + 60_000}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.getEmailChangeTicket(t.Context(), tok1a, id1); !errors.Is(err, ErrEmailChangeTokenInvalid) {
		t.Fatalf("replaced token should be invalid, got %v", err)
	}
	if _, err := m.getEmailChangeTicket(t.Context(), tok1b, id1); err != nil {
		t.Fatalf("replacement token should be valid, got %v", err)
	}

	if err := m.putEmailChangeTicket(t.Context(), tok2, emailChangeTicket{UserID: 2, SessionID: "s2", CredentialVersion: 1, ExpiredAt: now + 60_000}); err != nil {
		t.Fatal(err)
	}
	if err := m.putEmailChangeTicket(t.Context(), tok3, emailChangeTicket{UserID: 3, SessionID: "s3", CredentialVersion: 1, ExpiredAt: now + 60_000}); !errors.Is(err, ErrEmailUnavailable) {
		t.Fatalf("over capacity = %v, want ErrEmailUnavailable", err)
	}

	m.emailChangeMu.Lock()
	m.emailChangeTickets[m.emailChangeTicketKey(tok2)] = emailChangeTicket{UserID: 2, SessionID: "s2", CredentialVersion: 1, ExpiredAt: now - 1}
	m.emailChangeMu.Unlock()
	if err := m.putEmailChangeTicket(t.Context(), tok3, emailChangeTicket{UserID: 3, SessionID: "s3", CredentialVersion: 1, ExpiredAt: now + 60_000}); err != nil {
		t.Fatalf("expired entry blocked capacity: %v", err)
	}
	if _, err := m.getEmailChangeTicket(t.Context(), tok2, id2); !errors.Is(err, ErrEmailChangeTokenInvalid) {
		t.Fatalf("expired token should be invalid, got %v", err)
	}
	if _, err := m.getEmailChangeTicket(t.Context(), tok3, id3); err != nil {
		t.Fatalf("new token after purge should be valid, got %v", err)
	}
}

func TestEmailChangeFrozenEnforcedWithoutRecoveryConfig(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	sender := attachTestEmail(t, m)
	sender.disabled = true
	setUserEmail(t, store, 3, "old@example.com", true)
	dbtest.Exec(t, store, `UPDATE t_user_security SET frozen_until=$1 WHERE user_id=3`, time.Now().Add(time.Hour).UnixMilli())
	ctx := authenticatedContext(t, manager, m.sessions)
	identity, _ := authn.FromContext(ctx)

	res := emailHTTP(t, m, ctx, http.MethodPost, "/email/change/verify", map[string]any{})
	if res.Code != http.StatusForbidden || !strings.Contains(res.Body.String(), "AUTH_EMAIL_CHANGE_FROZEN") {
		t.Fatalf("verify frozen = %d %s", res.Code, res.Body.String())
	}

	token, err := randomSessionValue()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.putEmailChangeTicket(ctx, token, emailChangeTicket{
		UserID: identity.UserID, SessionID: identity.SessionID, CredentialVersion: identity.CredentialVersion,
		Method: "password", VerifiedAt: time.Now().UnixMilli(), ExpiredAt: time.Now().Add(time.Minute).UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}

	res = emailHTTP(t, m, ctx, http.MethodPost, "/email/change/code", EmailChangeCodeInput{
		ChangeToken: token, BrowserUUID: emailTestUUID, Email: "new@example.com",
	})
	if res.Code != http.StatusForbidden || !strings.Contains(res.Body.String(), "AUTH_EMAIL_CHANGE_FROZEN") {
		t.Fatalf("send code frozen = %d %s", res.Code, res.Body.String())
	}

	chRes := emailHTTP(t, m, ctx, http.MethodPost, "/challenge", ChallengeInput{Purpose: "email_change"})
	if chRes.Code != http.StatusOK {
		t.Fatalf("challenge status=%d", chRes.Code)
	}
	var ch CredentialChallenge
	if err := json.Unmarshal(chRes.Body.Bytes(), &ch); err != nil {
		t.Fatal(err)
	}
	changeJWE := encryptTestEmailChangeJWE(t, &ch, emailChangeCredentialType, EmailChangeInput{
		ChallengeID: ch.ChallengeID, ChangeToken: token, Email: "new@example.com",
		BrowserUUID: emailTestUUID, VerificationID: "vid", VerificationCode: "123456",
	})
	res = emailHTTP(t, m, ctx, http.MethodPost, "/email/change", changeJWE)
	if res.Code != http.StatusForbidden || !strings.Contains(res.Body.String(), "AUTH_EMAIL_CHANGE_FROZEN") {
		t.Fatalf("change frozen = %d %s", res.Code, res.Body.String())
	}
}

func TestEmailChangeVerifyPasswordGuard(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	attachTestEmail(t, m)
	setUserEmail(t, store, 3, "old@example.com", true)
	dbtest.Exec(t, store, `UPDATE t_user_security SET password_hash=$1 WHERE user_id=3`, passwordHash(t, "CurrentPass123!"))
	ctx := authenticatedContext(t, manager, m.sessions)

	issueVerifyJWE := func(password string) EncryptedLoginInput {
		t.Helper()
		chRes := emailHTTP(t, m, ctx, http.MethodPost, "/challenge", ChallengeInput{Purpose: "email_change_verify"})
		if chRes.Code != http.StatusOK {
			t.Fatalf("challenge status=%d body=%s", chRes.Code, chRes.Body.String())
		}
		var ch CredentialChallenge
		if err := json.Unmarshal(chRes.Body.Bytes(), &ch); err != nil {
			t.Fatal(err)
		}
		return encryptTestEmailChangeJWE(t, &ch, emailChangeVerifyCredentialType, map[string]any{
			"challenge_id": ch.ChallengeID,
			"password":     password,
		})
	}

	// 1. Persisted password_change_fail_count lock blocks VerifyEmailChange.
	dbtest.Exec(t, store, `UPDATE t_user_security SET password_change_fail_count=6 WHERE user_id=3`)
	lockedRes := emailHTTP(t, m, ctx, http.MethodPost, "/email/change/verify", issueVerifyJWE("CurrentPass123!"))
	if lockedRes.Code != http.StatusTooManyRequests || !strings.Contains(lockedRes.Body.String(), "AUTH_EMAIL_CHANGE_THROTTLED") {
		t.Fatalf("expected 429 when persisted password lock is active, got %d body=%s", lockedRes.Code, lockedRes.Body.String())
	}

	// 2. Reaching LockThreshold persists lock to t_user_security.
	dbtest.Exec(t, store, `UPDATE t_user_security SET password_change_fail_count=0 WHERE user_id=3`)
	identity, _ := authn.FromContext(ctx)
	for range m.passwordGuard.LockThreshold() - 1 {
		if _, err := m.passwordGuard.RecordFailure(ctx, identity.UserID); err != nil {
			t.Fatal(err)
		}
	}
	throttledRes := emailHTTP(t, m, ctx, http.MethodPost, "/email/change/verify", issueVerifyJWE("WrongPass!"))
	if throttledRes.Code != http.StatusTooManyRequests || !strings.Contains(throttledRes.Body.String(), "AUTH_EMAIL_CHANGE_THROTTLED") {
		t.Fatalf("expected 429 and persisted lock at threshold, got %d body=%s", throttledRes.Code, throttledRes.Body.String())
	}
	var failCount int64
	if err := store.DB.QueryRow(t.Context(), `SELECT password_change_fail_count FROM t_user_security WHERE user_id=3`).Scan(&failCount); err != nil || failCount < m.passwordGuard.LockThreshold() {
		t.Fatalf("expected persisted lock count >= %d, got %d err=%v", m.passwordGuard.LockThreshold(), failCount, err)
	}

	// 2b. Already at threshold in memory also persists lock.
	dbtest.Exec(t, store, `UPDATE t_user_security SET password_change_fail_count=0 WHERE user_id=3`)
	for range m.passwordGuard.LockThreshold() {
		if _, err := m.passwordGuard.RecordFailure(ctx, identity.UserID); err != nil {
			t.Fatal(err)
		}
	}
	alreadyThrottledRes := emailHTTP(t, m, ctx, http.MethodPost, "/email/change/verify", issueVerifyJWE("CurrentPass123!"))
	if alreadyThrottledRes.Code != http.StatusTooManyRequests || !strings.Contains(alreadyThrottledRes.Body.String(), "AUTH_EMAIL_CHANGE_THROTTLED") {
		t.Fatalf("expected 429 when already at lock threshold, got %d body=%s", alreadyThrottledRes.Code, alreadyThrottledRes.Body.String())
	}

	// 3. Nil passwordGuard does not panic on wrong or valid password.
	dbtest.Exec(t, store, `UPDATE t_user_security SET password_change_fail_count=0 WHERE user_id=3`)
	m.passwordGuard = nil
	wrongNilRes := emailHTTP(t, m, ctx, http.MethodPost, "/email/change/verify", issueVerifyJWE("WrongPass!"))
	if wrongNilRes.Code != http.StatusBadRequest || !strings.Contains(wrongNilRes.Body.String(), "AUTH_INCORRECT_PASSWORD") {
		t.Fatalf("expected 400 incorrect password with nil guard, got %d body=%s", wrongNilRes.Code, wrongNilRes.Body.String())
	}
	okNilRes := emailHTTP(t, m, ctx, http.MethodPost, "/email/change/verify", issueVerifyJWE("CurrentPass123!"))
	if okNilRes.Code != http.StatusOK {
		t.Fatalf("expected 200 verify with nil guard, got %d body=%s", okNilRes.Code, okNilRes.Body.String())
	}
}
