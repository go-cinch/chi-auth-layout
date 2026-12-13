package auth

import (
	"bytes"
	"context"
	"crypto/cipher"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/auditctx"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/modules/dictionary"
)

const (
	SecurityFrozenUntilMetadataKey      = "security_frozen_until"
	securityFrozenSQL                   = "(s.frozen_until IS NOT NULL AND s.frozen_until > " + db.NowMSExpr + ")"
	emailRecoveryCredentialType         = "email-recovery+jwe"
	challengePurposeEmailRecovery       = "email_recovery"
	defaultEmailRecoveryTTL             = 30 * 24 * time.Hour
	defaultEmailRecoveryFreeze          = 7 * 24 * time.Hour
	defaultEmailRecoveryRateWindow      = 5 * time.Minute
	defaultEmailRecoveryRateMaxAttempts = int64(10)
	emailRecoveryRateKeyPrefix          = "email-recovery:ip:"
)

var (
	ErrEmailRecoveryInvalid            = apperror.New("AUTH_EMAIL_RECOVERY_INVALID", "this recovery link is invalid or has expired")
	ErrEmailRecoveryConflict           = apperror.New("AUTH_EMAIL_RECOVERY_CONFLICT", "this email address is currently in use by another account")
	ErrEmailRecoveryAccountUnavailable = apperror.New("AUTH_EMAIL_RECOVERY_ACCOUNT_UNAVAILABLE", "this account is currently unavailable for email recovery")
	ErrEmailChangeFrozen               = apperror.New("AUTH_EMAIL_CHANGE_FROZEN", "email changes are temporarily locked following a recent recovery")
	ErrEmailRecoveryUnavailable        = apperror.New("AUTH_EMAIL_RECOVERY_UNAVAILABLE", "email recovery is currently unavailable")
)

type EmailRecoveryInspectInput struct {
	Token string `json:"token"`
}

type EmailRecoveryInspectResult struct {
	Status           string                              `json:"status"`
	Action           string                              `json:"action,omitempty"`
	Account          string                              `json:"account,omitempty"`
	RestoreEmail     string                              `json:"restore_email,omitempty"`
	CurrentEmail     string                              `json:"current_email,omitempty"`
	OccurredAt       int64                               `json:"occurred_at,omitempty"`
	ExpiredAt        int64                               `json:"expired_at,omitempty"`
	FreezeDurationMs int64                               `json:"freeze_duration_ms,omitempty"`
	Language         string                              `json:"language,omitempty"`
	UIPreferences    map[string]dictionary.UIPreferences `json:"ui_preferences,omitempty"`
}

type EmailRecoveryConfirmInput struct {
	ChallengeID string `json:"challenge_id"`
	Token       string `json:"token"`
	NewPassword string `json:"new_password"`
}

type EmailRecoveryConfirmResult struct {
	Account       string `json:"account"`
	RestoredEmail string `json:"restored_email"`
	FrozenUntil   int64  `json:"frozen_until"`
	TOTPReset     bool   `json:"totp_reset"`
}

type emailRecoveryDeliveryPayload struct {
	Version  int    `json:"version"`
	Token    string `json:"token"`
	NewEmail string `json:"new_email,omitempty"`
}

type emailRecoveryRateWindow struct {
	count     int64
	expiredAt time.Time
}

func (m *Module) allowEmailRecoveryAttempt(ctx context.Context, ip string) error {
	window := defaultEmailRecoveryRateWindow
	maxAttempts := defaultEmailRecoveryRateMaxAttempts
	if m.verification != nil {
		if m.verification.config.RateLimitWindow > 0 {
			window = m.verification.config.RateLimitWindow
		}
		if m.verification.config.RateLimitMaxAttempts > 0 {
			maxAttempts = m.verification.config.RateLimitMaxAttempts
		}
	}
	ip = strings.TrimSpace(ip)
	if ip == "" {
		ip = "unknown"
	}
	key := emailRecoveryRateKeyPrefix + ip
	if m.verification != nil && m.verification.state != nil {
		allowed, err := m.verification.state.Attempt(ctx, key, window, maxAttempts)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrVerificationRateLimited
		}
		return nil
	}
	now := time.Now()
	m.emailRecoveryRateMu.Lock()
	defer m.emailRecoveryRateMu.Unlock()
	if m.emailRecoveryRateWindows == nil {
		m.emailRecoveryRateWindows = make(map[string]emailRecoveryRateWindow)
	}
	for existingKey, existing := range m.emailRecoveryRateWindows {
		if !existing.expiredAt.After(now) {
			delete(m.emailRecoveryRateWindows, existingKey)
		}
	}
	entry, ok := m.emailRecoveryRateWindows[key]
	if !ok || !entry.expiredAt.After(now) {
		entry = emailRecoveryRateWindow{expiredAt: now.Add(window)}
	}
	entry.count++
	m.emailRecoveryRateWindows[key] = entry
	if entry.count > maxAttempts {
		return ErrVerificationRateLimited
	}
	return nil
}

func (c *Credentials) EmailRecoveryChallenge(ctx context.Context) (*CredentialChallenge, error) {
	return c.challenge(ctx, emailRecoveryCredentialType, 0)
}

func (c *Credentials) OpenEmailRecovery(ctx context.Context, input EncryptedLoginInput) (EmailRecoveryConfirmInput, error) {
	challengeID := strings.TrimSpace(input.ChallengeID)
	raw, err := c.decrypt(challengeID, input.Credential, emailRecoveryCredentialType, ErrInvalidCredential)
	if err != nil {
		return EmailRecoveryConfirmInput{}, err
	}
	var payload EmailRecoveryConfirmInput
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return EmailRecoveryConfirmInput{}, ErrInvalidCredential
	}
	if decoder.Decode(new(any)) != io.EOF || subtle.ConstantTimeCompare([]byte(payload.ChallengeID), []byte(challengeID)) != 1 {
		return EmailRecoveryConfirmInput{}, ErrInvalidCredential
	}
	if err := c.consumeChallenge(ctx, challengeID, emailRecoveryCredentialType, 0, ErrInvalidCredential); err != nil {
		return EmailRecoveryConfirmInput{}, err
	}
	return payload, nil
}

func (e *EmailCodes) SetRecoveryCipher(aead cipher.AEAD) {
	e.recoveryCipher = aead
}

func (e *EmailCodes) recoveryAEAD() (cipher.AEAD, error) {
	if e.recoveryCipher == nil {
		return nil, ErrEmailUnavailable
	}
	return e.recoveryCipher, nil
}

func (e *EmailCodes) recoveryEnabled() bool {
	return e != nil && e.config.RecoveryURL != "" && e.sender.Ready()
}

func (e *EmailCodes) recoveryTTL() time.Duration {
	if e != nil && e.config.RecoveryTTL > 0 {
		return e.config.RecoveryTTL
	}
	return defaultEmailRecoveryTTL
}

func (e *EmailCodes) recoveryFreezeDuration() time.Duration {
	if e != nil && e.config.RecoveryFreezeDuration > 0 {
		return e.config.RecoveryFreezeDuration
	}
	return defaultEmailRecoveryFreeze
}

func emailRecoveryTokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

type sealedRecoveryDetail struct {
	Sealed string `json:"sealed"`
}

type emailRecoveredDetail struct {
	RestoredEmail string `json:"restored_email"`
}

func encodeEmailRecoveredDetail(masked string) (string, error) {
	raw, err := json.Marshal(emailRecoveredDetail{RestoredEmail: masked})
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func decodeEmailRecoveredDetail(detail string) string {
	var parsed emailRecoveredDetail
	if json.Unmarshal([]byte(detail), &parsed) == nil {
		return parsed.RestoredEmail
	}
	return ""
}

func (e *EmailCodes) sealRecoveryPayload(verificationID string, payload emailRecoveryDeliveryPayload) (string, error) {
	aead, err := e.recoveryAEAD()
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	sealed, err := sealVerification(aead, string(raw), "email-recovery:"+verificationID)
	if err != nil {
		return "", err
	}
	wrapped, err := json.Marshal(sealedRecoveryDetail{Sealed: sealed})
	if err != nil {
		return "", err
	}
	return string(wrapped), nil
}

func (e *EmailCodes) openRecoveryPayload(verificationID, detail string) (emailRecoveryDeliveryPayload, error) {
	var payload emailRecoveryDeliveryPayload
	var envelope sealedRecoveryDetail
	if err := json.Unmarshal([]byte(detail), &envelope); err != nil || envelope.Sealed == "" {
		return payload, ErrEmailUnavailable
	}
	aead, err := e.recoveryAEAD()
	if err != nil {
		return payload, err
	}
	plain, err := openVerification(aead, envelope.Sealed, "email-recovery:"+verificationID)
	if err != nil {
		return payload, err
	}
	if err := json.Unmarshal([]byte(plain), &payload); err != nil || payload.Version != 1 || !validSessionID(payload.Token) {
		return payload, ErrEmailUnavailable
	}
	return payload, nil
}

// resolveCircularEmailReturn invalidates intermediate active recovery records
// when a user verifies and binds/rebinds back to an earlier displaced email.
// Upstream records strictly before that earliest match remain intact.
func (m *Module) resolveCircularEmailReturn(ctx context.Context, userID int64, targetEmail string) (bool, error) {
	if m.emailCodes == nil || !m.emailCodes.recoveryEnabled() {
		return false, nil
	}
	var earliestID int64
	err := m.store.SQL(ctx).QueryRow(ctx, `SELECT id FROM t_auth_email_recovery
		WHERE user_id = $1 AND old_email = $2 AND status = 1 AND expired_at > `+db.NowMSExpr+`
		ORDER BY id ASC LIMIT 1`, userID, targetEmail).Scan(&earliestID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, err = m.store.SQL(ctx).Exec(ctx, `UPDATE t_auth_email_recovery
		SET status = 3, updated_at = `+db.NowMSExpr+`
		WHERE user_id = $1 AND id >= $2 AND status = 1`, userID, earliestID)
	return true, err
}

// createEmailRecovery inserts one linear recovery record and queues the
// corresponding recovery email inside the caller's transaction.
func (m *Module) createEmailRecovery(ctx context.Context, userID, credentialVersion int64, action, oldEmail, newEmail string) error {
	e := m.emailCodes
	if e == nil || !e.recoveryEnabled() {
		return nil
	}
	token, err := randomSessionValue()
	if err != nil {
		return err
	}
	var nullableNew any
	if newEmail != "" {
		nullableNew = newEmail
	}
	actionCode, ok := emailRecoveryActionCode(action)
	if !ok {
		return ErrInvalid
	}
	var createdAt, expiredAt int64
	err = m.store.SQL(ctx).QueryRow(ctx, `INSERT INTO t_auth_email_recovery
		(user_id, action, old_email, new_email, token_hash, status, expired_at)
		VALUES ($1, $2, $3, $4, $5, 1, `+db.NowMSExpr+` + $6)
		RETURNING created_at, expired_at`,
		userID, actionCode, oldEmail, nullableNew, emailRecoveryTokenHash(token), e.recoveryTTL().Milliseconds()).Scan(&createdAt, &expiredAt)
	if err != nil {
		return err
	}
	purposeCode := emailPurposeEmailUnlinkRecovery
	if action == "change" {
		purposeCode = emailPurposeEmailChangeRecovery
	}
	ticketID, err := randomSessionValue()
	if err != nil {
		return err
	}
	detail, err := e.sealRecoveryPayload(ticketID, emailRecoveryDeliveryPayload{
		Version:  1,
		Token:    token,
		NewEmail: maskedEmail(newEmail),
	})
	if err != nil {
		return err
	}
	return e.loadAndInsertSealedEmail(ctx, outboxEnvelope{
		ticketID:          ticketID,
		userID:            userID,
		purposeCode:       purposeCode,
		recipient:         oldEmail,
		credentialVersion: credentialVersion,
		createdAt:         createdAt,
		expiredAt:         expiredAt,
		detail:            detail,
	})
}

func (e *EmailCodes) emailRecoveredNotice(ctx context.Context, uid, version int64, address string) error {
	id, err := randomSessionValue()
	if err != nil {
		return err
	}
	detail, err := encodeEmailRecoveredDetail(maskedEmail(address))
	if err != nil {
		return err
	}
	return e.loadAndInsertSealedEmail(ctx, outboxEnvelope{
		ticketID:          id,
		userID:            uid,
		purposeCode:       emailPurposeEmailRecovered,
		recipient:         address,
		credentialVersion: version,
		ttl:               24 * time.Hour,
		detail:            detail,
	})
}

func (m *Module) InspectEmailRecovery(ctx context.Context, token string, clients ...string) (*EmailRecoveryInspectResult, error) {
	if m.emailCodes == nil || !m.emailCodes.sender.Ready() {
		return nil, ErrEmailRecoveryUnavailable
	}
	token = strings.TrimSpace(token)
	if !validSessionID(token) {
		return &EmailRecoveryInspectResult{Status: "invalid"}, nil
	}
	client := ""
	if len(clients) > 0 {
		client = strings.TrimSpace(clients[0])
	}
	var (
		action, oldEmail, status, username, currentEmail, language string
		createdAt, expiredAt                                       int64
		expired                                                    bool
		rawUIPreferences                                           []byte
	)
	err := m.store.SQL(ctx).QueryRow(ctx, `SELECT r.action, r.old_email, r.status, r.created_at, r.expired_at, (r.expired_at <= `+db.NowMSExpr+`), u.username, COALESCE(u.email, ''),
		COALESCE(u.metadata->>'language', ''),
		COALESCE(u.metadata->'ui_preferences', '{}'::jsonb)
		FROM t_auth_email_recovery r
		JOIN t_user u ON u.id = r.user_id
		WHERE r.token_hash = $1`, emailRecoveryTokenHash(token)).Scan(
		scanEmailRecoveryAction(&action), &oldEmail, scanEmailRecoveryStatus(&status), &createdAt, &expiredAt, &expired, &username, &currentEmail, &language, &rawUIPreferences,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return &EmailRecoveryInspectResult{Status: "invalid"}, nil
	}
	if err != nil {
		return nil, err
	}
	viewStatus := status
	if status == "active" && expired {
		viewStatus = "expired"
	}
	result := &EmailRecoveryInspectResult{
		Status: viewStatus,
	}
	if viewStatus == "active" {
		result.Action = action
		result.Account = username
		result.RestoreEmail = oldEmail
		result.CurrentEmail = currentEmail
		result.OccurredAt = createdAt
		result.ExpiredAt = expiredAt
		result.FreezeDurationMs = m.emailCodes.recoveryFreezeDuration().Milliseconds()
		result.Language = language
		result.UIPreferences = m.resolveInspectUIPreferences(ctx, client, rawUIPreferences)
	}
	return result, nil
}

func (m *Module) resolveInspectUIPreferences(ctx context.Context, client string, rawUIPreferences []byte) map[string]dictionary.UIPreferences {
	if client == "" || !dictionary.SupportsPreferenceClient(client) {
		return nil
	}
	var allOverrides map[string]dictionary.UIPreferences
	_ = json.Unmarshal(rawUIPreferences, &allOverrides)
	overrides := allOverrides[client]
	if m.uiPreferenceSource != nil {
		if defaults, prefErr := m.uiDefaults(ctx, client); prefErr == nil {
			return map[string]dictionary.UIPreferences{
				client: dictionary.MergeUIPreferences(defaults, overrides, client),
			}
		}
	}
	if len(overrides) > 0 {
		return map[string]dictionary.UIPreferences{client: overrides}
	}
	return nil
}

func (m *Module) ConfirmEmailRecovery(ctx context.Context, input EmailRecoveryConfirmInput) (*EmailRecoveryConfirmResult, error) {
	if m.emailCodes == nil || !m.emailCodes.sender.Ready() {
		return nil, ErrEmailRecoveryUnavailable
	}
	token := strings.TrimSpace(input.Token)
	if !validSessionID(token) {
		return nil, ErrEmailRecoveryInvalid
	}
	if strings.TrimSpace(input.NewPassword) == "" {
		return nil, ErrInvalidPasswordReset
	}
	passwordHash, err := HashPassword(input.NewPassword)
	if err != nil {
		return nil, err
	}
	tokenHash := emailRecoveryTokenHash(token)
	var (
		userID      int64
		prevVersion int64
		username    string
		result      *EmailRecoveryConfirmResult
	)
	err = m.store.Tx(ctx, func(txCtx context.Context) error {
		conn := m.store.SQL(txCtx)
		var (
			recID, expiredAt, now  int64
			oldEmail               string
			prevEmail, currentHash string
			recStatus, userStatus  int16
			totpEverBound          bool
		)
		// Lock the owning user and security row before the recovery record to match all other auth transactions,
		// keeping foreign-key checks used by concurrent challenge delivery compatible.
		err := conn.QueryRow(txCtx, `SELECT u.id, u.username, COALESCE(u.email, ''), s.password_hash, s.credential_version, u.status, s.totp_ever_bound
			FROM t_auth_email_recovery r
			JOIN t_user u ON u.id = r.user_id
			JOIN t_user_security s ON s.user_id = u.id
			WHERE r.token_hash = $1
			FOR NO KEY UPDATE OF u, s`, tokenHash).Scan(&userID, &username, &prevEmail, &currentHash, &prevVersion, &userStatus, &totpEverBound)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrEmailRecoveryInvalid
		}
		if err != nil {
			return err
		}
		err = conn.QueryRow(txCtx, `SELECT id, old_email, status, expired_at, `+db.NowMSExpr+`
			FROM t_auth_email_recovery
			WHERE token_hash = $1
			FOR UPDATE`, tokenHash).Scan(&recID, &oldEmail, &recStatus, &expiredAt, &now)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrEmailRecoveryInvalid
		}
		if err != nil {
			return err
		}
		if recStatus != emailRecoveryStatusActive || expiredAt <= now {
			return ErrEmailRecoveryInvalid
		}
		if userStatus == userStatusLocked {
			unlocked, unlockErr := m.unlockExpiredUser(txCtx, userID)
			if unlockErr != nil {
				return unlockErr
			}
			if unlocked {
				userStatus = userStatusActive
			}
		}
		if userStatus != userStatusActive {
			return ErrEmailRecoveryAccountUnavailable
		}
		if VerifyPassword(currentHash, input.NewPassword) {
			return ErrSamePassword
		}
		var hadTOTP bool
		if err := conn.QueryRow(txCtx, `SELECT EXISTS (SELECT 1 FROM t_user_totp WHERE user_id = $1)`, userID).Scan(&hadTOTP); err != nil {
			return err
		}
		if _, err := conn.Exec(txCtx, `DELETE FROM t_user_recovery_code WHERE user_id = $1`, userID); err != nil {
			return err
		}
		if _, err := conn.Exec(txCtx, `DELETE FROM t_user_totp WHERE user_id = $1`, userID); err != nil {
			return err
		}
		totpPending := hadTOTP || totpEverBound
		frozenUntil := now + m.emailCodes.recoveryFreezeDuration().Milliseconds()
		_, err = conn.Exec(txCtx, `WITH updated_user AS (
			UPDATE t_user
			SET email = $1,
			    email_verified_at = $2,
			    updated_at = $2
			WHERE id = $7
			RETURNING id
		)
		UPDATE t_user_security AS s
		SET password_hash = $3,
		    credential_version = s.credential_version + 1,
		    password_fail_count = 0,
		    password_change_fail_count = 0,
		    password_reset_by_admin = FALSE,
		    totp_ever_bound = CASE WHEN $4 THEN TRUE ELSE s.totp_ever_bound END,
		    totp_recovery_pending = CASE WHEN $5 THEN TRUE ELSE s.totp_recovery_pending END,
		    frozen_until = $6,
		    updated_at = $2
		FROM updated_user AS u
		WHERE s.user_id = u.id`,
			oldEmail, now, string(passwordHash), hadTOTP, totpPending, frozenUntil, userID)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return ErrEmailRecoveryConflict
			}
			return err
		}
		if _, err := conn.Exec(txCtx, `UPDATE t_auth_email_recovery
			SET status = 2, updated_at = $2
			WHERE id = $1`, recID, now); err != nil {
			return err
		}
		// Invalidate strictly downstream records (id > recID); preserve upstream records (id < recID).
		if _, err := conn.Exec(txCtx, `UPDATE t_auth_email_recovery
			SET status = 3, updated_at = $3
			WHERE user_id = $1 AND id > $2 AND status = 1`, userID, recID, now); err != nil {
			return err
		}
		if _, err := conn.Exec(txCtx, `WITH doomed_challenges AS (
			SELECT id FROM t_auth_email_challenge
			WHERE user_id = $1 AND NOT consumed
			ORDER BY id FOR UPDATE
		), superseded AS (
			UPDATE t_auth_email_challenge c
			SET consumed = TRUE, updated_at = $2
			FROM doomed_challenges dc
			WHERE c.id = dc.id
			RETURNING c.id
		), doomed_outbox AS (
			SELECT id FROM t_auth_email_outbox
			WHERE user_id = $1 AND status = 1
			  AND (challenge_id IN (SELECT id FROM superseded) OR purpose IN (8, 9, 10, 11))
			ORDER BY id FOR UPDATE
		)
		UPDATE t_auth_email_outbox o
		SET status = 3, updated_at = $2
		FROM doomed_outbox dox
		WHERE o.id = dox.id`, userID, now); err != nil {
			return err
		}
		nextVersion := prevVersion + 1
		if err := m.emailCodes.emailRecoveredNotice(txCtx, userID, nextVersion, oldEmail); err != nil {
			return err
		}
		if prevEmail != "" && !strings.EqualFold(prevEmail, oldEmail) {
			if err := m.emailCodes.unlinkNotice(txCtx, userID, nextVersion, prevEmail); err != nil {
				return err
			}
		}
		result = &EmailRecoveryConfirmResult{
			Account:       username,
			RestoredEmail: oldEmail,
			FrozenUntil:   frozenUntil,
			TOTPReset:     hadTOTP,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if m.passwordGuard != nil {
		_ = m.passwordGuard.Clear(ctx, userID)
	}
	m.resetPasswordLoginBurst(ctx, userID, prevVersion)
	auditctx.Identity(ctx, userID, username)
	auditctx.ResourceOperation(ctx, "confirm_email_recovery", strconv.FormatInt(userID, 10))
	return result, nil
}
