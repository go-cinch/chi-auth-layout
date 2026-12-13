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
	ErrPasswordResetNotRequired = apperror.New("AUTH_PASSWORD_RESET_NOT_REQUIRED", "password reset is not required")
	ErrInvalidPasswordReset     = apperror.New("AUTH_INVALID_PASSWORD_RESET", "new password is required")
)

type PasswordResetInput struct {
	NewPassword string `json:"new_password"`
}

func (m *Module) PasswordResetChallenge(ctx context.Context) (*CredentialChallenge, error) {
	identity, ok := authn.FromContext(ctx)
	if !ok {
		return nil, ErrUnauthorized
	}
	if !identity.PasswordResetRequired {
		return nil, ErrPasswordResetNotRequired
	}
	return m.credentials.PasswordResetChallenge(ctx, identity.UserID)
}

func (m *Module) OpenPasswordReset(ctx context.Context, encrypted EncryptedPasswordResetInput) (PasswordResetInput, error) {
	identity, ok := authn.FromContext(ctx)
	if !ok {
		return PasswordResetInput{}, ErrUnauthorized
	}
	return m.credentials.OpenPasswordReset(ctx, identity.UserID, encrypted)
}

// ResetPassword completes the first login. The row lock serializes resets with
// other resets, ordinary logins, and administrator password updates.
func (m *Module) ResetPassword(ctx context.Context, input PasswordResetInput) (*LoginResult, error) {
	identity, ok := authn.FromContext(ctx)
	if !ok {
		return nil, ErrUnauthorized
	}
	if strings.TrimSpace(input.NewPassword) == "" {
		return nil, ErrInvalidPasswordReset
	}
	session, err := m.sessions.authenticatedSession(ctx, identity)
	if errors.Is(err, ErrSessionNotFound) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	hash, err := HashPassword(input.NewPassword)
	if err != nil {
		return nil, fmt.Errorf("hash reset password: %w", err)
	}
	var result *LoginResult
	var newSessionID string
	err = m.store.Tx(ctx, func(ctx context.Context) error {
		var currentHash string
		var version, count int64
		var status int16
		err := m.store.SQL(ctx).QueryRow(ctx, `SELECT s.password_hash, s.credential_version, s.login_count, u.status FROM t_user AS u JOIN t_user_security AS s ON s.user_id = u.id WHERE u.id = $1 AND u.code = $2 FOR NO KEY UPDATE OF u, s`, identity.UserID, identity.Code).Scan(&currentHash, &version, &count, &status)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUnauthorized
		}
		if err != nil {
			return fmt.Errorf("query password reset user: %w", err)
		}
		if version != identity.CredentialVersion || status != userStatusActive {
			return ErrUnauthorized
		}
		if required, err := m.totpEnrollmentRequired(ctx, identity); err != nil {
			return err
		} else if required {
			return ErrTOTPEnrollmentRequired
		}
		if count != 0 {
			return ErrPasswordResetNotRequired
		}
		if VerifyPassword(currentHash, input.NewPassword) {
			return ErrSamePassword
		}
		_, err = m.store.SQL(ctx).Exec(ctx, `WITH updated_user AS (
			UPDATE t_user SET last_logged_in_at = `+db.NowMSExpr+`, updated_at = `+db.NowMSExpr+` WHERE id = $2 AND code = $3 RETURNING id
		)
		UPDATE t_user_security AS s
		SET password_hash = $1,
			credential_version = s.credential_version + 1,
			login_count = 1,
			password_fail_count = 0,
			password_change_fail_count = 0,
			password_reset_by_admin = FALSE,
			metadata = NULLIF(COALESCE(s.metadata, '{}'::jsonb) - 'password_reset_skipped', '{}'::jsonb),
			updated_at = `+db.NowMSExpr+`
		FROM updated_user AS u
		WHERE s.user_id = u.id`, string(hash), identity.UserID, identity.Code)
		if err != nil {
			return fmt.Errorf("reset password: %w", err)
		}
		identity.CredentialVersion++
		identity.PasswordResetRequired = false
		result, newSessionID, err = m.issueLoginResult(ctx, identity, session.RememberMe)
		return err
	})
	if err != nil {
		if newSessionID != "" {
			_ = m.sessions.Revoke(context.WithoutCancel(ctx), newSessionID)
		}
		return nil, err
	}
	if err := m.passwordGuard.Clear(ctx, identity.UserID); err != nil {
		slog.WarnContext(ctx, fmt.Sprintf("clear password reset failures for user %d failed: %v", identity.UserID, err), "operation", "clear_password_reset_failures", "outcome", "failure", "error", err, "user_id", identity.UserID)
	}
	m.resetPasswordLoginBurst(ctx, identity.UserID, identity.CredentialVersion-1)
	return result, nil
}

func (m *Module) issueLoginResult(ctx context.Context, identity authn.Identity, rememberMe bool) (*LoginResult, string, error) {
	session, err := m.sessions.Issue(ctx, identity, rememberMe)
	if err != nil {
		return nil, "", fmt.Errorf("issue login session: %w", err)
	}
	identity.SessionID = session.SessionID
	token, expiredAt, err := m.authenticator.Issue(identity)
	if err != nil {
		_ = m.sessions.Revoke(context.WithoutCancel(ctx), session.SessionID)
		return nil, "", fmt.Errorf("issue login token: %w", err)
	}
	return &LoginResult{AccessToken: token, RefreshToken: session.RefreshToken, ExpiredAt: expiredAt.UnixMilli()}, session.SessionID, nil
}
