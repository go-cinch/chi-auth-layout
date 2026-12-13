package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
	"github.com/riverqueue/river"
)

const emailTestUUID = "836be6df-8db4-4890-a888-a6c02b371b2c"

type testEmailSender struct {
	disabled        bool
	err             error
	recipient, body string
}

func (s *testEmailSender) Ready() bool { return !s.disabled }

func (s *testEmailSender) SendHTML(_ context.Context, recipient, _ string, body, _ string) error {
	s.recipient, s.body = recipient, body
	return s.err
}

func emailTestConfig() EmailConfig {
	return EmailConfig{CodeTTL: time.Minute, ResendInterval: time.Minute, SendLimit: 3, MaxAttempts: 3}
}

func newEmailCodeTest(t *testing.T) (*EmailCodes, *db.Store, *testEmailSender) {
	t.Helper()
	store := dbtest.Open(t)
	dbtest.SeedParticipants(t, store)
	sender := &testEmailSender{}
	codes, err := NewEmailCodes(store, sender, emailTestConfig(), authTestKey)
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
	return codes, store, sender
}

func TestEmailAddressAndContext(t *testing.T) {
	t.Parallel()
	for _, input := range []string{"not-email", "", "a@example", "a@.com", "a@example.", "a@@example.com", "a b@example.com", "Name <name@example.com>", "a@example.com\r\nBcc:x@example.com"} {
		if _, err := normalizeEmail(input); err == nil {
			t.Fatal("invalid address accepted", input)
		}
	}
	if email, err := normalizeEmail(" Person+tag@Example.COM "); err != nil || email != "person+tag@example.com" {
		t.Fatal(email, err)
	}
	if !validEmailContext(emailTestUUID, "login", "eric") || validEmailContext("invalid", "login", "eric") || validEmailContext(emailTestUUID, "other", "eric") || validEmailContext(emailTestUUID, "bind", " ") {
		t.Fatal("invalid verification context")
	}
	codes, _, _ := newEmailCodeTest(t)
	if codes.digest("id", "123456") == codes.digest("another", "123456") {
		t.Fatal("code digest not bound to challenge")
	}
	if _, err := NewEmailCodes(nil, &testEmailSender{}, emailTestConfig(), authTestKey); err == nil {
		t.Fatal("missing database accepted")
	}
	subMS := emailTestConfig()
	subMS.CodeTTL = 500 * time.Microsecond
	if _, err := NewEmailCodes(codes.store, &testEmailSender{}, subMS, authTestKey); err == nil {
		t.Fatal("sub-millisecond CodeTTL accepted")
	}
	request := httptest.NewRequest("GET", "/", nil)
	request.RemoteAddr = "192.0.2.10:1024"
	request.Header.Set("X-Verified-Client-IP", "198.51.100.1")
	if codes.clientIP(request) != "192.0.2.10" {
		t.Fatal("unresolved header must not bypass router policy")
	}
}

func TestEmailCooldownRestoreAndAtomicRejection(t *testing.T) {
	t.Parallel()
	codes, _, _ := newEmailCodeTest(t)
	sent, err := codes.Send(t.Context(), emailTestUUID, "192.0.2.1", "login", "eric", "eric@example.com", 1, 1)
	if err != nil || sent.VerificationID == "" || sent.RetryAt <= sent.ServerTime {
		t.Fatal("initial send failed", sent, err)
	}
	state, err := codes.Status(t.Context(), emailTestUUID, "192.0.2.1", "login", "eric", 0)
	if err != nil || state.RetryAt != sent.RetryAt || state.VerificationID != sent.VerificationID {
		t.Fatal("status mismatch", state, sent, err)
	}
	state, err = codes.Send(t.Context(), emailTestUUID, "192.0.2.1", "login", "eric", "eric@example.com", 1, 1)
	if !errors.Is(err, ErrEmailCooldown) || state.RetryAt != sent.RetryAt {
		t.Fatal("cooldown not enforced", state, err)
	}
}

func TestEmailCodeAtomicConsumption(t *testing.T) {
	t.Parallel()
	codes, store, _ := newEmailCodeTest(t)
	now := time.Now().UnixMilli()
	for index, scenario := range []struct {
		code                string
		attempts            int
		delivered, consumed bool
		expired             bool
		valid               bool
	}{
		{"123456", 0, true, false, false, true},
		{"000000", 0, true, false, false, false},
		{"000000", 2, true, false, false, false},
		{"123456", 3, true, false, false, false},
		{"123456", 0, true, true, false, false},
		{"123456", 0, false, false, false, false},
		{"123456", 0, true, false, true, false},
	} {
		t.Run(fmt.Sprintf("case-%d", index), func(t *testing.T) {
			vid := fmt.Sprintf("vid-case-%d", index)
			exp := now + time.Minute.Milliseconds()
			if scenario.expired {
				exp = now - time.Minute.Milliseconds()
			}
			var challengeID int64
			if err := store.DB.QueryRow(t.Context(), `
				INSERT INTO t_auth_email_challenge (created_at, verification_id, browser_uuid, purpose, identifier, recipient, user_id, credential_version, code_hash, attempts, consumed, expired_at)
				VALUES ($1, $2, $3, $4, 'eric', 'eric@example.com', 1, 2, $5, $6, $7, $8)
				RETURNING id
			`, exp-60000, vid, emailTestUUID, emailPurposeLogin, codes.mac(vid, "123456"), scenario.attempts, scenario.consumed, exp).Scan(&challengeID); err != nil {
				t.Fatal(err)
			}
			outboxStatus := emailOutboxStatusPending
			if scenario.delivered {
				outboxStatus = emailOutboxStatusDelivered
			}
			dbtest.Exec(t, store, `
				INSERT INTO t_auth_email_outbox (ticket_id, created_at, user_id, challenge_id, expired_at, credential_version, purpose, status, recipient, delivery_account, delivery_language, delivery_mac)
				VALUES ($1, $2, 1, $3, $4, 2, $5, $6, 'eric@example.com', 'eric', 'en-US', $7)
			`, vid, exp-60000, challengeID, exp, emailPurposeLogin, outboxStatus, codes.mac(vid, "123456"))

			valid, err := codes.Consume(t.Context(), vid, emailTestUUID, "login", "eric", "eric@example.com", scenario.code, 1, 2)
			if err != nil || valid != scenario.valid {
				t.Fatalf("valid=%v want=%v err=%v", valid, scenario.valid, err)
			}
		})
	}
}

func TestEmailSliderSupportsLongValidAddresses(t *testing.T) {
	t.Parallel()
	m, _, _ := newAuthTestModule(t)
	address := strings.Repeat("a", 60) + "@" + strings.Repeat("b", 60) + ".example.com"
	if _, err := normalizeEmail(address); err != nil {
		t.Fatal(err)
	}
	proof := validSliderProof(t, m.sliderCaptcha, "email_login", address)
	if err := m.sliderCaptcha.ConsumeProof(t.Context(), "email_login", address, proof); err != nil {
		t.Fatal("valid email was truncated by the legacy username limit", err)
	}
	if err := m.sliderCaptcha.ConsumeProof(t.Context(), "email_login", address, proof); !errors.Is(err, ErrSliderCaptchaRequired) {
		t.Fatal("email slider proof replay accepted", err)
	}
}

func TestEmailSendLimitValidation(t *testing.T) {
	t.Parallel()
	codes, _, _ := newEmailCodeTest(t)
	for _, limit := range []int{-1, 0, 1, 3, 5} {
		cfg := emailTestConfig()
		cfg.SendLimit = limit
		_, err := NewEmailCodes(codes.store, codes.sender, cfg, authTestKey)
		if (err != nil) != (limit < 1) {
			t.Fatalf("send limit %d: %v", limit, err)
		}
	}
}

func TestHistoryRetentionValidation(t *testing.T) {
	t.Parallel()
	codes, _, _ := newEmailCodeTest(t)
	for _, days := range []int{-1, 0, 1, 7, 106751, 106752} {
		cfg := emailTestConfig()
		cfg.TicketRetentionDays = days
		got, err := NewEmailCodes(codes.store, codes.sender, cfg, authTestKey)
		if (err != nil) != (days < 0 || days > 106751) {
			t.Fatalf("ticket days %d: %v", days, err)
		}
		if days == 0 && (got.config.TicketRetentionDays != 7 || got.config.RecoveryRetentionDays != 30) {
			t.Fatalf("missing default retention: ticket=%d recovery=%d", got.config.TicketRetentionDays, got.config.RecoveryRetentionDays)
		}
	}
	for _, days := range []int{-1, 0, 1, 30, 106751, 106752} {
		cfg := emailTestConfig()
		cfg.RecoveryRetentionDays = days
		got, err := NewEmailCodes(codes.store, codes.sender, cfg, authTestKey)
		if (err != nil) != (days < 0 || days > 106751) {
			t.Fatalf("recovery days %d: %v", days, err)
		}
		if days == 0 && (got.config.TicketRetentionDays != 7 || got.config.RecoveryRetentionDays != 30) {
			t.Fatalf("missing default retention: ticket=%d recovery=%d", got.config.TicketRetentionDays, got.config.RecoveryRetentionDays)
		}
	}
}
