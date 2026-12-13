package auth

import (
	"bytes"
	"context"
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
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/infra/db"
)

const (
	emailChangeVerifyCredentialType = "email-change-verify+jwe"
	emailChangeCredentialType       = "email-change+jwe"
	emailChangeTicketPrefix         = "email-change:"
	emailChangeTicketTTL            = 10 * time.Minute
)

var emailChangeTicketMemoryCapacity = 10000

var (
	ErrEmailNotBound                 = apperror.New("AUTH_EMAIL_NOT_BOUND", "bind an email before changing it")
	ErrEmailSame                     = apperror.New("AUTH_EMAIL_SAME", "new email must differ from current email")
	ErrEmailChangeTokenInvalid       = apperror.New("AUTH_EMAIL_CHANGE_TOKEN_INVALID", "email change verification has expired; verify again")
	ErrEmailChangeThrottled          = apperror.New("AUTH_EMAIL_CHANGE_THROTTLED", "too many password attempts; try again later")
	ErrEmailChangePasswordDisallowed = apperror.New("AUTH_EMAIL_CHANGE_PASSWORD_DISALLOWED", "use your authenticator or current email to verify")
)

type EmailChangeVerifyInput struct {
	ChallengeID string `json:"challenge_id,omitempty"`
	Credential  string `json:"credential,omitempty"`
}

type EmailChangeVerifyResult struct {
	ChangeToken string `json:"change_token"`
	ExpiredAt   int64  `json:"expired_at"`
}

type EmailChangeCodeInput struct {
	ChangeToken string `json:"change_token"`
	BrowserUUID string `json:"browser_uuid"`
	Email       string `json:"email"`
}

type EmailChangeInput struct {
	ChallengeID      string `json:"challenge_id"`
	ChangeToken      string `json:"change_token"`
	Email            string `json:"email"`
	BrowserUUID      string `json:"browser_uuid"`
	VerificationID   string `json:"verification_id"`
	VerificationCode string `json:"verification_code"`
}

type emailChangeTicket struct {
	UserID            int64  `json:"user_id"`
	SessionID         string `json:"session_id"`
	CredentialVersion int64  `json:"credential_version"`
	Method            string `json:"method"`
	VerifiedAt        int64  `json:"verified_at"`
	ExpiredAt         int64  `json:"expired_at"`
}

func (c *Credentials) EmailChangeVerifyChallenge(ctx context.Context, userID int64) (*CredentialChallenge, error) {
	return c.challenge(ctx, emailChangeVerifyCredentialType, userID)
}

func (c *Credentials) OpenEmailChangeVerifyPassword(ctx context.Context, userID int64, input EmailChangeVerifyInput) (string, error) {
	plaintext, err := c.decrypt(input.ChallengeID, input.Credential, emailChangeVerifyCredentialType, ErrInvalidCredential)
	if err != nil {
		return "", err
	}
	payload, err := decodeRegistrationPasswordCredential(plaintext)
	if err != nil || subtle.ConstantTimeCompare([]byte(payload.ChallengeID), []byte(input.ChallengeID)) != 1 {
		return "", ErrInvalidCredential
	}
	if err := c.consumeChallenge(ctx, input.ChallengeID, emailChangeVerifyCredentialType, userID, ErrInvalidCredential); err != nil {
		return "", err
	}
	return payload.Password, nil
}

func (c *Credentials) EmailChangeChallenge(ctx context.Context, userID int64) (*CredentialChallenge, error) {
	return c.challenge(ctx, emailChangeCredentialType, userID)
}

func (c *Credentials) OpenEmailChange(ctx context.Context, userID int64, input EncryptedLoginInput) (EmailChangeInput, error) {
	raw, err := c.decrypt(input.ChallengeID, input.Credential, emailChangeCredentialType, ErrInvalidCredential)
	if err != nil {
		return EmailChangeInput{}, err
	}
	var payload EmailChangeInput
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return payload, ErrInvalidCredential
	}
	if decoder.Decode(new(any)) != io.EOF || payload.ChallengeID != input.ChallengeID {
		return payload, ErrInvalidCredential
	}
	if err := c.consumeChallenge(ctx, input.ChallengeID, emailChangeCredentialType, userID, ErrInvalidCredential); err != nil {
		return payload, err
	}
	return payload, nil
}

func (m *Module) emailChangeTicketKey(token string) string {
	return emailChangeTicketPrefix + m.emailCodes.digest("email-change-ticket", token)
}

func emailChangeSessionKey(userID int64, sessionID string) string {
	return strconv.FormatInt(userID, 10) + ":" + sessionID
}

func (m *Module) deleteMemoryEmailChangeTicketLocked(key string) {
	existing, ok := m.emailChangeTickets[key]
	if !ok {
		return
	}
	delete(m.emailChangeTickets, key)
	sessionKey := emailChangeSessionKey(existing.UserID, existing.SessionID)
	if m.emailChangeSessions[sessionKey] == key {
		delete(m.emailChangeSessions, sessionKey)
	}
}

func (m *Module) putEmailChangeTicket(ctx context.Context, token string, ticket emailChangeTicket) error {
	if m.verification != nil && m.verification.cipher != nil && m.verification.state != nil {
		return m.verification.put(ctx, m.emailChangeTicketKey(token), ticket, emailChangeTicketTTL)
	}
	now := time.Now().UnixMilli()
	key := m.emailChangeTicketKey(token)
	sessionKey := emailChangeSessionKey(ticket.UserID, ticket.SessionID)
	m.emailChangeMu.Lock()
	defer m.emailChangeMu.Unlock()
	if m.emailChangeTickets == nil {
		m.emailChangeTickets = make(map[string]emailChangeTicket)
		m.emailChangeSessions = make(map[string]string)
	}
	if prevKey, ok := m.emailChangeSessions[sessionKey]; ok {
		m.deleteMemoryEmailChangeTicketLocked(prevKey)
	}
	if len(m.emailChangeTickets) >= emailChangeTicketMemoryCapacity {
		for k, existing := range m.emailChangeTickets {
			if existing.ExpiredAt <= now {
				m.deleteMemoryEmailChangeTicketLocked(k)
			}
		}
		if len(m.emailChangeTickets) >= emailChangeTicketMemoryCapacity {
			return ErrEmailUnavailable
		}
	}
	m.emailChangeTickets[key] = ticket
	m.emailChangeSessions[sessionKey] = key
	return nil
}

func (m *Module) getEmailChangeTicket(ctx context.Context, token string, identity authn.Identity) (emailChangeTicket, error) {
	if !validSessionID(token) {
		return emailChangeTicket{}, ErrEmailChangeTokenInvalid
	}
	key := m.emailChangeTicketKey(token)
	now := time.Now().UnixMilli()
	var ticket emailChangeTicket
	if m.verification != nil && m.verification.cipher != nil && m.verification.state != nil {
		err := m.verification.get(ctx, key, &ticket, false)
		if errors.Is(err, ErrVerificationInvalid) {
			return emailChangeTicket{}, ErrEmailChangeTokenInvalid
		}
		if err != nil {
			return emailChangeTicket{}, err
		}
	} else {
		m.emailChangeMu.Lock()
		var ok bool
		ticket, ok = m.emailChangeTickets[key]
		if ok && ticket.ExpiredAt <= now {
			m.deleteMemoryEmailChangeTicketLocked(key)
			ok = false
		}
		m.emailChangeMu.Unlock()
		if !ok {
			return emailChangeTicket{}, ErrEmailChangeTokenInvalid
		}
	}
	if ticket.UserID != identity.UserID || ticket.SessionID != identity.SessionID || ticket.CredentialVersion != identity.CredentialVersion || ticket.ExpiredAt <= now {
		return emailChangeTicket{}, ErrEmailChangeTokenInvalid
	}
	return ticket, nil
}

func (m *Module) deleteEmailChangeTicket(ctx context.Context, token string) {
	if !validSessionID(token) || m.emailCodes == nil {
		return
	}
	key := m.emailChangeTicketKey(token)
	if m.verification != nil && m.verification.state != nil {
		_, _ = m.verification.state.Take(ctx, key)
		return
	}
	m.emailChangeMu.Lock()
	m.deleteMemoryEmailChangeTicketLocked(key)
	m.emailChangeMu.Unlock()
}

func (m *Module) validSensitiveGrant(ctx context.Context, identity authn.Identity) (*SensitiveProof, error) {
	if m.verification == nil || m.verification.cipher == nil || (!m.totpEnabled() && !m.sensitiveEmailEnabled()) {
		return nil, ErrStepUpRequired
	}
	proof, err := m.verification.proof(ctx, identity)
	if err != nil {
		return nil, err
	}
	if proof.EmailBinding != "" {
		if !m.sensitiveEmailEnabled() {
			return nil, ErrStepUpRequired
		}
		email, err := m.sensitiveEmail(ctx, identity, false)
		if err != nil {
			return nil, err
		}
		if email == "" || m.emailCodes.digest("sensitive-binding", email) != proof.EmailBinding {
			return nil, ErrStepUpRequired
		}
		return proof, nil
	}
	totpAvailable, err := m.availableTOTP(ctx, identity)
	if err != nil {
		return nil, err
	}
	if !totpAvailable {
		return nil, ErrStepUpRequired
	}
	return proof, nil
}

func (m *Module) emailChangeStatus(ctx context.Context, identity authn.Identity, q StatusQuery, result *StatusResult) error {
	if m.emailCodes == nil {
		return ErrEmailUnavailable
	}
	if q.Fields.Has("methods") {
		methods, err := m.sensitiveMethods(ctx, identity)
		if err != nil {
			return err
		}
		if methods.TOTP {
			methods.Fallback = "totp"
		} else {
			methods.Fallback = "password"
		}
		result.Methods = methods
	}
	if q.Fields.Has("grant") {
		result.Grant = &StatusGrant{}
		proof, err := m.validSensitiveGrant(ctx, identity)
		if err != nil && !errors.Is(err, ErrStepUpRequired) {
			return err
		}
		if err == nil && proof != nil {
			result.Grant.ExpiredAt = proof.ExpiredAt
		}
	}
	if q.Fields.Has("email_code") {
		if q.Identifier == "" {
			return m.setMailboxCooldown(ctx, "", q, result)
		}
		email, _ := normalizeEmail(q.Identifier)
		state, err := m.emailCodes.Status(ctx, q.BrowserUUID, q.IP, "email_change", email, identity.UserID)
		if err != nil {
			return err
		}
		result.setEmailCode(state)
	}
	return nil
}

func (m *Module) VerifyEmailChange(ctx context.Context, input EmailChangeVerifyInput, totpHeaders, stepUpChallenges, stepUpCredentials []string) (*EmailChangeVerifyResult, error) {
	if m.emailCodes == nil {
		return nil, ErrEmailUnavailable
	}
	identity, ok := authn.FromContext(ctx)
	if !ok {
		return nil, ErrUnauthorized
	}
	if identity.PasswordResetRequired {
		return nil, authn.ErrPasswordResetRequired
	}
	if required, err := m.totpEnrollmentRequired(ctx, identity); err != nil {
		return nil, err
	} else if required {
		return nil, ErrTOTPEnrollmentRequired
	}
	var currentEmail string
	var frozen bool
	err := m.store.SQL(ctx).QueryRow(ctx, `SELECT COALESCE(CASE WHEN u.email_verified_at IS NOT NULL THEN u.email END, ''), `+securityFrozenSQL+` FROM t_user AS u JOIN t_user_security AS s ON s.user_id = u.id WHERE u.id=$1 AND s.credential_version=$2 AND u.status=$3`, identity.UserID, identity.CredentialVersion, userStatusActive).Scan(&currentEmail, &frozen)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	if frozen {
		return nil, ErrEmailChangeFrozen
	}
	if currentEmail == "" {
		return nil, ErrEmailNotBound
	}
	hasTOTP := len(totpHeaders) > 0
	hasStepUp := len(stepUpChallenges) > 0 || len(stepUpCredentials) > 0
	hasPassword := strings.TrimSpace(input.ChallengeID) != "" || strings.TrimSpace(input.Credential) != ""
	modes := 0
	if hasTOTP {
		modes++
	}
	if hasStepUp {
		modes++
	}
	if hasPassword {
		modes++
	}
	if modes > 1 {
		return nil, ErrInvalidCredential
	}
	var method string
	switch {
	case hasTOTP:
		if len(totpHeaders) != 1 || !validSensitiveCode(totpHeaders[0]) {
			return nil, ErrVerificationInvalid
		}
		if _, err := m.VerifySensitiveTOTP(ctx, totpHeaders[0]); err != nil {
			return nil, err
		}
		method = "totp"
	case hasStepUp:
		if len(stepUpChallenges) != 1 || len(stepUpCredentials) != 1 {
			return nil, ErrVerificationInvalid
		}
		if err := m.verifySensitiveCredential(ctx, stepUpChallenges[0], stepUpCredentials[0]); err != nil {
			return nil, err
		}
		method = "email"
	case hasPassword:
		totpBound, err := m.availableTOTP(ctx, identity)
		if err != nil {
			return nil, err
		}
		if totpBound {
			return nil, ErrEmailChangePasswordDisallowed
		}
		password, err := m.credentials.OpenEmailChangeVerifyPassword(ctx, identity.UserID, input)
		if err != nil {
			return nil, err
		}
		persistLock := false
		clearPasswordGuard := false
		err = m.store.Tx(ctx, func(tx context.Context) error {
			var hash string
			var version, loginCount int64
			var status int16
			var email string
			err := m.store.SQL(tx).QueryRow(tx, `SELECT s.password_hash, COALESCE(u.email, ''), s.credential_version, s.login_count, u.status FROM t_user AS u JOIN t_user_security AS s ON s.user_id = u.id WHERE u.id = $1 AND u.code = $2 FOR NO KEY UPDATE OF u, s`, identity.UserID, identity.Code).Scan(&hash, &email, &version, &loginCount, &status)
			if errors.Is(err, pgx.ErrNoRows) || version != identity.CredentialVersion || status != userStatusActive {
				return ErrUnauthorized
			}
			if err != nil {
				return err
			}
			if loginCount == 0 {
				return authn.ErrPasswordResetRequired
			}
			if email == "" {
				return ErrEmailNotBound
			}
			if m.passwordGuard != nil {
				locked, err := m.passwordChangeLocked(tx, identity)
				if err != nil {
					return err
				}
				if locked {
					return ErrEmailChangeThrottled
				}
				count, err := m.passwordGuard.FailureCount(tx, identity.UserID)
				if err != nil {
					return err
				}
				if m.passwordGuard.LockRequired(count) {
					persistLock = true
					return ErrEmailChangeThrottled
				}
			}
			if !VerifyPassword(hash, password) {
				if m.passwordGuard != nil {
					nextCount, recErr := m.passwordGuard.RecordFailure(tx, identity.UserID)
					if recErr != nil {
						return recErr
					}
					if m.passwordGuard.LockRequired(nextCount) {
						persistLock = true
						return ErrEmailChangeThrottled
					}
				}
				return ErrIncorrectPassword
			}
			clearPasswordGuard = m.passwordGuard != nil
			return nil
		})
		if persistLock {
			if lockErr := m.persistPasswordChangeLock(ctx, identity); lockErr != nil {
				return nil, lockErr
			}
			return nil, ErrEmailChangeThrottled
		}
		if err != nil {
			return nil, err
		}
		if clearPasswordGuard {
			_ = m.passwordGuard.Clear(ctx, identity.UserID)
		}
		method = "password"
	default:
		proof, err := m.validSensitiveGrant(ctx, identity)
		if err != nil {
			return nil, err
		}
		auditctx.StepUp(ctx, proof.Fingerprint, proof.VerifiedAt)
		method = "grant"
	}
	token, err := randomSessionValue()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	ticket := emailChangeTicket{
		UserID:            identity.UserID,
		SessionID:         identity.SessionID,
		CredentialVersion: identity.CredentialVersion,
		Method:            method,
		VerifiedAt:        now.UnixMilli(),
		ExpiredAt:         now.Add(emailChangeTicketTTL).UnixMilli(),
	}
	if err := m.putEmailChangeTicket(ctx, token, ticket); err != nil {
		return nil, err
	}
	return &EmailChangeVerifyResult{ChangeToken: token, ExpiredAt: ticket.ExpiredAt}, nil
}

func (m *Module) SendChangeEmailCode(ctx context.Context, input EmailChangeCodeInput, ip string) (*EmailCodeStatus, error) {
	if m.emailCodes == nil {
		return nil, ErrEmailUnavailable
	}
	identity, ok := authn.FromContext(ctx)
	if !ok {
		return nil, ErrUnauthorized
	}
	if _, err := m.getEmailChangeTicket(ctx, input.ChangeToken, identity); err != nil {
		return nil, err
	}
	email, err := normalizeEmail(input.Email)
	if err != nil {
		return nil, err
	}
	var current string
	var frozen bool
	err = m.store.SQL(ctx).QueryRow(ctx, `SELECT COALESCE(u.email, ''), `+securityFrozenSQL+` FROM t_user AS u JOIN t_user_security AS s ON s.user_id = u.id WHERE u.id = $1 AND u.code = $2 AND s.credential_version = $3 AND u.status = $4`, identity.UserID, identity.Code, identity.CredentialVersion, userStatusActive).Scan(&current, &frozen)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	if frozen {
		return nil, ErrEmailChangeFrozen
	}
	if current == "" {
		return nil, ErrEmailNotBound
	}
	if strings.EqualFold(current, email) {
		return nil, ErrEmailSame
	}
	var occupied bool
	err = m.store.SQL(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM t_user WHERE id <> $1 AND (email = $2 OR username = $2)) OR EXISTS (SELECT 1 FROM t_auth_email_recovery WHERE user_id <> $1 AND old_email = $2 AND status = 1 AND expired_at > `+db.NowMSExpr+`)`, identity.UserID, email).Scan(&occupied)
	if err != nil {
		return nil, err
	}
	if occupied {
		return nil, ErrEmailOccupied
	}
	return m.emailCodes.Send(ctx, input.BrowserUUID, ip, "email_change", email, email, identity.UserID, identity.CredentialVersion)
}

func (m *Module) ChangeEmail(ctx context.Context, input EmailChangeInput) (*LoginResult, error) {
	if m.emailCodes == nil {
		return nil, ErrEmailUnavailable
	}
	identity, ok := authn.FromContext(ctx)
	if !ok {
		return nil, ErrUnauthorized
	}
	if _, err := m.getEmailChangeTicket(ctx, input.ChangeToken, identity); err != nil {
		return nil, err
	}
	email, err := normalizeEmail(input.Email)
	if err != nil {
		return nil, err
	}
	session, err := m.sessions.authenticatedSession(ctx, identity)
	if err != nil {
		return nil, err
	}
	var result *LoginResult
	var sessionID string
	valid := false
	err = m.store.Tx(ctx, func(txCtx context.Context) error {
		var current string
		var version, count int64
		var status int16
		var frozen bool
		err := m.store.SQL(txCtx).QueryRow(txCtx, `SELECT COALESCE(u.email, ''), s.credential_version, s.login_count, u.status, `+securityFrozenSQL+` FROM t_user AS u JOIN t_user_security AS s ON s.user_id = u.id WHERE u.id = $1 AND u.code = $2 FOR NO KEY UPDATE OF u, s`, identity.UserID, identity.Code).Scan(&current, &version, &count, &status, &frozen)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUnauthorized
		}
		if err != nil {
			return err
		}
		if version != identity.CredentialVersion || status != userStatusActive {
			return ErrUnauthorized
		}
		if count == 0 {
			return authn.ErrPasswordResetRequired
		}
		if current == "" {
			return ErrEmailNotBound
		}
		if strings.EqualFold(current, email) {
			return ErrEmailSame
		}
		if required, err := m.totpEnrollmentRequired(txCtx, identity); err != nil {
			return err
		} else if required {
			return ErrTOTPEnrollmentRequired
		}
		if frozen {
			return ErrEmailChangeFrozen
		}
		valid, err = m.emailCodes.Consume(txCtx, input.VerificationID, input.BrowserUUID, "email_change", email, email, input.VerificationCode, identity.UserID, version)
		if err != nil || !valid {
			return err
		}
		_, err = m.store.SQL(txCtx).Exec(txCtx, `WITH updated_user AS (
			UPDATE t_user SET email = $1, email_verified_at = `+db.NowMSExpr+`, updated_at = `+db.NowMSExpr+` WHERE id = $2 RETURNING id
		)
		UPDATE t_user_security AS s
		SET credential_version = s.credential_version + 1, updated_at = `+db.NowMSExpr+`
		FROM updated_user AS u
		WHERE s.user_id = u.id`, email, identity.UserID)
		if err != nil {
			var constraint *pgconn.PgError
			if errors.As(err, &constraint) && constraint.Code == "23505" {
				return ErrEmailOccupied
			}
			return err
		}
		if _, err = m.store.SQL(txCtx).Exec(txCtx, `WITH doomed_challenges AS (
			SELECT id FROM t_auth_email_challenge
			WHERE user_id = $1 AND purpose IN (1, 3, 4, 5, 6) AND NOT consumed
			ORDER BY id FOR UPDATE
		), superseded AS (
			UPDATE t_auth_email_challenge c SET consumed = TRUE, updated_at = `+db.NowMSExpr+`
			FROM doomed_challenges dc
			WHERE c.id = dc.id
			RETURNING c.id
		), doomed_outbox AS (
			SELECT id FROM t_auth_email_outbox
			WHERE user_id = $1 AND status = 1
			  AND (challenge_id IN (SELECT id FROM superseded) OR purpose IN (8, 9, 10, 11))
			ORDER BY id FOR UPDATE
		)
		UPDATE t_auth_email_outbox o SET status = 3, updated_at = `+db.NowMSExpr+`
		FROM doomed_outbox dox
		WHERE o.id = dox.id`, identity.UserID); err != nil {
			return err
		}
		if m.emailCodes.recoveryEnabled() {
			circular, err := m.resolveCircularEmailReturn(txCtx, identity.UserID, email)
			if err != nil {
				return err
			}
			if circular {
				if m.sensitiveEmailEnabled() {
					if err = m.emailCodes.unlinkNotice(txCtx, identity.UserID, version, current); err != nil {
						return err
					}
				}
			} else if err = m.createEmailRecovery(txCtx, identity.UserID, version, "change", current, email); err != nil {
				return err
			}
		} else if m.sensitiveEmailEnabled() {
			if err = m.emailCodes.unlinkNotice(txCtx, identity.UserID, version, current); err != nil {
				return err
			}
		}
		if m.sensitiveEmailEnabled() {
			if err = m.emailCodes.emailLinkedNotice(txCtx, identity.UserID); err != nil {
				return err
			}
			if err = m.emailCodes.recordSensitiveOperation(txCtx, identity.UserID, "POST /auth/email/change"); err != nil {
				return err
			}
		}
		identity.CredentialVersion++
		result, sessionID, err = m.issueLoginResult(txCtx, identity, session.RememberMe)
		return err
	})
	if err != nil {
		if sessionID != "" {
			_ = m.sessions.Revoke(context.WithoutCancel(ctx), sessionID)
		}
		return nil, err
	}
	if !valid {
		return nil, ErrEmailInvalid
	}
	m.deleteEmailChangeTicket(ctx, input.ChangeToken)
	if m.passwordGuard != nil {
		_ = m.passwordGuard.Clear(ctx, identity.UserID)
	}
	return result, nil
}
