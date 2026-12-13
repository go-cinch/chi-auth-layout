package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/infra/db"
)

var (
	ErrInvalidPasswordChange = apperror.New("AUTH_INVALID_PASSWORD_CHANGE", "invalid password change")
	ErrIncorrectPassword     = apperror.New("AUTH_INCORRECT_PASSWORD", "current password is incorrect")
	ErrSamePassword          = apperror.New("AUTH_SAME_PASSWORD", "new password must differ from current password")
	ErrPasswordChangeLocked  = apperror.New("AUTH_PASSWORD_CHANGE_LOCKED", "self-service password change is locked; please contact an administrator")
)

const PasswordChangeFailuresMetadataKey = "password_change_failures"

type PasswordChangeInput struct {
	OldPassword   string         `json:"old_password" example:"current-password"`
	NewPassword   string         `json:"new_password" example:"new-password"`
	CaptchaID     string         `json:"captcha_id,omitempty"`
	CaptchaPoints []CaptchaPoint `json:"captcha_points,omitempty"`
}

type passwordChangeFailure struct {
	cause           error
	captchaRequired bool
}

func (e *passwordChangeFailure) Error() string { return e.cause.Error() }

func (e *passwordChangeFailure) Unwrap() error { return e.cause }

func requiresPasswordChangeCaptcha(err error) bool {
	var failure *passwordChangeFailure
	return errors.As(err, &failure) && failure.captchaRequired
}

func (m *Module) AuthenticatedChallenge(ctx context.Context, purpose string) (*CredentialChallenge, error) {
	identity, ok := authn.FromContext(ctx)
	if purpose == "totp_setup" {
		if !m.totpEnabled() {
			return nil, ErrVerificationUnavailable
		}
		return m.credentials.TOTPSetupChallenge(ctx, identity.UserID)
	}
	required, err := m.totpEnrollmentRequired(ctx, identity)
	if err != nil {
		return nil, err
	}
	if required && purpose != "sensitive" {
		return nil, ErrTOTPEnrollmentRequired
	}
	switch purpose {
	case "sensitive":
		if !ok || identity.SessionID == "" {
			return nil, ErrUnauthorized
		}
		return m.credentials.challenge(ctx, sensitiveScope(identity), identity.UserID)
	case "email_bind":
		return m.credentials.EmailBindChallenge(ctx, identity.UserID)
	case "email_change_verify":
		return m.credentials.EmailChangeVerifyChallenge(ctx, identity.UserID)
	case "email_change":
		return m.credentials.EmailChangeChallenge(ctx, identity.UserID)
	case "email_unbind":
		return m.credentials.challenge(ctx, unlinkCredentialType, identity.UserID)
	case "password_reset":
		return m.PasswordResetChallenge(ctx)
	case challengePurposePasswordChange:
		if identity.PasswordResetRequired {
			return nil, authn.ErrPasswordResetRequired
		}
		return m.PasswordChangeChallenge(ctx)
	default:
		return nil, apperror.PasswordPurpose
	}
}

func (m *Module) PasswordChangeChallenge(ctx context.Context) (*CredentialChallenge, error) {
	identity, ok := authn.FromContext(ctx)
	if !ok {
		return nil, ErrUnauthorized
	}
	return m.credentials.PasswordChangeChallenge(ctx, identity.UserID)
}

func (m *Module) OpenPasswordChange(ctx context.Context, encrypted EncryptedPasswordChangeInput) (PasswordChangeInput, error) {
	identity, ok := authn.FromContext(ctx)
	if !ok {
		return PasswordChangeInput{}, ErrUnauthorized
	}
	return m.credentials.OpenPasswordChange(ctx, identity.UserID, encrypted)
}

func (m *Module) NewPasswordChangeCaptcha(ctx context.Context) (*PointCaptchaChallenge, error) {
	identity, ok := authn.FromContext(ctx)
	if !ok {
		return nil, ErrUnauthorized
	}
	return m.passwordGuard.NewChallenge(ctx, identity.UserID)
}

func (m *Module) RefreshPasswordChangeCaptcha(ctx context.Context, captchaID string) (*PointCaptchaChallenge, error) {
	if _, ok := authn.FromContext(ctx); !ok {
		return nil, ErrUnauthorized
	}
	return m.passwordGuard.RefreshChallenge(ctx, captchaID)
}

func (m *Module) VerifyPasswordChangeCaptcha(ctx context.Context, captchaID string, points []CaptchaPoint) (*PointCaptchaVerificationResult, error) {
	identity, ok := authn.FromContext(ctx)
	if !ok {
		return nil, ErrUnauthorized
	}
	verified, err := m.passwordGuard.Check(ctx, identity.UserID, captchaID, points)
	if err != nil {
		return nil, err
	}
	if verified {
		return &PointCaptchaVerificationResult{Verified: true}, nil
	}
	captcha, err := m.passwordGuard.NewChallenge(ctx, identity.UserID)
	if err != nil {
		return nil, err
	}
	return &PointCaptchaVerificationResult{Captcha: captcha}, nil
}

func (m *Module) ChangePassword(ctx context.Context, input PasswordChangeInput) error {
	identity, ok := authn.FromContext(ctx)
	if !ok {
		return ErrUnauthorized
	}
	if identity.PasswordResetRequired {
		return authn.ErrPasswordResetRequired
	}
	if strings.TrimSpace(input.OldPassword) == "" || strings.TrimSpace(input.NewPassword) == "" {
		return ErrInvalidPasswordChange
	}
	locked, err := m.passwordChangeLocked(ctx, identity)
	if err != nil {
		return err
	}
	if locked {
		return ErrPasswordChangeLocked
	}
	failureCount, err := m.passwordGuard.FailureCount(ctx, identity.UserID)
	if err != nil {
		return err
	}
	if m.passwordGuard.LockRequired(failureCount) {
		if err := m.persistPasswordChangeLock(ctx, identity); err != nil {
			return err
		}
		return ErrPasswordChangeLocked
	}
	captchaRequired := m.passwordGuard.CaptchaRequired(failureCount)
	if captchaRequired {
		verified, err := m.passwordGuard.Verify(ctx, identity.UserID, input.CaptchaID, input.CaptchaPoints)
		if err != nil {
			return err
		}
		if !verified {
			return &passwordChangeFailure{cause: ErrPointCaptchaRequired, captchaRequired: true}
		}
	}
	passwordHash, err := HashPassword(input.NewPassword)
	if err != nil {
		return fmt.Errorf("hash changed password: %w", err)
	}
	var recordedFailureCount int64
	var persistLock bool
	err = m.store.MutationTx(ctx, func(ctx context.Context) error {
		var currentPasswordHash string
		var credentialVersion, failCount int64
		var status int16
		err := m.store.SQL(ctx).QueryRow(ctx, `SELECT s.password_hash, s.credential_version, u.status, s.password_change_fail_count FROM t_user AS u JOIN t_user_security AS s ON s.user_id = u.id WHERE u.id = $1 AND u.code = $2 FOR NO KEY UPDATE OF u, s`, identity.UserID, identity.Code).Scan(&currentPasswordHash, &credentialVersion, &status, &failCount)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUnauthorized
		}
		if err != nil {
			return fmt.Errorf("query current password: %w", err)
		}
		if credentialVersion != identity.CredentialVersion || credentialVersion <= 0 || status != userStatusActive {
			return ErrUnauthorized
		}
		if failCount >= m.passwordGuard.LockThreshold() {
			return ErrPasswordChangeLocked
		}
		// Recheck the shared counter under the row lock so concurrent password
		// guesses cannot bypass captcha or permanent-lockout thresholds.
		lockedCount, err := m.passwordGuard.FailureCount(ctx, identity.UserID)
		if err != nil {
			return err
		}
		if m.passwordGuard.LockRequired(lockedCount) {
			persistLock = true
			return ErrPasswordChangeLocked
		}
		if !captchaRequired && m.passwordGuard.CaptchaRequired(lockedCount) {
			return &passwordChangeFailure{cause: ErrPointCaptchaRequired, captchaRequired: true}
		}
		if !VerifyPassword(currentPasswordHash, input.OldPassword) {
			nextCount, guardErr := m.passwordGuard.RecordFailure(ctx, identity.UserID)
			if guardErr != nil {
				return guardErr
			}
			recordedFailureCount = nextCount
			if m.passwordGuard.LockRequired(nextCount) {
				persistLock = true
			}
			return ErrIncorrectPassword
		}
		if VerifyPassword(currentPasswordHash, input.NewPassword) {
			return ErrSamePassword
		}
		result, err := m.store.SQL(ctx).Exec(ctx, `UPDATE t_user_security AS s SET password_hash = $1, credential_version = s.credential_version + 1, password_fail_count = 0, updated_at = `+db.NowMSExpr+` FROM t_user AS u WHERE s.user_id = u.id AND u.id = $2 AND u.code = $3`, string(passwordHash), identity.UserID, identity.Code)
		if err != nil {
			return fmt.Errorf("update current password: %w", err)
		}
		updated := result.RowsAffected()
		if updated != 1 {
			return ErrUnauthorized
		}
		return nil
	})
	if persistLock {
		if lockErr := m.persistPasswordChangeLock(ctx, identity); lockErr != nil {
			return lockErr
		}
		return ErrPasswordChangeLocked
	}
	if errors.Is(err, ErrIncorrectPassword) {
		return &passwordChangeFailure{cause: ErrIncorrectPassword, captchaRequired: m.passwordGuard.CaptchaRequired(recordedFailureCount)}
	}
	if errors.Is(err, ErrSamePassword) && captchaRequired {
		return &passwordChangeFailure{cause: ErrSamePassword, captchaRequired: true}
	}
	if err != nil {
		return err
	}
	if err := m.passwordGuard.Clear(ctx, identity.UserID); err != nil {
		slog.WarnContext(ctx, fmt.Sprintf("clear password change failures for user %d failed: %v", identity.UserID, err), "operation", "clear_password_change_failures", "outcome", "failure", "error", err, "user_id", identity.UserID)
	}
	m.resetPasswordLoginBurst(ctx, identity.UserID, identity.CredentialVersion)
	return nil
}

func (m *Module) passwordChangeLocked(ctx context.Context, identity authn.Identity) (bool, error) {
	const query = `SELECT s.password_change_fail_count >= $3 FROM t_user AS u JOIN t_user_security AS s ON s.user_id = u.id WHERE u.id = $1 AND u.code = $2`
	var locked bool
	err := m.store.SQL(ctx).QueryRow(ctx, query, identity.UserID, identity.Code, m.passwordGuard.LockThreshold()).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrUnauthorized
	}
	if err != nil {
		return false, fmt.Errorf("query password change lock: %w", err)
	}
	return locked, nil
}

func (m *Module) persistPasswordChangeLock(ctx context.Context, identity authn.Identity) error {
	result, err := m.store.SQL(ctx).Exec(ctx, `UPDATE t_user_security AS s SET password_change_fail_count = $1, updated_at = `+db.NowMSExpr+` FROM t_user AS u WHERE s.user_id = u.id AND u.id = $2 AND u.code = $3`,
		m.passwordGuard.LockThreshold(), identity.UserID, identity.Code)
	if err != nil {
		return fmt.Errorf("persist password change lock: %w", err)
	}
	updated := result.RowsAffected()
	if updated != 1 {
		return ErrUnauthorized
	}
	if err := m.passwordGuard.Clear(ctx, identity.UserID); err != nil {
		slog.WarnContext(ctx, fmt.Sprintf("clear locked password change failures for user %d failed: %v", identity.UserID, err), "operation", "clear_locked_password_change_failures", "outcome", "failure", "error", err, "user_id", identity.UserID)
	}
	return nil
}
