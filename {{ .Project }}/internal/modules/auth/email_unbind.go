package auth

import (
	"bytes"
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/auditctx"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/modules/dictionary"
)

const unlinkCredentialType = "email-unbind+jwe"

var (
	ErrUnlinkInvalid   = apperror.New("AUTH_UNLINK_INVALID", "this unlink request has expired; start again")
	ErrUnlinkFactor    = apperror.New("AUTH_UNLINK_FACTOR", "link an authenticator before unlinking with a code")
	ErrUnlinkThrottled = apperror.New("AUTH_UNLINK_THROTTLED", "too many password attempts; try again later")
)

func validUnlinkURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || strings.ContainsAny(raw, "\r\n") {
		return false
	}
	// The configured route may be a Vue hash route. The secret is appended as its own fragment.
	if u.Fragment != "" && (!strings.HasPrefix(u.Fragment, "/") || strings.ContainsAny(u.Fragment, "?#")) {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())
}

// A TOTP is carried in X-TOTP-Code. The password fallback uses a JWE.
type EmailUnlinkVerificationInput struct {
	ChallengeID string `json:"challenge_id,omitempty"`
	Credential  string `json:"credential,omitempty"`
}

type EmailUnlinkProof struct {
	ChallengeID      string `json:"challenge_id"`
	Password         string `json:"password,omitempty"`
	VerificationCode string `json:"-"`
}

type EmailUnlinkResult struct {
	AlreadyConfirmed bool `json:"already_confirmed"`
}

type EmailUnlinkInspectResult struct {
	Status        string                              `json:"status"`
	Account       string                              `json:"account,omitempty"`
	Email         string                              `json:"email,omitempty"`
	ExpiredAt     int64                               `json:"expired_at,omitempty"`
	Language      string                              `json:"language,omitempty"`
	UIPreferences map[string]dictionary.UIPreferences `json:"ui_preferences,omitempty"`
}

func (c *Credentials) openUnlink(ctx context.Context, userID int64, input EmailUnlinkVerificationInput, codes []string) (EmailUnlinkProof, error) {
	var proof EmailUnlinkProof
	if len(codes) != 0 {
		if len(codes) != 1 || input.ChallengeID != "" || input.Credential != "" {
			return proof, ErrInvalidCredential
		}
		if !validSensitiveCode(codes[0]) {
			return proof, ErrVerificationInvalid
		}
		return EmailUnlinkProof{VerificationCode: codes[0]}, nil
	}
	if input.ChallengeID == "" || input.Credential == "" {
		return proof, ErrInvalidCredential
	}
	raw, err := c.decrypt(input.ChallengeID, input.Credential, unlinkCredentialType, ErrInvalidCredential)
	if err != nil {
		return proof, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&proof) != nil || decoder.Decode(new(any)) != io.EOF || proof.ChallengeID != input.ChallengeID || proof.Password == "" {
		return proof, ErrInvalidCredential
	}
	return proof, c.consumeChallenge(ctx, input.ChallengeID, unlinkCredentialType, userID, ErrInvalidCredential)
}

type unlinkAccount struct {
	email, fallback string
	frozen          bool
}

func (m *Module) unlinkAccount(ctx context.Context, identity authn.Identity, lock bool) (unlinkAccount, error) {
	var a unlinkAccount
	query := `SELECT COALESCE(u.email,''), CASE WHEN EXISTS(SELECT 1 FROM t_user_totp f WHERE f.user_id=u.id) THEN 'verification' WHEN NOT s.totp_ever_bound THEN 'password' ELSE 'enroll' END, ` + securityFrozenSQL + ` FROM t_user AS u JOIN t_user_security AS s ON s.user_id=u.id WHERE u.id=$1 AND u.code=$2 AND s.credential_version=$3 AND u.status=$4 AND s.login_count>0`
	if lock {
		query += " FOR NO KEY UPDATE OF u"
	}
	err := m.store.SQL(ctx).QueryRow(ctx, query, identity.UserID, identity.Code, identity.CredentialVersion, userStatusActive).Scan(&a.email, &a.fallback, &a.frozen)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, ErrUnauthorized
	}
	return a, err
}

func (m *Module) verifyUnlinkProof(ctx context.Context, identity authn.Identity, proof EmailUnlinkProof) error {
	persistLock := false
	clearPasswordGuard := false
	err := m.store.Tx(ctx, func(tx context.Context) error {
		a, err := m.unlinkAccount(tx, identity, true)
		if err != nil {
			return err
		}
		if a.email == "" {
			return ErrUnlinkInvalid
		}
		if a.frozen {
			return ErrEmailChangeFrozen
		}
		switch a.fallback {
		case "verification":
			if proof.VerificationCode == "" || proof.Password != "" {
				return ErrVerificationInvalid
			}
			if m.verification == nil {
				return ErrVerificationUnavailable
			}
			verifier := m.verification
			if verifier.cipher == nil {
				verifier, err = newVerification(m.store, verifier.state, verifier.config)
				if err != nil {
					return ErrVerificationUnavailable
				}
			}
			if err = verifier.attempt(tx, identity); err != nil {
				return err
			}
			if err = verifier.consumeLockedTOTPCode(tx, identity, proof.VerificationCode); err != nil {
				return err
			}
		case "password":
			if proof.Password == "" || proof.VerificationCode != "" {
				return ErrIncorrectPassword
			}
			if m.passwordGuard != nil {
				locked, err := m.passwordChangeLocked(tx, identity)
				if err != nil {
					return err
				}
				if locked {
					return ErrUnlinkThrottled
				}
				count, err := m.passwordGuard.FailureCount(tx, identity.UserID)
				if err != nil {
					return err
				}
				if m.passwordGuard.LockRequired(count) {
					persistLock = true
					return ErrUnlinkThrottled
				}
			}
			var hash string
			if err := m.store.SQL(tx).QueryRow(tx, `SELECT password_hash FROM t_user_security WHERE user_id=$1`, identity.UserID).Scan(&hash); err != nil {
				return err
			}
			if !VerifyPassword(hash, proof.Password) {
				if m.passwordGuard != nil {
					nextCount, err := m.passwordGuard.RecordFailure(tx, identity.UserID)
					if err != nil {
						return err
					}
					if m.passwordGuard.LockRequired(nextCount) {
						persistLock = true
						return ErrUnlinkThrottled
					}
				}
				return ErrIncorrectPassword
			}
			clearPasswordGuard = m.passwordGuard != nil
		default:
			return ErrUnlinkFactor
		}
		if err := m.clearBoundEmail(tx, identity.UserID); err != nil {
			return err
		}
		if m.emailCodes != nil && m.emailCodes.recoveryEnabled() {
			return m.createEmailRecovery(tx, identity.UserID, identity.CredentialVersion, "unbind", a.email, "")
		}
		if m.sensitiveEmailEnabled() {
			return m.emailCodes.unlinkNotice(tx, identity.UserID, identity.CredentialVersion, a.email)
		}
		return nil
	})
	if persistLock {
		if lockErr := m.persistPasswordChangeLock(ctx, identity); lockErr != nil {
			return lockErr
		}
		return ErrUnlinkThrottled
	}
	if err != nil {
		return err
	}
	if clearPasswordGuard {
		if clearErr := m.passwordGuard.Clear(ctx, identity.UserID); clearErr != nil {
			slog.WarnContext(ctx, fmt.Sprintf("clear password change failures for user %d failed: %v", identity.UserID, clearErr), "operation", "clear_password_change_failures", "outcome", "failure", "error", clearErr, "user_id", identity.UserID)
		}
	}
	return nil
}

// The caller holds the account lock. Existing signed-in sessions retain their
// identity; pending email credentials for this address stop working immediately.
func (m *Module) clearBoundEmail(ctx context.Context, userID int64) error {
	if _, err := m.store.SQL(ctx).Exec(ctx, `UPDATE t_user SET email=NULL,email_verified_at=NULL,updated_at=`+db.NowMSExpr+` WHERE id=$1`, userID); err != nil {
		return err
	}
	if _, err := m.store.SQL(ctx).Exec(ctx, `WITH doomed AS (
		SELECT id FROM t_auth_email_challenge WHERE user_id=$1 AND purpose IN (1,3,4,5,6) AND NOT consumed ORDER BY id FOR UPDATE
	) UPDATE t_auth_email_challenge c SET consumed=TRUE,updated_at=`+db.NowMSExpr+` FROM doomed WHERE c.id=doomed.id`, userID); err != nil {
		return err
	}
	_, err := m.store.SQL(ctx).Exec(ctx, `WITH doomed AS (
		SELECT id FROM t_auth_email_outbox WHERE user_id=$1 AND purpose IN (1,3,4,5,6,8,9,10,11) AND status=1 ORDER BY id FOR UPDATE
	) UPDATE t_auth_email_outbox o SET status=3,updated_at=`+db.NowMSExpr+` FROM doomed WHERE o.id=doomed.id`, userID)
	return err
}

func (m *Module) InspectEmailUnlink(ctx context.Context, token string, clients ...string) (*EmailUnlinkInspectResult, error) {
	e := m.emailCodes
	if e == nil {
		return nil, ErrEmailUnavailable
	}
	token = strings.TrimSpace(token)
	id, mac, ok := strings.Cut(token, ".")
	if !ok || !validSessionID(id) || !hmac.Equal([]byte(mac), []byte(e.digest("unlink-link", id))) {
		return &EmailUnlinkInspectResult{Status: "invalid"}, nil
	}
	client := ""
	if len(clients) > 0 {
		client = strings.TrimSpace(clients[0])
	}
	var (
		recipient, username, current, language string
		issuedVersion, userVersion, expires    int64
		userStatus                             int16
		expired, sent, consumed, confirmed     bool
		rawUIPreferences                       []byte
	)
	err := m.store.SQL(ctx).QueryRow(ctx, `SELECT c.recipient, c.credential_version, c.expired_at, (c.expired_at <= `+db.NowMSExpr+`), (o.status = 2), c.consumed, c.unlink_confirmed,
		u.username, COALESCE(u.email, ''), s.credential_version, u.status,
		COALESCE(u.metadata->>'language', ''),
		COALESCE(u.metadata->'ui_preferences', '{}'::jsonb)
		FROM t_auth_email_challenge c
		JOIN t_auth_email_outbox o ON o.challenge_id = c.id
		JOIN t_user u ON u.id = c.user_id
		JOIN t_user_security s ON s.user_id = u.id
		WHERE c.verification_id = $1 AND c.purpose = 5`, id).Scan(
		&recipient, &issuedVersion, &expires, &expired, &sent, &consumed, &confirmed,
		&username, &current, &userVersion, &userStatus, &language, &rawUIPreferences,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return &EmailUnlinkInspectResult{Status: "invalid"}, nil
	}
	if err != nil {
		return nil, err
	}
	if confirmed {
		return &EmailUnlinkInspectResult{Status: "used"}, nil
	}
	if userStatus != userStatusActive || consumed || current != recipient || issuedVersion != userVersion {
		return &EmailUnlinkInspectResult{Status: "invalid"}, nil
	}
	if expired {
		return &EmailUnlinkInspectResult{Status: "expired"}, nil
	}
	if !sent {
		return nil, ErrEmailUnavailable
	}
	return &EmailUnlinkInspectResult{
		Status:        "active",
		Account:       username,
		Email:         recipient,
		ExpiredAt:     expires,
		Language:      language,
		UIPreferences: m.resolveInspectUIPreferences(ctx, client, rawUIPreferences),
	}, nil
}

func (m *Module) confirmUnlinkToken(ctx context.Context, token string) (EmailUnlinkResult, error) {
	var result EmailUnlinkResult
	e := m.emailCodes
	if e == nil {
		return result, ErrEmailUnavailable
	}
	id, mac, ok := strings.Cut(token, ".")
	if !ok || !validSessionID(id) || !hmac.Equal([]byte(mac), []byte(e.digest("unlink-link", id))) {
		return result, ErrUnlinkInvalid
	}
	var uid int64
	err := m.store.Tx(ctx, func(tx context.Context) error {
		conn := m.store.SQL(tx)
		var version int64
		var current string
		var frozen bool
		// Always lock the owner before the ticket, including during resends.
		err := conn.QueryRow(tx, `SELECT u.id,s.credential_version,COALESCE(u.email,''),`+securityFrozenSQL+` FROM t_auth_email_challenge c JOIN t_user u ON u.id=c.user_id JOIN t_user_security s ON s.user_id=u.id WHERE c.verification_id=$1 AND c.purpose=5 AND u.status=$2 FOR NO KEY UPDATE OF u`, id, userStatusActive).Scan(&uid, &version, &current, &frozen)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUnlinkInvalid
		}
		if err != nil {
			return err
		}
		var recipient string
		var expired, sent, consumed bool
		var issuedVersion int64
		err = conn.QueryRow(tx, `SELECT c.recipient,c.credential_version,(c.expired_at <= `+db.NowMSExpr+`),(o.status = 2),c.consumed,c.unlink_confirmed FROM t_auth_email_challenge c JOIN t_auth_email_outbox o ON o.challenge_id=c.id WHERE c.verification_id=$1 FOR UPDATE OF c`, id).Scan(&recipient, &issuedVersion, &expired, &sent, &consumed, &result.AlreadyConfirmed)
		if err != nil {
			return err
		}
		if result.AlreadyConfirmed {
			return nil
		}
		if consumed || expired || current != recipient || issuedVersion != version {
			return ErrUnlinkInvalid
		}
		if !sent {
			return ErrEmailUnavailable
		}
		if frozen {
			return ErrEmailChangeFrozen
		}
		if err = m.clearBoundEmail(tx, uid); err != nil {
			return err
		}
		if _, err = conn.Exec(tx, `UPDATE t_auth_email_challenge SET unlink_confirmed=TRUE, updated_at=`+db.NowMSExpr+` WHERE verification_id=$1`, id); err != nil {
			return err
		}
		if m.emailCodes.recoveryEnabled() {
			return m.createEmailRecovery(tx, uid, version, "unbind", recipient, "")
		}
		return m.emailCodes.unlinkNotice(tx, uid, issuedVersion, recipient)
	})
	if err == nil {
		operation := "confirm_email_unlink"
		if result.AlreadyConfirmed {
			operation = "view_email_unlink_result"
		}
		auditctx.ResourceOperation(ctx, operation, strconv.FormatInt(uid, 10))
	}
	return result, err
}
