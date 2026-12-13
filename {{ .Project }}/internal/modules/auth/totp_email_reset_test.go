package auth

import (
	"encoding/json"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestEmailResetRequiresTicketPasswordAndPurpose(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, _ := newVerificationTest(t)
	attachTestEmail(t, m)
	dbtest.Exec(t, store, `UPDATE t_user_security SET password_hash=$1 WHERE user_id=3`, passwordHash(t, "current"))
	secret, err := newTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	setUserTOTP(t, store, m, 3, secret, true, 0)

	const send = "/pub/totp/reset/email-code"
	const confirm = "/pub/totp/reset/confirm"
	begin := func() string {
		loginIdentity := identity
		loginIdentity.Methods = authn.Methods{Primary: authn.EmailCode}
		p, err := m.beginMFALogin(ctx, loginIdentity, false)
		if err != nil {
			t.Fatal(err)
		}
		return p.MFATicket
	}
	post := func(path, ticket string, body any, want int) []byte {
		t.Helper()
		response := emailHTTPHeader(t, m, ctx, "POST", path, body, "X-MFA-Ticket", ticket)
		if response.Code != want {
			t.Fatalf("%s: got %d want %d body=%s", path, response.Code, want, response.Body.String())
		}
		return response.Body.Bytes()
	}
	credential := func(payload map[string]string) EncryptedLoginInput {
		challenge, err := m.credentials.challenge(ctx, loginCredentialType, 0)
		if err != nil {
			t.Fatal(err)
		}
		payload["challenge_id"] = challenge.ChallengeID
		return encryptedEmailInput(t, m, challenge.ChallengeID, loginCredentialType, payload)
	}
	pwd := func(value string) EncryptedLoginInput {
		return credential(map[string]string{"username": "readonly", "method": "password", "password": value, "browser_uuid": emailTestUUID})
	}
	reset := func(vid, code string) EncryptedLoginInput {
		return credential(map[string]string{"username": "readonly", "method": "email_code", "browser_uuid": emailTestUUID, "verification_id": vid, "verification_code": code})
	}

	post(send, "invalid", nil, 400)
	ticket := begin()
	post(send, ticket, map[string]string{}, 400)
	post(send, ticket, reset("ticket-id", "123456"), 400)
	post(confirm, ticket, pwd("current"), 400)

	// Unbound email -> 503.
	post(send, ticket, pwd("current"), 503)

	// Bind email, wrong password -> 400, right password -> 200.
	setUserEmail(t, store, 3, "owner@example.test", true)
	post(send, ticket, pwd("wrong"), 400)
	raw := post(send, ticket, pwd("current"), 200)
	var sent EmailCodeStatus
	if err := json.Unmarshal(raw, &sent); err != nil || sent.VerificationID == "" {
		t.Fatalf("send status = %s err=%v", raw, err)
	}

	// Wrong verification_id -> 400.
	post(confirm, ticket, reset("wrong-ticket-id", "123456"), 400)

	// Valid delivered code -> 200 and clears TOTP.
	dbtest.Exec(t, store, `UPDATE t_auth_email_outbox SET status=$1 WHERE ticket_id=$2`, emailOutboxStatusDelivered, sent.VerificationID)
	code := m.emailCodes.verificationCode(sent.VerificationID)
	post(confirm, ticket, reset(sent.VerificationID, code), 200)
}
