package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestEmailLoginRetainsMFAAndPasswordBoundEnrollment(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		enabled, bound bool
	}{
		{"disabled", false, false},
		{"unbound-factor", true, false},
		{"bound-factor", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, store, _, _, _ := newVerificationTest(t)
			m.verification.config.TOTPEnabled = tc.enabled
			attachTestEmail(t, m)
			setUserEmail(t, store, 3, "test@example.com", true)
			var secret string
			if tc.bound {
				var err error
				secret, err = newTOTPSecret()
				if err != nil {
					t.Fatal(err)
				}
				setUserTOTP(t, store, m, 3, secret, true, -1)
			}
			sent, err := m.emailCodes.Send(t.Context(), emailTestUUID, "192.0.2.1", "login", "test@example.com", "test@example.com", 3, 1)
			if err != nil {
				t.Fatal(err)
			}
			dbtest.Exec(t, store, `UPDATE t_auth_email_outbox SET status=$1 WHERE ticket_id=$2`, emailOutboxStatusDelivered, sent.VerificationID)
			code := m.emailCodes.verificationCode(sent.VerificationID)

			result, err := m.Login(t.Context(), LoginInput{Method: "email_code", Username: "test@example.com", BrowserUUID: emailTestUUID, VerificationID: sent.VerificationID, VerificationCode: code})
			if err != nil {
				t.Fatal(err)
			}
			if !tc.bound {
				identity, err := m.authenticator.Parse(result.AccessToken)
				if err != nil || identity.Methods != (authn.Methods{Primary: authn.EmailCode}) {
					t.Fatal("wrong authentication methods for email login", identity.Methods, err)
				}
			}
			if !tc.enabled {
				if result.AccessToken == "" || result.MFARequired || result.MFATicket != "" {
					t.Fatal("disabled Verification interrupted email-code login")
				}
			} else if tc.bound {
				if !result.MFARequired || result.MFATicket == "" || result.AccessToken != "" {
					t.Fatal("email code bypassed required Verification")
				}
				if _, err := m.RecoverTOTPLogin(t.Context(), result.MFATicket, "unused-code"); !errors.Is(err, ErrPasswordVerificationRequired) {
					t.Fatal("email-only ticket authorized recovery", err)
				}
				totpVal, err := totpCode(secret, time.Now().Unix()/30)
				if err != nil {
					t.Fatal(err)
				}
				completed, err := m.CompleteTOTPLogin(t.Context(), result.MFATicket, totpVal)
				if err != nil {
					t.Fatal(err)
				}
				identity, err := m.authenticator.Parse(completed.AccessToken)
				if err != nil || identity.Methods != (authn.Methods{Primary: authn.EmailCode, SecondFactor: authn.TOTP}) {
					t.Fatal("email/TOTP continuation lost authentication methods", identity.Methods, err)
				}
			} else {
				identity, err := m.authenticator.Parse(result.AccessToken)
				if err != nil {
					t.Fatal(err)
				}
				if allowed, err := m.canEnrollWithoutPassword(t.Context(), identity); err != nil || allowed {
					t.Fatal("email login granted password-only enrollment privilege", allowed, err)
				}
			}
		})
	}
}

func TestEmailLoginInvalidAndBindingPolicy(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	attachTestEmail(t, m)
	if _, err := m.resolveLoginUsername(t.Context(), "unknown@example.com"); !errors.Is(err, ErrLoginFailed) {
		t.Fatal("unknown email resolved", err)
	}
	setUserEmail(t, store, 3, "test@example.com", true)
	dbtest.Exec(t, store, `UPDATE t_user SET status=$1 WHERE id=3`, userStatusPending)
	if _, err := m.Login(t.Context(), LoginInput{Method: "email_code", Username: "test@example.com"}); !errors.Is(err, ErrEmailInvalid) {
		t.Fatal("inactive account accepted", err)
	}
	dbtest.Exec(t, store, `UPDATE t_user SET status=$1 WHERE id=3`, userStatusActive)
	setUserEmail(t, store, 3, "", false)
	ctx := authenticatedContext(t, manager, m.sessions)
	m.emailCodes.config.RequireBinding = true
	if err := m.checkEmailTarget(ctx, "GET", "/user"); !errors.Is(err, ErrEmailBindingRequired) {
		t.Fatal("business request bypassed binding", err)
	}
	if err := m.checkEmailTarget(ctx, "GET", "/info"); err != nil {
		t.Fatal("restricted info unavailable", err)
	}
	if err := m.checkEmailTarget(ctx, "GET", "/status"); err != nil {
		t.Fatal("restricted countdown unavailable", err)
	}
	if err := m.checkEmailTarget(context.Background(), "GET", "/user"); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("anonymous protected call", err)
	}
	setUserEmail(t, store, 3, "test@example.com", true)
	if err := m.checkEmailTarget(ctx, "GET", "/user"); err != nil {
		t.Fatal("bound account blocked", err)
	}
}

func TestEmailCodeLoginJWEIsOneUse(t *testing.T) {
	t.Parallel()
	credentials := newCredentialTestManager(t, time.Minute)
	challenge, err := credentials.Challenge(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	payload := loginCredential{ChallengeID: challenge.ChallengeID, Method: "email_code", Username: "test@example.com", BrowserUUID: emailTestUUID, VerificationID: "verification", VerificationCode: "123456"}
	encrypted := EncryptedLoginInput{ChallengeID: challenge.ChallengeID, Credential: encryptLoginCredential(t, credentials, payload, true)}
	opened, err := credentials.Open(t.Context(), encrypted)
	if err != nil || opened.Method != "email_code" || opened.VerificationCode != "123456" || opened.Password != "" {
		t.Fatal("email JWE invalid", err)
	}
	if _, err := credentials.Open(t.Context(), encrypted); !errors.Is(err, ErrInvalidCredential) {
		t.Fatal("reused JWE accepted", err)
	}
}
