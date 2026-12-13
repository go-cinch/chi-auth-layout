package auth

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestEmailRecoveryHTTPEndpoints(t *testing.T) {
	t.Parallel()
	m, _, store := newAuthTestModule(t)
	attachTestEmail(t, m)
	m.emailCodes.config.RecoveryURL = "https://pc.example.test/auth/recover-email"

	token, err := randomSessionValue()
	if err != nil {
		t.Fatal(err)
	}
	tokenHash := emailRecoveryTokenHash(token)
	now := time.Now().UnixMilli()
	setUserEmail(t, store, 3, "email4@example.test", true)
	dbtest.Exec(t, store, `UPDATE t_user SET metadata='{"language":"zh-CN","ui_preferences":{"vben_pc":{"theme":{"mode":"light"}}}}'::jsonb WHERE id=3`)
	dbtest.Exec(t, store, `
		INSERT INTO t_auth_email_recovery (user_id, action, status, token_hash, old_email, new_email, created_at, expired_at)
		VALUES (3, $1, $2, $3, 'email2@example.test', 'email4@example.test', $4, $5)
	`, emailRecoveryActionChange, emailRecoveryStatusActive, tokenHash, now-1000, now+60000)

	// 1. Inspect endpoint (200)
	inspectRes := emailHTTP(t, m, t.Context(), http.MethodPost, "/pub/email/recovery/inspect?ui=vben_pc", EmailRecoveryInspectInput{Token: token})
	if inspectRes.Code != http.StatusOK {
		t.Fatalf("inspect status=%d body=%s", inspectRes.Code, inspectRes.Body.String())
	}

	// 2. Public challenge for email_recovery + confirm endpoint (200)
	chRes := emailHTTP(t, m, t.Context(), http.MethodPost, "/pub/challenge", ChallengeInput{Purpose: challengePurposeEmailRecovery})
	if chRes.Code != http.StatusOK {
		t.Fatalf("public challenge status=%d body=%s", chRes.Code, chRes.Body.String())
	}
	var ch CredentialChallenge
	if err := json.Unmarshal(chRes.Body.Bytes(), &ch); err != nil {
		t.Fatal(err)
	}
	encrypted := encryptTestEmailChangeJWE(t, &ch, emailRecoveryCredentialType, EmailRecoveryConfirmInput{
		ChallengeID: ch.ChallengeID,
		Token:       token,
		NewPassword: "NewStrongPass123!",
	})

	confirmRes := emailHTTP(t, m, t.Context(), http.MethodPost, "/pub/email/recovery/confirm", encrypted)
	if confirmRes.Code != http.StatusOK {
		t.Fatalf("confirm status=%d body=%s", confirmRes.Code, confirmRes.Body.String())
	}

	// 3. Error responses: invalid ui query (400), malformed JSON (400), invalid JWE on confirm (400).
	if r := emailHTTP(t, m, t.Context(), http.MethodPost, "/pub/email/recovery/inspect?ui=unknown", EmailRecoveryInspectInput{Token: token}); r.Code != http.StatusBadRequest {
		t.Fatalf("bad inspect ui query = %d", r.Code)
	}
	if r := emailHTTP(t, m, t.Context(), http.MethodPost, "/pub/email/recovery/inspect", "{"); r.Code != http.StatusBadRequest {
		t.Fatalf("bad inspect body = %d", r.Code)
	}
	if r := emailHTTP(t, m, t.Context(), http.MethodPost, "/pub/email/recovery/confirm", EncryptedLoginInput{ChallengeID: "bad", Credential: "bad"}); r.Code != http.StatusBadRequest {
		t.Fatalf("invalid confirm JWE = %d body=%s", r.Code, r.Body.String())
	}
}

func TestEmailRecoveryIPRateLimit(t *testing.T) {
	t.Parallel()
	run := func(t *testing.T, m *Module) {
		t.Helper()
		m.verification.config.RateLimitWindow = time.Minute
		m.verification.config.RateLimitMaxAttempts = 2

		call := func(path, remoteAddr string, body any) *httptest.ResponseRecorder {
			t.Helper()
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			req.RemoteAddr = remoteAddr
			rec := httptest.NewRecorder()
			m.HTTP().ServeHTTP(rec, req)
			return rec
		}

		// Attempts 1 and 2 from IP A share the per-IP budget across inspect and confirm.
		if r := call("/pub/email/recovery/inspect", "198.51.100.10:1234", EmailRecoveryInspectInput{Token: "bad-token"}); r.Code != http.StatusOK {
			t.Fatalf("attempt 1 = %d body=%s", r.Code, r.Body.String())
		}
		if r := call("/pub/email/recovery/confirm", "198.51.100.10:5678", EncryptedLoginInput{ChallengeID: "bad", Credential: "bad"}); r.Code != http.StatusBadRequest {
			t.Fatalf("attempt 2 = %d body=%s", r.Code, r.Body.String())
		}

		// Attempts 3 and 4 from IP A are rejected with 429 AUTH_VERIFICATION_RATE_LIMITED.
		for _, tc := range []struct {
			path string
			body any
		}{
			{"/pub/email/recovery/inspect", EmailRecoveryInspectInput{Token: "bad-token"}},
			{"/pub/email/recovery/confirm", EncryptedLoginInput{ChallengeID: "bad", Credential: "bad"}},
		} {
			r := call(tc.path, "198.51.100.10:9999", tc.body)
			if r.Code != http.StatusTooManyRequests || !strings.Contains(r.Body.String(), "AUTH_VERIFICATION_RATE_LIMITED") {
				t.Fatalf("%s rate limited = %d body=%s", tc.path, r.Code, r.Body.String())
			}
		}

		// A different IP has its own independent budget.
		if r := call("/pub/email/recovery/inspect", "198.51.100.11:1234", EmailRecoveryInspectInput{Token: "bad-token"}); r.Code != http.StatusOK {
			t.Fatalf("other IP = %d body=%s", r.Code, r.Body.String())
		}
	}

	t.Run("verification state store", func(t *testing.T) {
		m, _, _, _, _ := newVerificationTest(t)
		attachTestEmail(t, m)
		m.emailCodes.config.RecoveryURL = "https://pc.example.test/auth/recover-email"
		run(t, m)
	})

	t.Run("memory fallback without redis", func(t *testing.T) {
		m, _, _ := newAuthTestModule(t)
		attachTestEmail(t, m)
		m.emailCodes.config.RecoveryURL = "https://pc.example.test/auth/recover-email"
		run(t, m)
	})
}
