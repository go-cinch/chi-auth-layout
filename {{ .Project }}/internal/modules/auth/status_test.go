package auth

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestPublicStatusSelectionDoesNotIssueChallenges(t *testing.T) {
	t.Parallel()
	m, _, store := newAuthTestModule(t)
	// A status read must not touch the challenge service, even above threshold.
	m.captcha.store = nil
	m.captcha.dictionary = nil
	for _, failures := range []int{0, 5} {
		dbtest.Exec(t, store, `UPDATE t_user_security SET password_fail_count=$1 WHERE user_id=3`, failures)
		result, err := m.PublicStatus(t.Context(), StatusQuery{Purpose: "login", Fields: report.Fields{"requirements"}, Identifier: "readonly"})
		if err != nil || result.Requirements == nil || *result.Requirements.CaptchaRequired != (failures == 5) || result.EmailCode != nil {
			t.Fatal(result, err)
		}
		raw, _ := json.Marshal(result)
		var fields map[string]any
		_ = json.Unmarshal(raw, &fields)
		if len(fields) != 3 {
			t.Fatalf("unselected results returned: %s", raw)
		}
	}
	attachTestEmail(t, m)
	retryAt := time.Now().Add(time.Minute).UnixMilli()
	keys := m.emailCodes.cooldownKeys(emailTestUUID, "192.0.2.1", "")
	dbtest.Exec(t, store, `INSERT INTO t_auth_email_cooldown (cooldown_key, retry_at) VALUES ($1, $2)`, keys[0], retryAt)
	dbtest.Exec(t, store, `
		INSERT INTO t_auth_email_challenge (verification_id, browser_uuid, purpose, identifier, recipient, user_id, credential_version, code_hash, expired_at)
		VALUES ('pending-id', $1, $2, 'unknown', '', NULL, 0, $3, $4)
	`, emailTestUUID, emailPurposeLogin, m.emailCodes.mac("pending-id", "123456"), retryAt+60000)
	result, err := m.PublicStatus(t.Context(), StatusQuery{Purpose: "login", Fields: report.Fields{"email_code"}, BrowserUUID: emailTestUUID, Identifier: "unknown", IP: "192.0.2.1"})
	if err != nil || result.Requirements != nil || result.EmailCode.RetryAt != retryAt || result.EmailCode.VerificationID != "pending-id" {
		t.Fatal(result, err)
	}
}

func TestStatusEnrollmentRestrictions(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, _ := newVerificationTest(t)
	q := StatusQuery{Purpose: "sensitive", Fields: report.Fields{"methods"}}
	if _, err := m.Status(t.Context(), q); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	value, err := m.Status(ctx, q)
	if err != nil || value.Methods == nil || value.Methods.TOTP || value.Methods.Email {
		t.Fatal(value, err)
	}
	secret, err := newTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	setUserTOTP(t, store, m, 3, secret, true, -1)
	identity.PasswordResetRequired = true
	ctx = verificationContextWithIdentity(t, ctx, identity)
	if _, err := m.Status(ctx, q); !errors.Is(err, authn.ErrPasswordResetRequired) {
		t.Fatal(err)
	}
	setUserTOTP(t, store, m, 3, "", false, -1)
	q = StatusQuery{Purpose: "totp_enrollment", Fields: report.Fields{"requirements"}}
	result, err := m.Status(ctx, q)
	if err != nil || !*result.Requirements.EnrollmentRequired || !*result.Requirements.PasswordRequired || result.Grant != nil {
		t.Fatal(result, err)
	}
}

func TestStatusUnlinkSelectedDependencies(t *testing.T) {
	t.Parallel()
	m, store, ctx, _, _ := newVerificationTest(t)
	m.verification.config.TOTPEnabled = false
	attachTestEmail(t, m)
	m.emailCodes.config.UnlinkURL = "https://example.test/unlink"
	setUserEmail(t, store, 3, "owner@example.test", true)
	q := StatusQuery{Purpose: "email_unbind", Fields: report.Fields{"methods"}}
	result, err := m.Status(ctx, q)
	if err != nil || result.EmailCode != nil || !result.Methods.Email || result.Methods.Fallback != "password" {
		t.Fatal(result, err)
	}
	// Once email is unbound, polling reports completed.
	setUserEmail(t, store, 3, "", false)
	q.Fields, q.BrowserUUID = report.Fields{"email_code"}, emailTestUUID
	result, err = m.Status(ctx, q)
	if err != nil || result.Methods != nil || !result.EmailCode.Completed {
		t.Fatal(result, err)
	}
	// With email bound + TOTP bound + active cooldown, both fields populate.
	m.verification.config.TOTPEnabled = true
	setUserEmail(t, store, 3, "owner@example.test", true)
	secret, err := newTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	setUserTOTP(t, store, m, 3, secret, true, -1)
	retryAt := time.Now().Add(time.Minute).UnixMilli()
	keys := m.emailCodes.cooldownKeys(emailTestUUID, "", "owner@example.test")
	dbtest.Exec(t, store, `INSERT INTO t_auth_email_cooldown (cooldown_key, retry_at) VALUES ($1, $2)`, keys[0], retryAt)
	q.Fields = report.Fields{"methods", "email_code"}
	result, err = m.Status(ctx, q)
	if err != nil || result.EmailCode.Completed || result.EmailCode.RetryAt != retryAt || !result.Methods.TOTP {
		t.Fatal(result, err)
	}
}

func TestStatusMethodsAndGrantAreIndependent(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	ctx := authenticatedContext(t, manager, m.sessions)
	q := StatusQuery{Purpose: "sensitive", Fields: report.Fields{"methods"}}
	result, err := m.Status(ctx, q)
	if err != nil || result.Methods.TOTP || result.Methods.Email || result.Grant != nil {
		t.Fatal(result, err)
	}
	attachTestEmail(t, m)
	setUserEmail(t, store, 3, "owner@example.test", true)
	result, err = m.Status(ctx, q)
	if err != nil || !result.Methods.Email || result.Methods.Address != "ow***@example.test" {
		t.Fatal(result, err)
	}
}

func TestInfoTOTPBindingDoesNotDependOnEnforcementOrRedis(t *testing.T) {
	t.Parallel()
	m, store, ctx, _, state := newVerificationTest(t)
	secret, err := newTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	setUserTOTP(t, store, m, 3, secret, true, -1)
	m.verification.config.TOTPEnabled = false
	state.fail = errors.New("redis offline")
	value, err := m.InfoSelected(ctx, "admin", report.Fields{"totp"})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(value)
	if string(raw) != `{"totp":{"bound":true}}` {
		t.Fatal(string(raw))
	}
}

func TestStatusErrorsAndBindingSelection(t *testing.T) {
	t.Parallel()
	m, manager, _ := newAuthTestModule(t)
	ctx := authenticatedContext(t, manager, m.sessions)
	q := StatusQuery{Purpose: "email_bind", Fields: report.Fields{"email_code"}, BrowserUUID: emailTestUUID, Identifier: "owner@example.test"}
	if _, err := m.Status(ctx, q); !errors.Is(err, ErrEmailUnavailable) {
		t.Fatal(err)
	}
	attachTestEmail(t, m)
	result, err := m.Status(ctx, q)
	if err != nil || result.EmailCode.VerificationID != "" || result.EmailCode.RetryAt != 0 || result.Methods != nil {
		t.Fatal(result, err)
	}
	for _, q := range []StatusQuery{
		{}, {Purpose: "login", Fields: report.Fields{"methods"}}, {Purpose: "email_bind", Fields: report.Fields{"email_code"}, BrowserUUID: "invalid"},
	} {
		if _, err := m.Status(ctx, q); err == nil {
			t.Fatal(q)
		}
		if _, err := m.PublicStatus(context.Background(), q); err == nil {
			t.Fatal(q)
		}
	}
}

func TestStatusGrantSelectionAndExpiry(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, state := newVerificationTest(t)
	secret, err := newTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	setUserTOTP(t, store, m, 3, secret, true, -1)
	state.fail = errors.New("redis unavailable")
	result, err := m.Status(ctx, StatusQuery{Purpose: "sensitive", Fields: report.Fields{"methods"}})
	if err != nil || !result.Methods.TOTP || result.Grant != nil {
		t.Fatal(result, err)
	}
	if _, err = m.Status(ctx, StatusQuery{Purpose: "sensitive", Fields: report.Fields{"grant"}}); err == nil {
		t.Fatal("grant read ignored Redis failure")
	}
	state.fail = nil
	proof, err := m.grantSensitive(ctx, identity, "")
	if err != nil {
		t.Fatal(err)
	}
	before := state.values["sensitive:"+identity.SessionID]
	result, err = m.Status(ctx, StatusQuery{Purpose: "sensitive", Fields: report.Fields{"grant"}})
	if err != nil || result.Methods != nil || result.Grant.ExpiredAt != proof.ExpiredAt || state.values["sensitive:"+identity.SessionID] != before {
		t.Fatal(result, err)
	}
	proof.VerifiedAt = time.Now().Add(-2 * time.Hour).UnixMilli()
	proof.ExpiredAt = proof.VerifiedAt + m.verification.config.SensitiveLifetime.Milliseconds()
	if err = m.verification.put(ctx, "sensitive:"+identity.SessionID, proof, time.Hour); err != nil {
		t.Fatal(err)
	}
	result, err = m.Status(ctx, StatusQuery{Purpose: "sensitive", Fields: report.Fields{"grant"}})
	if err != nil || result.Grant.ExpiredAt != 0 {
		t.Fatal(result, err)
	}
}

func TestStatusChallengePurposeGate(t *testing.T) {
	t.Parallel()
	m, _, ctx, _, _ := newVerificationTest(t)
	// Shared challenge issuance remains usable before mandatory enrollment.
	response := emailHTTP(t, m, ctx, "POST", "/challenge", map[string]string{"purpose": "totp_setup"})
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	for _, purpose := range []string{"password_reset", "password_change", "email_bind", "email_unbind"} {
		response = emailHTTP(t, m, ctx, "POST", "/challenge", map[string]string{"purpose": purpose})
		if response.Code != 403 {
			t.Fatal(purpose, response.Code, response.Body.String())
		}
	}
	response = emailHTTP(t, m, ctx, "POST", "/challenge", map[string]string{"purpose": "sensitive"})
	if response.Code != 200 {
		t.Fatal("enrollment must allow mailbox proof", response.Code)
	}
}

func TestPublicStatusAndExplicitCaptchaIssuance(t *testing.T) {
	t.Parallel()
	m, _, store := newAuthTestModule(t)
	dbtest.Exec(t, store, `UPDATE t_user_security SET password_fail_count=5 WHERE user_id=3`)
	response := emailHTTP(t, m, t.Context(), "POST", "/pub/captcha", map[string]string{"username": "readonly"})
	var result LoginVerificationResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != 200 || !result.CaptchaRequired || result.Captcha == nil {
		t.Fatal(response.Code, result, err)
	}
	response = emailHTTP(t, m, t.Context(), "POST", "/pub/captcha", map[string]string{"username": "readonly", "captcha_id": "old"})
	if response.Code != 400 {
		t.Fatal(response.Code)
	}
}

func TestOnboardingStatusOwnsSessionRequirements(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, _ := newVerificationTest(t)
	dbtest.Exec(t, store, `UPDATE t_user_security SET login_count=0, password_reset_by_admin=TRUE WHERE user_id=3`)
	identity.PasswordResetRequired = true
	ctx = verificationContextWithIdentity(t, ctx, identity)
	response := emailHTTP(t, m, ctx, "GET", "/status?purpose=onboarding&f=requirements", nil)
	var result StatusResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != 200 {
		t.Fatal(response.Code, err, response.Body.String())
	}
	if !*result.Requirements.PasswordResetRequired || !*result.Requirements.TOTPEnrollmentRequired || *result.Requirements.EmailBindingRequired {
		t.Fatal(result.Requirements)
	}
	for _, name := range []string{"X-Password-Reset-Required", "X-MFA-Enrollment-Required", "X-Verification-Required"} {
		if response.Header().Get(name) != "" {
			t.Fatal("status query returned obsolete restriction header", name)
		}
	}
	attachTestEmail(t, m)
	m.emailCodes.config.RequireBinding = true
	resultPtr, err := m.Status(ctx, StatusQuery{Purpose: "onboarding", Fields: report.Fields{"requirements"}})
	if err != nil || !*resultPtr.Requirements.EmailBindingRequired {
		t.Fatal(resultPtr, err)
	}
	if response := emailHTTP(t, m, ctx, "GET", "/pub/status?purpose=onboarding&f=requirements", nil); response.Code != 400 {
		t.Fatal("public endpoint exposed onboarding", response.Code)
	}
}

func TestLoginRecoveryStatusReadOnlyAndEmailEligibility(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, state := newVerificationTest(t)
	secret, err := newTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	setUserTOTP(t, store, m, 3, secret, true, -1)
	for _, test := range []struct {
		name, email string
		delivery    bool
	}{
		{"unbound", "", true}, {"bound", "owner@example.test", true}, {"delivery-disabled", "owner@example.test", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.delivery {
				attachTestEmail(t, m)
			} else {
				m.emailCodes = nil
			}
			setUserEmail(t, store, 3, test.email, test.email != "")
			pending, err := m.beginMFALogin(ctx, identity, false)
			if err != nil {
				t.Fatal(err)
			}
			key := loginTicketPrefix + pending.MFATicket
			before, ttl := state.values[key], state.ttls[key]
			q := StatusQuery{Purpose: "login_totp_recovery", Fields: report.Fields{"methods"}, MFATicket: pending.MFATicket}
			for range 2 {
				result, err := m.PublicStatus(ctx, q)
				wantEmail := test.delivery && test.email != ""
				if err != nil || result.Methods == nil || result.Methods.Email != wantEmail || !result.Methods.RecoveryCode || result.Methods.TOTP {
					t.Fatal(result, err)
				}
				if wantEmail && result.Methods.Address != "ow***@example.test" {
					t.Fatal(result.Methods)
				}
				if !wantEmail && result.Methods.Address != "" {
					t.Fatal("disclosed disabled mailbox")
				}
			}
			if state.values[key] != before || state.ttls[key] != ttl || len(state.attempts) != 0 {
				t.Fatal("status mutated ticket or attempt budget")
			}
		})
	}
}

func TestLoginRecoveryStatusRejectsStaleTicketsAndAccounts(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, state := newVerificationTest(t)
	q := StatusQuery{Purpose: "login_totp_recovery", Fields: report.Fields{"methods"}}
	if _, err := m.PublicStatus(ctx, q); !errors.Is(err, ErrVerificationInvalid) {
		t.Fatal(err)
	}
	pending, err := m.beginMFALogin(ctx, identity, false)
	if err != nil {
		t.Fatal(err)
	}
	q.MFATicket = pending.MFATicket
	// Unbound TOTP returns ErrVerificationUnavailable.
	if _, err := m.PublicStatus(ctx, q); !errors.Is(err, ErrVerificationUnavailable) {
		t.Fatal(err)
	}
	// Stale credential version returns ErrUnauthorized.
	dbtest.Exec(t, store, `UPDATE t_user_security SET credential_version=2 WHERE user_id=3`)
	if _, err := m.PublicStatus(ctx, q); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	key := loginTicketPrefix + q.MFATicket
	if err := m.verification.put(ctx, key, mfaPending{Identity: identity, ExpiredAt: time.Now().Add(-time.Second).UnixMilli()}, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := m.PublicStatus(ctx, q); !errors.Is(err, ErrVerificationInvalid) {
		t.Fatal(err)
	}
	delete(state.values, key)
	if _, err := m.PublicStatus(ctx, q); !errors.Is(err, ErrVerificationInvalid) {
		t.Fatal(err)
	}
}

func TestMailboxCooldownIsReadOnlyAndIncludesRecipient(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	ctx := authenticatedContext(t, manager, m.sessions)
	attachTestEmail(t, m)
	setUserEmail(t, store, 3, "owner@example.test", true)
	retryAt := time.Now().Add(time.Minute).UnixMilli()
	keys := m.emailCodes.cooldownKeys(emailTestUUID, "192.0.2.1", "owner@example.test")
	dbtest.Exec(t, store, `INSERT INTO t_auth_email_cooldown (cooldown_key, retry_at) VALUES ($1, $2)`, keys[len(keys)-1], retryAt)
	result, err := m.Status(ctx, StatusQuery{Purpose: "sensitive", Fields: report.Fields{"email_code"}, BrowserUUID: emailTestUUID, IP: "192.0.2.1"})
	if err != nil || result.EmailCode == nil || result.EmailCode.RetryAt != retryAt || result.EmailCode.VerificationID != "" || result.Methods != nil || result.Grant != nil {
		t.Fatal(result, err)
	}
}

func TestLoginRecoveryCooldownPreservesTicketAndAttempts(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, state := newVerificationTest(t)
	attachTestEmail(t, m)
	setUserEmail(t, store, 3, "owner@example.test", true)
	secret, err := newTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	setUserTOTP(t, store, m, 3, secret, true, -1)
	pending, err := m.beginMFALogin(ctx, identity, false)
	if err != nil {
		t.Fatal(err)
	}
	key := loginTicketPrefix + pending.MFATicket
	before, ttl := state.values[key], state.ttls[key]
	retryAt := time.Now().Add(time.Minute).UnixMilli()
	keys := m.emailCodes.cooldownKeys(emailTestUUID, "192.0.2.1", "owner@example.test")
	dbtest.Exec(t, store, `INSERT INTO t_auth_email_cooldown (cooldown_key, retry_at) VALUES ($1, $2)`, keys[0], retryAt)
	result, err := m.PublicStatus(ctx, StatusQuery{Purpose: "login_totp_recovery", Fields: report.Fields{"email_code"}, BrowserUUID: emailTestUUID, IP: "192.0.2.1", MFATicket: pending.MFATicket})
	if err != nil || result.Methods != nil || result.EmailCode == nil || result.EmailCode.RetryAt != retryAt || result.EmailCode.VerificationID != "" {
		t.Fatal(result, err)
	}
	if state.values[key] != before || state.ttls[key] != ttl || len(state.attempts) != 0 {
		t.Fatal("cooldown query changed ticket or attempts")
	}
}

func TestEmptyEmailFormsReadOnlyBrowserIPCooldown(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	ctx := authenticatedContext(t, manager, m.sessions)
	attachTestEmail(t, m)
	retryAt := time.Now().Add(time.Minute).UnixMilli()
	keys := m.emailCodes.cooldownKeys(emailTestUUID, "192.0.2.1", "")
	dbtest.Exec(t, store, `INSERT INTO t_auth_email_cooldown (cooldown_key, retry_at) VALUES ($1, $2)`, keys[0], retryAt)
	for _, purpose := range []string{"login", "email_bind"} {
		q := StatusQuery{Purpose: purpose, Fields: report.Fields{"email_code"}, BrowserUUID: emailTestUUID, IP: "192.0.2.1"}
		var result *StatusResult
		var err error
		if purpose == "login" {
			result, err = m.PublicStatus(ctx, q)
		} else {
			result, err = m.Status(ctx, q)
		}
		if err != nil || result.EmailCode.RetryAt != retryAt || result.EmailCode.VerificationID != "" {
			t.Fatal(result, err)
		}
	}
}
