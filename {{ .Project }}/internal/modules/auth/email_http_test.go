package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"

	"github.com/go-jose/go-jose/v4"
	"github.com/riverqueue/river"
)

func emailHTTP(t *testing.T, m *Module, ctx context.Context, method, path string, body any, verificationCodes ...string) *httptest.ResponseRecorder {
	t.Helper()
	return emailHTTPHeader(t, m, ctx, method, path, body, "X-TOTP-Code", verificationCodes...)
}

func emailHTTPHeader(t *testing.T, m *Module, ctx context.Context, method, path string, body any, header string, values ...string) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(method, path, strings.NewReader(string(raw))).WithContext(ctx)
	req.RemoteAddr = "192.0.2.1:1234"
	req.Header.Set("Content-Type", "application/json")
	for _, value := range values {
		req.Header.Add(header, value)
	}
	recorder := httptest.NewRecorder()
	m.HTTP().ServeHTTP(recorder, req)
	return recorder
}

func attachTestEmail(t *testing.T, m *Module) *testEmailSender {
	t.Helper()
	sender := &testEmailSender{}
	codes, err := NewEmailCodes(m.store, sender, emailTestConfig(), authTestKey)
	if err != nil {
		t.Fatal(err)
	}
	codes.enqueueJob = func(context.Context, river.JobArgs, *river.InsertOpts) error { return nil }
	codes.config.Templates = testEmailTemplateIDs()
	codes.SetEmailTemplates(testEmailTemplates{})
	block, err := aes.NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	codes.SetRecoveryCipher(aead)
	m.SetEmailCodes(codes)
	return sender
}

func TestPublicSystemProperties(t *testing.T) {
	t.Parallel()
	m, _, _ := newAuthTestModule(t)
	sender := attachTestEmail(t, m)
	for _, emailEnabled := range []bool{false, true} {
		sender.disabled = !emailEnabled
		for _, totpEnabled := range []bool{false, true} {
			m.verification.config.TOTPEnabled = totpEnabled
			response := emailHTTP(t, m, t.Context(), http.MethodGet, "/pub/opt", nil)
			var properties SystemProperties
			if err := json.Unmarshal(response.Body.Bytes(), &properties); err != nil {
				t.Fatal(err)
			}
			want := map[string]bool{"email_enabled": emailEnabled, "totp_enabled": totpEnabled}
			if response.Code != http.StatusOK || properties.EmailEnabled != emailEnabled || properties.TOTPEnabled != totpEnabled || properties.MsgBroadcastExpiryDays != 90 || len(properties.Locales) == 0 || properties.DefaultLocale == "" {
				t.Fatalf("unexpected public properties: status=%d, got=%v, want=%v", response.Code, properties, want)
			}
		}
	}
}

func TestEmailHTTPStatusAndValidation(t *testing.T) {
	t.Parallel()
	m, manager, _ := newAuthTestModule(t)
	ctx := authenticatedContext(t, manager, m.sessions)
	attachTestEmail(t, m)
	for _, path := range []string{"/pub/login/email-code", "/email/code", "/email/bind"} {
		if got := emailHTTP(t, m, ctx, "POST", path, map[string]string{"unknown": "field"}).Code; got != 400 {
			t.Fatal(path, got)
		}
	}
}

func TestEmailHTTPSendAndResendUseOneBudget(t *testing.T) {
	t.Parallel()
	for _, known := range []bool{false, true} {
		t.Run(map[bool]string{false: "unknown", true: "known"}[known], func(t *testing.T) {
			m, _, store := newAuthTestModule(t)
			sender := attachTestEmail(t, m)
			if known {
				setUserEmail(t, store, 3, "test@example.com", true)
			}
			input := EmailCodeInput{BrowserUUID: emailTestUUID, Username: "test@example.com", SliderProof: validSliderProof(t, m.sliderCaptcha, "email_login", "test@example.com")}
			response := emailHTTP(t, m, t.Context(), "POST", "/pub/login/email-code", input)
			var state EmailCodeStatus
			if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &state) != nil || state.VerificationID == "" || state.RetryAt <= state.ServerTime {
				t.Fatal("send failed", response.Code, response.Body.String())
			}
			if sender.recipient != "" {
				t.Fatal("HTTP producer performed SMTP")
			}
			response = emailHTTP(t, m, t.Context(), "POST", "/pub/login/email-code", input)
			if response.Code != 429 || response.Header().Get("Retry-After") == "" {
				t.Fatal("same endpoint resend bypassed cooldown", response.Code)
			}
		})
	}
}

func TestEmailHTTPVerificationAndSMTPFailure(t *testing.T) {
	t.Parallel()
	m, _, store := newAuthTestModule(t)
	sender := attachTestEmail(t, m)
	setUserEmail(t, store, 3, "test@example.com", true)
	dbtest.Exec(t, store, `UPDATE t_user_security SET password_fail_count=5 WHERE user_id=3`)
	input := EmailCodeInput{BrowserUUID: emailTestUUID, Username: "test@example.com"}
	response := emailHTTP(t, m, t.Context(), "POST", "/pub/login/email-code", input)
	var failure LoginFailureResponse
	if response.Code != 400 || json.Unmarshal(response.Body.Bytes(), &failure) != nil || !failure.CaptchaRequired || failure.Captcha == nil {
		t.Fatal("point challenge not returned by sending endpoint", response.Code, response.Body.String())
	}
	sender.err = errors.New("SMTP refused delivery")
	state, err := m.emailCodes.Send(t.Context(), emailTestUUID, "192.0.2.1", "bind", "other@example.com", "other@example.com", 3, 1)
	if err != nil || state.VerificationID == "" || sender.body != "" {
		t.Fatal("HTTP producer waited for SMTP", err)
	}
	sender.disabled = true
	if _, err := m.emailCodes.Send(t.Context(), emailTestUUID, "192.0.2.1", "login", "readonly", "test@example.com", 3, 1); !errors.Is(err, ErrEmailUnavailable) {
		t.Fatal(err)
	}
}

func encryptedEmailBind(t *testing.T, m *Module, payload EmailBindInput) EncryptedLoginInput {
	t.Helper()
	challenge, err := m.credentials.EmailBindChallenge(t.Context(), 3)
	if err != nil {
		t.Fatal(err)
	}
	payload.ChallengeID = challenge.ChallengeID
	return encryptedEmailInput(t, m, challenge.ChallengeID, "email-bind+jwe", payload)
}

func encryptedEmailInput(t *testing.T, m *Module, id, typ string, payload any) EncryptedLoginInput {
	t.Helper()
	encrypter, err := jose.NewEncrypter(credentialContentAlgorithm, jose.Recipient{Algorithm: credentialKeyAlgorithm, Key: &m.credentials.privateKey.PublicKey, KeyID: m.credentials.keyID}, (&jose.EncrypterOptions{}).WithType(jose.ContentType(typ)))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(payload)
	object, err := encrypter.Encrypt(raw)
	if err != nil {
		t.Fatal(err)
	}
	compact, err := object.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return EncryptedLoginInput{ChallengeID: id, Credential: compact}
}

func TestEmailHTTPBindingCommitsBeforeReturningSession(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	attachTestEmail(t, m)
	ctx := authenticatedContext(t, manager, m.sessions)

	response := emailHTTP(t, m, ctx, "POST", "/email/code", EmailCodeInput{Email: "test@example.com", BrowserUUID: emailTestUUID})
	if response.Code != 200 {
		t.Fatal("binding send", response.Code, response.Body.String())
	}
	var sent EmailCodeStatus
	if err := json.Unmarshal(response.Body.Bytes(), &sent); err != nil || sent.VerificationID == "" {
		t.Fatal(err, response.Body.String())
	}
	// Mark outbox delivered so the verification code can be consumed.
	dbtest.Exec(t, store, `UPDATE t_auth_email_outbox SET status=$1 WHERE ticket_id=$2`, emailOutboxStatusDelivered, sent.VerificationID)
	realCode := m.emailCodes.verificationCode(sent.VerificationID)

	for _, code := range []string{"000000", realCode} {
		encrypted := encryptedEmailBind(t, m, EmailBindInput{Email: "test@example.com", BrowserUUID: emailTestUUID, VerificationID: sent.VerificationID, VerificationCode: code})
		response := emailHTTP(t, m, ctx, "POST", "/email/bind", encrypted)
		want := 200
		if code == "000000" {
			want = 400
		}
		if response.Code != want {
			t.Fatalf("binding code=%s result=%d body=%s", code, response.Code, response.Body.String())
		}
		if code == realCode {
			var result LoginResult
			if json.Unmarshal(response.Body.Bytes(), &result) != nil || result.AccessToken == "" {
				t.Fatal("replacement session missing")
			}
			identity, err := manager.Parse(result.AccessToken)
			if err != nil || identity.CredentialVersion != 2 || identity.Methods != (authn.Methods{Primary: authn.Password}) {
				t.Fatal("email binding changed login proof or lost credential rotation", identity.Methods, err)
			}
		}
		if replay := emailHTTP(t, m, ctx, "POST", "/email/bind", encrypted); replay.Code != 400 {
			t.Fatal("binding JWE replay accepted", replay.Code)
		}
	}
	// Occupied email rejected with 409 for another user.
	ctx2 := authenticatedIdentityContext(t, manager, m.sessions, authn.Identity{Methods: authn.Methods{Primary: authn.Password}, UserID: 2, Username: "guest", Code: "TESTUSR2", CredentialVersion: 1})
	if response := emailHTTP(t, m, ctx2, "POST", "/email/code", EmailCodeInput{Email: "test@example.com", BrowserUUID: emailTestUUID}); response.Code != 409 {
		t.Fatal("occupied email not rejected", response.Code, response.Body.String())
	}
	if response := emailHTTP(t, m, context.Background(), "POST", "/email/code", EmailCodeInput{}); response.Code != http.StatusUnauthorized {
		t.Fatal(response.Code)
	}
	missingCtx := authenticatedIdentityContext(t, manager, m.sessions, authn.Identity{Methods: authn.Methods{Primary: authn.Password}, UserID: 99999, Username: "ghost", Code: "MISSING1", CredentialVersion: 1})
	if err := m.populateEmailInfo(missingCtx, &UserInfo{}); err == nil {
		t.Fatal("missing user treated as unbound")
	}
}

func TestInfoEmailBindingPreference(t *testing.T) {
	t.Parallel()
	m, manager, _ := newAuthTestModule(t)
	ctx := authenticatedContext(t, manager, m.sessions)
	input := map[string]any{"metadata": map[string]bool{"email_binding_skipped": true}}
	for _, invalid := range []any{map[string]any{"id": 9, "metadata": input["metadata"]}, map[string]any{"metadata": map[string]int{"password_change_failures": 0}}, map[string]any{}} {
		if got := emailHTTP(t, m, ctx, "PATCH", "/info", invalid).Code; got != 400 {
			t.Fatal(got)
		}
	}
	if got := emailHTTP(t, m, t.Context(), "PATCH", "/info", input).Code; got != 401 {
		t.Fatal(got)
	}
	info, err := m.InfoSelected(ctx, "admin", []string{"metadata"})
	if err != nil || info.Metadata.EmailBindingSkipped {
		t.Fatal(info, err)
	}
	if got := emailHTTP(t, m, ctx, "PATCH", "/info", input).Code; got != 200 {
		t.Fatal(got)
	}
	info, err = m.InfoSelected(ctx, "admin", []string{"metadata"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(info)
	want, _ := json.Marshal(map[string]any{"metadata": SelfMetadata{EmailBindingSkipped: true}})
	if err != nil || string(raw) != string(want) {
		t.Fatalf("unexpected self metadata: %s want %s", raw, want)
	}
	attachTestEmail(t, m)
	m.emailCodes.config.RequireBinding = true
	if got := emailHTTP(t, m, ctx, "PATCH", "/info", input).Code; got != 403 {
		t.Fatal(got)
	}
}

func TestEmailHTTPRejectsMalformedLoginAddressBeforeSideEffects(t *testing.T) {
	t.Parallel()
	m, _, _ := newAuthTestModule(t)
	sender := attachTestEmail(t, m)
	for _, address := range []string{"", "super", "user@", "@example.com", "user@example", "user@example.", "user@@example.com", "user name@example.com", "Name <user@example.com>"} {
		t.Run(address, func(t *testing.T) {
			response := emailHTTP(t, m, t.Context(), "POST", "/pub/login/email-code", EmailCodeInput{BrowserUUID: emailTestUUID, Username: address})
			var body struct {
				ErrorCode string `json:"error_code"`
			}
			if response.Code != http.StatusBadRequest || json.Unmarshal(response.Body.Bytes(), &body) != nil || body.ErrorCode != "AUTH_EMAIL_ADDRESS_INVALID" {
				t.Fatalf("invalid mailbox accepted: status=%d body=%s", response.Code, response.Body.String())
			}
			if sender.recipient != "" {
				t.Fatal("invalid mailbox triggered delivery")
			}
		})
	}
}
