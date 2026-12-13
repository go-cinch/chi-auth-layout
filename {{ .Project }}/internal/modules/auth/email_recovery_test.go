package auth

import (
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestEmailRecoveryInspectStates(t *testing.T) {
	t.Parallel()
	m, _, store := newAuthTestModule(t)
	attachTestEmail(t, m)
	m.emailCodes.config.RecoveryURL = "https://pc.example.test/auth/recover-email"

	// Malformed token returns invalid without touching DB.
	res, err := m.InspectEmailRecovery(t.Context(), "bad-token")
	if err != nil || res.Status != "invalid" {
		t.Fatalf("malformed token = %#v, %v", res, err)
	}

	token, err := randomSessionValue()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()

	// Missing record -> invalid.
	res, err = m.InspectEmailRecovery(t.Context(), token)
	if err != nil || res.Status != "invalid" {
		t.Fatalf("missing token = %#v, %v", res, err)
	}

	// Active record -> returns full account, emails, language, and client UI preferences.
	setUserEmail(t, store, 3, "hacker@example.test", true)
	dbtest.Exec(t, store, `UPDATE t_user SET metadata='{"language":"zh-CN","ui_preferences":{"vben_pc":{"theme":{"mode":"light"}}}}'::jsonb WHERE id=3`)
	dbtest.Exec(t, store, `
		INSERT INTO t_auth_email_recovery (user_id, action, status, token_hash, old_email, new_email, created_at, expired_at)
		VALUES (3, $1, $2, $3, 'alice.old@example.test', 'hacker@example.test', $4, $5)
	`, emailRecoveryActionChange, emailRecoveryStatusActive, emailRecoveryTokenHash(token), now-1000, now+60000)

	res, err = m.InspectEmailRecovery(t.Context(), token, "vben_pc")
	themeMap, _ := res.UIPreferences["vben_pc"]["theme"].(map[string]any)
	if err != nil || res.Status != "active" || res.Action != "change" || res.Account != "readonly" || res.RestoreEmail != "alice.old@example.test" || res.CurrentEmail != "hacker@example.test" || res.FreezeDurationMs <= 0 || res.Language != "zh-CN" || themeMap["mode"] != "light" {
		t.Fatalf("active token = %#v, %v", res, err)
	}

	// Expired active record -> status expired, no PII, language, or UI preferences.
	dbtest.Exec(t, store, `UPDATE t_auth_email_recovery SET created_at=$1, expired_at=$2 WHERE token_hash=$3`, now-5000, now-1000, emailRecoveryTokenHash(token))
	res, err = m.InspectEmailRecovery(t.Context(), token, "vben_pc")
	if err != nil || res.Status != "expired" || res.RestoreEmail != "" || res.Language != "" || len(res.UIPreferences) != 0 {
		t.Fatalf("expired token = %#v, %v", res, err)
	}

	// Reverted record -> status reverted, no PII, language, or UI preferences.
	dbtest.Exec(t, store, `UPDATE t_auth_email_recovery SET status=$1, expired_at=$2 WHERE token_hash=$3`, emailRecoveryStatusReverted, now+60000, emailRecoveryTokenHash(token))
	res, err = m.InspectEmailRecovery(t.Context(), token, "vben_pc")
	if err != nil || res.Status != "reverted" || res.RestoreEmail != "" || res.Language != "" || len(res.UIPreferences) != 0 {
		t.Fatalf("reverted token = %#v, %v", res, err)
	}

	// Invalidated record -> status invalidated, no PII, language, or UI preferences.
	dbtest.Exec(t, store, `UPDATE t_auth_email_recovery SET status=$1 WHERE token_hash=$2`, emailRecoveryStatusInvalidated, emailRecoveryTokenHash(token))
	res, err = m.InspectEmailRecovery(t.Context(), token, "vben_pc")
	if err != nil || res.Status != "invalidated" || res.RestoreEmail != "" || res.Language != "" || len(res.UIPreferences) != 0 {
		t.Fatalf("invalidated token = %#v, %v", res, err)
	}
}

func TestEmailRecoveryPayloadCipherAndCircularReturn(t *testing.T) {
	t.Parallel()
	m, _, store := newAuthTestModule(t)
	attachTestEmail(t, m)
	m.emailCodes.config.RecoveryURL = "https://pc.example.test/auth/recover-email"

	key := sha256.Sum256([]byte("persistent-verification-key-test"))
	aead, err := verificationCipher(key[:])
	if err != nil {
		t.Fatal(err)
	}
	m.emailCodes.SetRecoveryCipher(aead)

	rawToken, err := randomSessionValue()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := m.emailCodes.sealRecoveryPayload("ticket-1", emailRecoveryDeliveryPayload{
		Version:  1,
		Token:    rawToken,
		NewEmail: "ne***@example.test",
	})
	if err != nil {
		t.Fatal(err)
	}
	opened, err := m.emailCodes.openRecoveryPayload("ticket-1", sealed)
	if err != nil || opened.Token != rawToken || opened.NewEmail != "ne***@example.test" {
		t.Fatalf("opened payload = %#v, %v", opened, err)
	}
	if _, err := m.emailCodes.openRecoveryPayload("ticket-2", sealed); err == nil {
		t.Fatal("AAD mismatch should fail decryption")
	}

	// Circular return invalidates id >= earliestID and preserves upstream.
	now := time.Now().UnixMilli()
	dbtest.Exec(t, store, `
		INSERT INTO t_auth_email_recovery (user_id, action, status, token_hash, old_email, new_email, created_at, expired_at)
		VALUES
			(3, 1, 1, $1, 'email0@example.test', 'email1@example.test', $4, $5),
			(3, 1, 1, $2, 'email1@example.test', 'email2@example.test', $4, $5),
			(3, 1, 1, $3, 'email2@example.test', 'email3@example.test', $4, $5)
	`, emailRecoveryTokenHash("t0"), emailRecoveryTokenHash("t1"), emailRecoveryTokenHash("t2"), now-1000, now+60000)

	circular, err := m.resolveCircularEmailReturn(t.Context(), 3, "email1@example.test")
	if err != nil || !circular {
		t.Fatalf("circular return = %t, %v", circular, err)
	}
	var activeCount, invalidatedCount int64
	if err := store.DB.QueryRow(t.Context(), `SELECT COUNT(*) FILTER (WHERE status=1), COUNT(*) FILTER (WHERE status=3) FROM t_auth_email_recovery WHERE user_id=3`).Scan(&activeCount, &invalidatedCount); err != nil {
		t.Fatal(err)
	}
	if activeCount != 1 || invalidatedCount != 2 {
		t.Fatalf("active=%d invalidated=%d, want 1, 2", activeCount, invalidatedCount)
	}
}

func TestEmailRecoveryConfirmFlow(t *testing.T) {
	t.Parallel()
	m, store, _, _, _ := newVerificationTest(t)
	attachTestEmail(t, m)
	m.emailCodes.config.RecoveryURL = "https://pc.example.test/auth/recover-email"

	token, err := randomSessionValue()
	if err != nil {
		t.Fatal(err)
	}
	tokenHash := emailRecoveryTokenHash(token)
	now := time.Now().UnixMilli()

	setUserEmail(t, store, 3, "email4@example.test", true)
	dbtest.Exec(t, store, `UPDATE t_user_security SET password_hash=$1 WHERE user_id=3`, passwordHash(t, "ExistingPass123!"))
	dbtest.Exec(t, store, `
		INSERT INTO t_auth_email_recovery (user_id, action, status, token_hash, old_email, new_email, created_at, expired_at)
		VALUES (3, $1, $2, $3, 'email2@example.test', 'email4@example.test', $4, $5)
	`, emailRecoveryActionChange, emailRecoveryStatusActive, tokenHash, now-1000, now+60000)

	// Locked account cannot confirm recovery.
	dbtest.Exec(t, store, `UPDATE t_user SET status=$1, lock_expired_at=$2 WHERE id=3`, userStatusLocked, now+60000)
	if _, err := m.ConfirmEmailRecovery(t.Context(), EmailRecoveryConfirmInput{Token: token, NewPassword: "RecoveredPass123!"}); !errors.Is(err, ErrEmailRecoveryAccountUnavailable) {
		t.Fatalf("locked confirm err = %v", err)
	}
	dbtest.Exec(t, store, `UPDATE t_user SET status=$1, lock_expired_at=NULL WHERE id=3`, userStatusActive)

	// Reusing the current password returns ErrSamePassword.
	if _, err := m.ConfirmEmailRecovery(t.Context(), EmailRecoveryConfirmInput{Token: token, NewPassword: "ExistingPass123!"}); !errors.Is(err, ErrSamePassword) {
		t.Fatalf("same password confirm err = %v", err)
	}

	// Blank/whitespace-only new password returns ErrInvalidPasswordReset.
	if _, err := m.ConfirmEmailRecovery(t.Context(), EmailRecoveryConfirmInput{Token: token, NewPassword: "   "}); !errors.Is(err, ErrInvalidPasswordReset) {
		t.Fatalf("whitespace-only confirm err = %v", err)
	}

	// Unique email conflict returns ErrEmailRecoveryConflict.
	dbtest.Exec(t, store, `UPDATE t_auth_email_recovery SET status=$1 WHERE token_hash=$2`, emailRecoveryStatusInvalidated, tokenHash)
	setUserEmail(t, store, 4, "email2@example.test", true)
	dbtest.Exec(t, store, `UPDATE t_auth_email_recovery SET status=$1 WHERE token_hash=$2`, emailRecoveryStatusActive, tokenHash)
	if _, err := m.ConfirmEmailRecovery(t.Context(), EmailRecoveryConfirmInput{Token: token, NewPassword: "RecoveredPass123!"}); !errors.Is(err, ErrEmailRecoveryConflict) {
		t.Fatalf("unique violation err = %v", err)
	}
	setUserEmail(t, store, 4, "", false)

	// Confirm recovery: reverts email, updates password (preserving edge spaces), clears TOTP, freezes 7 days.
	secret, err := newTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	setUserTOTP(t, store, m, 3, secret, true, -1)
	setUserRecoveryCodes(t, store, 3, "ABCD-EFGH")
	spacedPassword := " RecoveredPass123! "
	confirmRes, err := m.ConfirmEmailRecovery(t.Context(), EmailRecoveryConfirmInput{
		Token:       token,
		NewPassword: spacedPassword,
	})
	if err != nil || confirmRes.Account != "readonly" || confirmRes.RestoredEmail != "email2@example.test" || !confirmRes.TOTPReset || confirmRes.FrozenUntil <= now {
		t.Fatalf("confirm recovery = %#v, %v", confirmRes, err)
	}
	var storedHash string
	if err := store.DB.QueryRow(t.Context(), `SELECT password_hash FROM t_user_security WHERE user_id=3`).Scan(&storedHash); err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword(storedHash, spacedPassword) || VerifyPassword(storedHash, "RecoveredPass123!") {
		t.Fatal("password edge spaces were not preserved")
	}
}
