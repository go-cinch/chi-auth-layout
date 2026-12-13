package auth

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/infra/db"
)

// Each request acknowledges exactly one onboarding step. These flags never
// grant permissions or assert that a password or authenticator was changed.
type OnboardingPreferences struct {
	EmailBindingSkipped   bool `json:"email_binding_skipped,omitempty"`
	TOTPEnrollmentSkipped bool `json:"totp_enrollment_skipped,omitempty"`
	PasswordResetSkipped  bool `json:"password_reset_skipped,omitempty"`
}

func (p OnboardingPreferences) valid() bool {
	count := 0
	for _, selected := range []bool{p.EmailBindingSkipped, p.TOTPEnrollmentSkipped, p.PasswordResetSkipped} {
		if selected {
			count++
		}
	}
	return count == 1
}

// OnboardingVisibility controls presentation only; required policies still win.
type OnboardingVisibility struct {
	TOTP          bool
	PasswordReset bool
	Email         bool
}

func (m *Module) SetOnboardingVisibility(visibility OnboardingVisibility) {
	m.onboardingVisibility = visibility
}

func (m *Module) SetPasswordResetPolicy(firstLoginRequired, afterAdminResetRequired bool) {
	m.passwordResetOptional = !firstLoginRequired
	m.adminPasswordResetOptional = !afterAdminResetRequired
}

// Use the same policy for presenting the gate and accepting an explicit skip.
// An administrator changing the password also advances credential_version.
func (m *Module) passwordResetPolicy(ctx context.Context, identity authn.Identity) (reason string, skipAllowed bool, err error) {
	if !identity.PasswordResetRequired {
		return "", false, nil
	}
	var afterAdminReset bool
	err = m.store.SQL(ctx).QueryRow(ctx, `SELECT s.password_reset_by_admin FROM t_user AS u JOIN t_user_security AS s ON s.user_id = u.id WHERE u.id=$1 AND u.code=$2 AND s.credential_version=$3 AND u.status=$4`,
		identity.UserID, identity.Code, identity.CredentialVersion, userStatusActive).Scan(&afterAdminReset)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, ErrUnauthorized
	}
	if err != nil {
		return "", false, err
	}
	if afterAdminReset {
		return "admin_reset", m.adminPasswordResetOptional, nil
	}
	return "first_login", m.passwordResetOptional, nil
}

func (m *Module) SkipOnboarding(ctx context.Context, input OnboardingPreferences) error {
	if !input.valid() {
		return ErrInvalid
	}
	identity, ok := authn.FromContext(ctx)
	if !ok {
		return ErrUnauthorized
	}
	if input.TOTPEnrollmentSkipped {
		if !m.totpEnabled() || !m.verification.config.TOTPEnrollmentOptional {
			return ErrTOTPEnrollmentRequired
		}
		// The row update serializes against enrollment/recovery and administrator
		// credential updates. Never allow an old session or a recovered factor to skip.
		result, err := m.store.SQL(ctx).Exec(ctx, `UPDATE t_user_security AS s
            SET metadata = jsonb_set(COALESCE(s.metadata, '{}'::jsonb), '{totp_enrollment_skipped}', 'true'::jsonb), updated_at=`+db.NowMSExpr+`
            FROM t_user AS u
            WHERE s.user_id=u.id AND u.id=$1 AND u.code=$2 AND s.credential_version=$3 AND u.status=$4 AND NOT s.totp_ever_bound
            AND NOT EXISTS (SELECT 1 FROM t_user_totp WHERE user_id=u.id)`, identity.UserID, identity.Code, identity.CredentialVersion, userStatusActive)
		if err != nil {
			return err
		}
		rows := result.RowsAffected()
		if rows == 0 {
			return ErrTOTPEnrollmentRequired
		}
		return nil
	}
	if input.PasswordResetSkipped {
		if !identity.PasswordResetRequired {
			// A retried skip after completion has nothing left to acknowledge.
			return nil
		}
		_, allowed, err := m.passwordResetPolicy(ctx, identity)
		if err != nil {
			return err
		}
		if !allowed {
			return authn.ErrPasswordResetRequired
		}
	}
	required, err := m.totpEnrollmentRequired(ctx, identity)
	if err != nil {
		return err
	}
	if required {
		return ErrTOTPEnrollmentRequired
	}
	if input.PasswordResetSkipped {
		// A skip completes the first-login gate without changing the password or
		// credential version. An administrator reset sets login_count=0 again.
		result, err := m.store.SQL(ctx).Exec(ctx, `WITH updated_user AS (
            UPDATE t_user AS u
            SET last_logged_in_at=CASE WHEN s.login_count=0 THEN `+db.NowMSExpr+` ELSE u.last_logged_in_at END, updated_at=`+db.NowMSExpr+`
            FROM t_user_security AS s
            WHERE u.id=$1 AND u.code=$2 AND s.user_id=u.id AND s.credential_version=$3 AND u.status=$4
            RETURNING u.id
        )
        UPDATE t_user_security AS s
        SET login_count=CASE WHEN s.login_count=0 THEN 1 ELSE s.login_count END,
            password_reset_by_admin=FALSE,
            metadata=jsonb_set(COALESCE(s.metadata, '{}'::jsonb), '{password_reset_skipped}', 'true'::jsonb),
            updated_at=`+db.NowMSExpr+`
        FROM updated_user AS u
        WHERE s.user_id=u.id`, identity.UserID, identity.Code, identity.CredentialVersion, userStatusActive)
		if err != nil {
			return err
		}
		rows := result.RowsAffected()
		if rows == 0 {
			return ErrUnauthorized
		}
		return nil
	}
	if identity.PasswordResetRequired {
		return authn.ErrPasswordResetRequired
	}
	return m.SkipEmailBinding(ctx)
}
