package auth

import (
	"context"
	"errors"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestOptionalEnrollmentPolicy(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, _ := newVerificationTest(t)
	for _, tc := range []struct {
		name                                            string
		optional, skipped, everBound, required, canSkip bool
	}{
		{"mandatory", false, true, false, true, false},
		{"offer skip", true, false, false, true, true},
		{"remember skip", true, true, false, false, true},
		{"recovery", true, true, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m.verification.config.TOTPEnrollmentOptional = tc.optional
			setUserTOTP(t, store, m, 3, "", false, -1)
			var meta any
			if tc.skipped {
				meta = `{"totp_enrollment_skipped":true}`
			}
			dbtest.Exec(t, store, `UPDATE t_user_security SET metadata=$1::jsonb, totp_ever_bound=$2 WHERE user_id=3`, meta, tc.everBound)
			required, canSkip, err := m.totpEnrollmentPolicy(ctx, identity)
			if err != nil || required != tc.required || canSkip != tc.canSkip {
				t.Fatal(required, canSkip, err)
			}
		})
	}
}

func TestEnrollmentStatusUsesDatabaseSkipPermission(t *testing.T) {
	t.Parallel()
	m, store, ctx, _, _ := newVerificationTest(t)
	m.verification.config.TOTPEnrollmentOptional = true
	for _, tc := range []struct {
		name      string
		everBound bool
	}{
		{"first enrollment may skip", false},
		{"previously bound account must rebind", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setUserTOTP(t, store, m, 3, "", false, -1)
			dbtest.Exec(t, store, `UPDATE t_user_security SET metadata=NULL, totp_ever_bound=$1 WHERE user_id=3`, tc.everBound)
			status, err := m.Status(ctx, StatusQuery{Purpose: "totp_enrollment", Fields: report.Fields{"requirements"}})
			if err != nil {
				t.Fatal(err)
			}
			allowed := status.Requirements.TOTPSkipAllowed
			if allowed == nil || *allowed == tc.everBound {
				t.Fatalf("unexpected skip permission for everBound=%v: %+v", tc.everBound, status.Requirements)
			}
		})
	}
}

func TestOptionalEnrollmentStillRequiresBoundFactorLogin(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, _ := newVerificationTest(t)
	m.verification.config.TOTPEnrollmentOptional = true
	secret, err := newTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	setUserTOTP(t, store, m, 3, secret, true, -1)
	identity.Methods.SecondFactor = ""
	if _, _, err := m.totpEnrollmentPolicy(ctx, identity); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
}

func TestSkipOnboardingEnforcesPolicyAndOneStep(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, _ := newVerificationTest(t)
	identity.PasswordResetRequired = true
	ctx = verificationContextWithIdentity(t, ctx, identity)
	for _, input := range []OnboardingPreferences{
		{},
		{EmailBindingSkipped: true, TOTPEnrollmentSkipped: true},
		{PasswordResetSkipped: true, TOTPEnrollmentSkipped: true},
	} {
		if err := m.SkipOnboarding(ctx, input); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	if err := m.SkipOnboarding(ctx, OnboardingPreferences{TOTPEnrollmentSkipped: true}); !errors.Is(err, ErrTOTPEnrollmentRequired) {
		t.Fatal(err)
	}
	dbtest.Exec(t, store, `UPDATE t_user_security SET login_count=0, password_reset_by_admin=TRUE WHERE user_id=3`)
	m.SetPasswordResetPolicy(false, true)
	if err := m.SkipOnboarding(ctx, OnboardingPreferences{PasswordResetSkipped: true}); !errors.Is(err, authn.ErrPasswordResetRequired) {
		t.Fatal(err)
	}
	if err := m.SkipOnboarding(t.Context(), OnboardingPreferences{PasswordResetSkipped: true}); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
}

func TestSkipTOTPBindingPersistsWithCredentialAndHistoryChecks(t *testing.T) {
	t.Parallel()
	m, store, ctx, _, _ := newVerificationTest(t)
	m.verification.config.TOTPEnrollmentOptional = true
	if err := m.SkipOnboarding(ctx, OnboardingPreferences{TOTPEnrollmentSkipped: true}); err != nil {
		t.Fatal(err)
	}
	// Once previously bound, skipping TOTP enrollment is rejected.
	dbtest.Exec(t, store, `UPDATE t_user_security SET totp_ever_bound=TRUE WHERE user_id=3`)
	if err := m.SkipOnboarding(ctx, OnboardingPreferences{TOTPEnrollmentSkipped: true}); !errors.Is(err, ErrTOTPEnrollmentRequired) {
		t.Fatal(err)
	}
	if err := m.SkipOnboarding(canceledContext(t), OnboardingPreferences{TOTPEnrollmentSkipped: true}); !errors.Is(err, ErrUnauthorized) && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestSkipPasswordRequiresTOTPAndPreservesCredentialVersion(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, _ := newVerificationTest(t)
	identity.PasswordResetRequired = true
	ctx = verificationContextWithIdentity(t, ctx, identity)
	m.SetPasswordResetPolicy(true, false)
	dbtest.Exec(t, store, `UPDATE t_user_security SET login_count=0, password_reset_by_admin=TRUE WHERE user_id=3`)
	if err := m.SkipOnboarding(ctx, OnboardingPreferences{PasswordResetSkipped: true}); !errors.Is(err, ErrTOTPEnrollmentRequired) {
		t.Fatal(err)
	}
	secret, err := newTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	setUserTOTP(t, store, m, 3, secret, true, -1)
	if err := m.SkipOnboarding(ctx, OnboardingPreferences{PasswordResetSkipped: true}); err != nil {
		t.Fatal(err)
	}
	var loginCount, version int64
	if err := store.DB.QueryRow(t.Context(), `SELECT login_count, credential_version FROM t_user_security WHERE user_id=3`).Scan(&loginCount, &version); err != nil {
		t.Fatal(err)
	}
	if loginCount != 1 || version != 1 {
		t.Fatalf("loginCount=%d version=%d, want 1, 1", loginCount, version)
	}
}

func TestOptionalOnboardingStatusAndSensitiveMethods(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, _ := newVerificationTest(t)
	m.verification.config.TOTPEnrollmentOptional = true
	m.SetPasswordResetPolicy(false, false)
	identity.PasswordResetRequired = true
	ctx = verificationContextWithIdentity(t, ctx, identity)
	status, err := m.Status(ctx, StatusQuery{Purpose: "onboarding", Fields: report.Fields{"requirements"}})
	if err != nil || !*status.Requirements.TOTPSkipAllowed || !*status.Requirements.PasswordResetSkipAllowed {
		t.Fatal(status, err)
	}
	identity.PasswordResetRequired = false
	ctx = verificationContextWithIdentity(t, ctx, identity)
	dbtest.Exec(t, store, `UPDATE t_user_security SET metadata='{"totp_enrollment_skipped":true}'::jsonb WHERE user_id=3`)
	if err := m.checkSensitiveTarget(ctx, "DELETE", "/user/99"); err != nil {
		t.Fatal(err)
	}
	methods, err := m.sensitiveMethods(ctx, identity)
	if err != nil || methods.TOTP || methods.Email {
		t.Fatal(methods, err)
	}
}

func TestOnboardingVisibilityPreservesRequiredPolicies(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, _ := newVerificationTest(t)
	attachTestEmail(t, m)
	identity.PasswordResetRequired = true
	ctx = verificationContextWithIdentity(t, ctx, identity)
	for _, tc := range []struct {
		name                       string
		hidden, optional, recovery bool
	}{
		{"default visible", false, true, false},
		{"optional hidden", true, true, false},
		{"mandatory visible", true, false, false},
		{"recovery visible", true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m.emailCodes.config.RequireBinding = !tc.optional
			m.verification.config.TOTPEnrollmentOptional = tc.optional
			m.SetPasswordResetPolicy(!tc.optional, !tc.optional)
			m.SetOnboardingVisibility(OnboardingVisibility{TOTP: tc.hidden, PasswordReset: tc.hidden, Email: tc.hidden})
			dbtest.Exec(t, store, `UPDATE t_user_security SET metadata=NULL, totp_ever_bound=$1, password_reset_by_admin=FALSE WHERE user_id=3`, tc.recovery)
			status, err := m.Status(ctx, StatusQuery{Purpose: "onboarding", Fields: report.Fields{"requirements"}})
			if err != nil {
				t.Fatal(err)
			}
			r := status.Requirements
			if *r.TOTPOnboardingHidden != (tc.hidden && tc.optional && !tc.recovery) || *r.PasswordResetOnboardingHidden != (tc.hidden && tc.optional) || *r.EmailOnboardingHidden != (tc.hidden && tc.optional) {
				t.Fatalf("unexpected visibility: %+v", r)
			}
			if !*r.TOTPEnrollmentRequired || !*r.PasswordResetRequired || *r.EmailBindingRequired != !tc.optional {
				t.Fatal("visibility changed enforcement")
			}
		})
	}
}
