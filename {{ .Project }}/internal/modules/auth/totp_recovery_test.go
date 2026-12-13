package auth

import (
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

type recoveryFailureState struct {
	VerificationStateStore
	takeError  error
	grantError error
	resetError error
}

func (s recoveryFailureState) Take(ctx context.Context, key string) (string, error) {
	if strings.HasPrefix(key, loginTicketPrefix) && s.takeError != nil {
		return "", s.takeError
	}
	return s.VerificationStateStore.Take(ctx, key)
}

func (s recoveryFailureState) Put(ctx context.Context, key, value string, ttl time.Duration) error {
	if strings.HasPrefix(key, "enrollment-grant:") && s.grantError != nil {
		return s.grantError
	}
	return s.VerificationStateStore.Put(ctx, key, value, ttl)
}

func (s recoveryFailureState) ResetAttempts(ctx context.Context, key string) error {
	if s.resetError != nil {
		return s.resetError
	}
	return s.VerificationStateStore.ResetAttempts(ctx, key)
}

type recoverySessionFailure struct {
	SessionStore
	err error
}

func (s recoverySessionFailure) Create(context.Context, string, string, time.Time) error {
	return s.err
}

func TestRecoverTOTPLoginRestrictionsAndVersion(t *testing.T) {
	t.Parallel()
	for _, loginCount := range []int64{0, 4} {
		m, store, ctx, identity, state := newVerificationTest(t)
		secret, _ := newTOTPSecret()
		setUserTOTP(t, store, m, 3, secret, true, 0)
		setUserRecoveryCodes(t, store, 3, "recovery-code")
		dbtest.Exec(t, store, `UPDATE t_user_security SET login_count=$1 WHERE user_id=3`, loginCount)

		pending, err := m.beginMFALogin(ctx, identity, true)
		if err != nil {
			t.Fatal(err)
		}
		result, err := m.RecoverTOTPLogin(ctx, pending.MFATicket, "recovery-code")
		if err != nil {
			t.Fatal(err)
		}
		next, err := m.authenticator.Parse(result.AccessToken)
		if err != nil || next.Methods != (authn.Methods{Primary: identity.Methods.Primary}) || next.CredentialVersion != identity.CredentialVersion+1 || next.SessionID == identity.SessionID {
			t.Fatal("recovery did not replace credential version and session", err)
		}
		if state.attempts[verificationAttemptKey(identity)] != 0 || state.attempts[verificationAttemptKey(next)] != 0 || len(state.resetAttempts) != 1 {
			t.Fatal("successful recovery did not clear the old counter and start a zero new counter")
		}
		if err := m.verification.attempt(ctx, identity); err != nil {
			t.Fatal(err)
		}
		if state.attempts[verificationAttemptKey(next)] != 0 {
			t.Fatal("old credential request polluted recovered counter")
		}
		session, err := m.sessions.ReadRefresh(ctx, result.RefreshToken)
		if err != nil || !session.RememberMe {
			t.Fatal("recovery lost remember lifetime", err)
		}
		if allowed, err := m.canEnrollWithoutPassword(ctx, next); err != nil || !allowed {
			t.Fatal("password-verified recovery cannot enroll", err)
		}
		if _, err := m.verification.proof(ctx, next); !errors.Is(err, ErrStepUpRequired) {
			t.Fatal("recovery granted sensitive access", err)
		}
		if _, err := m.RecoverTOTPLogin(ctx, pending.MFATicket, "recovery-code"); !errors.Is(err, ErrVerificationInvalid) {
			t.Fatal("recovery ticket was reusable", err)
		}
	}
}

func TestRecoverTOTPLoginFailuresRollback(t *testing.T) {
	t.Parallel()
	failure := errors.New("storage unavailable")
	m, store, ctx, identity, state := newVerificationTest(t)
	memory := m.sessions.store.(*memorySessionStore)
	secret, _ := newTOTPSecret()

	for _, stage := range []string{"stale", "locked", "invalid_code", "ticket_take", "session", "grant"} {
		t.Run(stage, func(t *testing.T) {
			m.sessions.store = memory
			m.verification.state = state
			state.values = map[string]string{}
			state.attempts = map[string]int64{}
			state.resetAttempts = nil
			dbtest.Exec(t, store, `UPDATE t_user SET status=$1, lock_expired_at=NULL WHERE id=3`, userStatusActive)
			dbtest.Exec(t, store, `UPDATE t_user_security SET credential_version=1, login_count=0 WHERE user_id=3`)
			setUserTOTP(t, store, m, 3, secret, true, 0)
			setUserRecoveryCodes(t, store, 3, "recovery-code")

			pending, err := m.beginMFALogin(ctx, identity, false)
			if err != nil {
				t.Fatal(err)
			}
			code := "recovery-code"
			switch stage {
			case "stale":
				dbtest.Exec(t, store, `UPDATE t_user_security SET credential_version=2 WHERE user_id=3`)
			case "locked":
				dbtest.Exec(t, store, `UPDATE t_user SET status=$1, lock_expired_at=$2 WHERE id=3`, userStatusLocked, time.Now().Add(time.Hour).UnixMilli())
			case "invalid_code":
				code = "wrong-recovery-code"
			case "ticket_take":
				m.verification.state = recoveryFailureState{VerificationStateStore: state, takeError: failure}
			case "session":
				m.sessions.store = recoverySessionFailure{SessionStore: memory, err: failure}
			case "grant":
				m.verification.state = recoveryFailureState{VerificationStateStore: state, grantError: failure}
			}
			result, err := m.RecoverTOTPLogin(ctx, pending.MFATicket, code)
			if err == nil || result != nil {
				t.Fatal("failed recovery returned usable session")
			}
			if len(state.resetAttempts) != 0 || state.attempts[verificationAttemptKey(identity)] != 1 {
				t.Fatal("failed recovery reset or lost its counted attempt")
			}
			_, ticketRemains := state.values[loginTicketPrefix+pending.MFATicket]
			consumed := stage == "session" || stage == "grant"
			if ticketRemains == consumed {
				t.Fatal("failed recovery violated one-use ticket semantics")
			}
			for key := range state.values {
				if strings.HasPrefix(key, "enrollment-grant:") {
					t.Fatal("failed recovery left provisional enrollment grant")
				}
			}
		})
	}
}

func TestRecoverTOTPLoginTicketAndLimit(t *testing.T) {
	t.Parallel()
	m, _, ctx, identity, state := newVerificationTest(t)
	if _, err := m.RecoverTOTPLogin(ctx, "short", "recovery-code"); !errors.Is(err, ErrVerificationInvalid) {
		t.Fatal(err)
	}
	pending, err := m.beginMFALogin(ctx, identity, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"", strings.Repeat("x", 129)} {
		if _, err := m.RecoverTOTPLogin(ctx, pending.MFATicket, code); !errors.Is(err, ErrVerificationInvalid) {
			t.Fatal("invalid recovery shape accepted", err)
		}
	}
	state.attempts = map[string]int64{"3:1": 10}
	if _, err := m.RecoverTOTPLogin(ctx, pending.MFATicket, "recovery-code"); !errors.Is(err, ErrVerificationRateLimited) {
		t.Fatal("unlimited recovery attempts", err)
	}
	if len(state.resetAttempts) != 0 || state.attempts[verificationAttemptKey(identity)] != 11 {
		t.Fatal("blocked recovery cleared its limit")
	}
	m.verification.config.TOTPEnabled = false
	if _, err := m.RecoverTOTPLogin(ctx, pending.MFATicket, "recovery-code"); !errors.Is(err, ErrVerificationUnavailable) {
		t.Fatal("recovery enabled without Verification", err)
	}
}

func TestTOTPRecoveryHTTPUsesSeparateHeader(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, _ := newVerificationTest(t)
	secret, _ := newTOTPSecret()
	setUserTOTP(t, store, m, 3, secret, true, 0)
	setUserRecoveryCodes(t, store, 3, "recovery-code")
	dbtest.Exec(t, store, `UPDATE t_user_security SET login_count=0 WHERE user_id=3`)

	handler := totpTestHTTP(m)
	pending, err := m.beginMFALogin(ctx, identity, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ ticket, code, recovery string }{
		{"", "", "recovery-code"}, {pending.MFATicket, "123456", "recovery-code"},
	} {
		r := httptest.NewRequest("POST", "/pub/login", strings.NewReader(`{}`))
		if test.ticket != "" {
			r.Header.Set(authn.MFATicketHeader, test.ticket)
		}
		if test.code != "" {
			r.Header.Set(authn.TOTPCodeHeader, test.code)
		}
		r.Header.Set(authn.RecoveryCodeHeader, test.recovery)
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, r)
		if out.Code != 400 {
			t.Fatal("ambiguous recovery envelope accepted", out.Code)
		}
	}
	for _, body := range []string{"", "null", "invalid", `{"code":"value"}`, `{} {}`} {
		r := httptest.NewRequest("POST", "/pub/login", strings.NewReader(body))
		r.Header.Set(authn.MFATicketHeader, pending.MFATicket)
		r.Header.Set(authn.RecoveryCodeHeader, "recovery-code")
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, r)
		if out.Code != 400 {
			t.Fatal("nonempty or invalid continuation body accepted", out.Code)
		}
	}
	// A recovery code in the ordinary verification header is rejected without a write.
	r := httptest.NewRequest("POST", "/pub/login", strings.NewReader(`{}`))
	r.Header.Set(authn.MFATicketHeader, pending.MFATicket)
	r.Header.Set(authn.TOTPCodeHeader, "recovery-code")
	out := httptest.NewRecorder()
	handler.ServeHTTP(out, r)
	if out.Code != 400 {
		t.Fatal("recovery code passed as TOTP", out.Code)
	}
	// The same code and ticket can still start recovery through the explicit header.
	r = httptest.NewRequest("POST", "/pub/login", strings.NewReader(`{}`))
	r.Header.Set(authn.MFATicketHeader, pending.MFATicket)
	r.Header.Set(authn.RecoveryCodeHeader, "recovery-code")
	out = httptest.NewRecorder()
	handler.ServeHTTP(out, r)
	if out.Code != 200 || out.Header().Get("X-MFA-Enrollment-Required") != "" || out.Header().Get(authn.VerificationRequiredHeader) != "" || out.Header().Get("X-Password-Reset-Required") != "" {
		t.Fatal("recovery did not return restricted session", out.Code, out.Body.String())
	}
	assertNoPasswordResetPayload(t, out.Body.Bytes())
}

func TestRecoverTOTPCounterCleanupFailurePreservesSuccess(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, state := newVerificationTest(t)
	secret, _ := newTOTPSecret()
	setUserTOTP(t, store, m, 3, secret, true, 0)
	setUserRecoveryCodes(t, store, 3, "recovery-code")
	dbtest.Exec(t, store, `UPDATE t_user_security SET login_count=0 WHERE user_id=3`)

	pending, err := m.beginMFALogin(ctx, identity, false)
	if err != nil {
		t.Fatal(err)
	}
	m.verification.state = recoveryFailureState{VerificationStateStore: state, resetError: errors.New("Redis cleanup unavailable")}
	result, err := m.RecoverTOTPLogin(ctx, pending.MFATicket, "recovery-code")
	if err != nil || result == nil || result.AccessToken == "" {
		t.Fatal("committed recovery lost its token after cleanup failure", err)
	}
	next, err := m.authenticator.Parse(result.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if state.attempts[verificationAttemptKey(identity)] != 1 || state.attempts[verificationAttemptKey(next)] != 0 {
		t.Fatal("failed cleanup contaminated the new version")
	}
	if err := m.verification.attempt(ctx, next); err != nil {
		t.Fatal("recovered session could not start its fresh window", err)
	}
	if state.attempts[verificationAttemptKey(next)] != 1 {
		t.Fatal("first recovered attempt did not begin at one")
	}
}

func TestRecoveryCodes(t *testing.T) {
	t.Parallel()
	codes, err := newRecoveryCodes()
	if err != nil || len(codes) != 10 {
		t.Fatal("recovery code generation failed")
	}
	seen := map[[32]byte]bool{}
	for _, code := range codes {
		digest := recoveryDigest(code)
		if len(digest) != 32 || bytes.Equal(digest, []byte(code)) {
			t.Fatal("invalid recovery digest")
		}
		var key [32]byte
		copy(key[:], digest)
		if seen[key] {
			t.Fatal("duplicate recovery digest")
		}
		seen[key] = true
		if !bytes.Equal(recoveryDigest(" "+strings.ToUpper(code)+" "), digest) {
			t.Fatal("recovery normalization mismatch")
		}
	}
}
