package auth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestEmailOnlySensitiveTransport(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, _ := newVerificationTest(t)
	m.verification.config.TOTPEnabled = false
	attachTestEmail(t, m)
	const address = "owner@example.test"
	setUserEmail(t, store, identity.UserID, address, true)

	req := httptest.NewRequest(http.MethodDelete, "/user/7", nil).WithContext(ctx)
	req.Header.Set("X-TOTP-Code", "123456")
	if err := m.CheckHTTPSecurity(req); !errors.Is(err, ErrVerificationInvalid) {
		t.Fatal("email verification must reject a code sent as TOTP", err)
	}
	req.Header.Del("X-TOTP-Code")

	sent, err := m.emailCodes.Send(ctx, emailTestUUID, "192.0.2.1", "sensitive", identity.SessionID, address, identity.UserID, identity.CredentialVersion)
	if err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, store, `UPDATE t_auth_email_outbox SET status=$1 WHERE ticket_id=$2`, emailOutboxStatusDelivered, sent.VerificationID)
	code := m.emailCodes.verificationCode(sent.VerificationID)

	challenge, err := m.credentials.challenge(ctx, sensitiveScope(identity), identity.UserID)
	if err != nil {
		t.Fatal(err)
	}
	id := challenge.ChallengeID
	payload := sensitiveCredential{ChallengeID: id, Method: "email", Code: code, BrowserUUID: emailTestUUID, VerificationID: sent.VerificationID}
	credential := encryptedEmailInput(t, m, id, sensitiveCredentialType, payload)
	req.Header.Set("X-Step-Up-Challenge", id)
	req.Header.Set("X-Step-Up-Credential", credential.Credential)
	if err := m.CheckHTTPSecurity(req); err != nil {
		t.Fatal("encrypted email proof rejected", err)
	}
	if err := m.verifySensitiveCredential(ctx, id, credential.Credential); !errors.Is(err, ErrVerificationInvalid) {
		t.Fatal("email challenge reused", err)
	}
}
