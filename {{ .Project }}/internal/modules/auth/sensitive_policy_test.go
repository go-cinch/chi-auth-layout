package auth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/auditctx"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/server"
)

func TestPasswordChangeRequiresSensitiveVerificationUnderAuthPrefixes(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, state := newVerificationTest(t)
	secret, err := newTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"", "/auth", "/user/auth", "/dictionary/auth"} {
		t.Run(prefix, func(t *testing.T) {
			setUserTOTP(t, store, m, 3, secret, true, 0)
			delete(state.values, "sensitive:"+identity.SessionID)
			delete(state.attempts, verificationAttemptKey(identity))
			m.httpPath = prefix
			auditCtx, auditState := auditctx.WithState(ctx)
			r := httptest.NewRequest(http.MethodPatch, prefix+"/change/pwd", nil).WithContext(auditCtx)
			err := m.CheckHTTPSecurity(r)
			if !errors.Is(err, ErrStepUpRequired) {
				t.Fatal("password change bypassed sensitive verification", err)
			}
			out := httptest.NewRecorder()
			server.WriteHTTPSecurityError(out, r, err)
			if out.Code != http.StatusForbidden || out.Header().Get(authn.VerificationRequiredHeader) != "true" {
				t.Fatal("password change did not request the shared Verification dialog", out.Code)
			}
			code, err := totpCode(secret, time.Now().Unix()/30)
			if err != nil {
				t.Fatal(err)
			}
			r.Header.Set(authn.TOTPCodeHeader, code)
			r.Header.Set(authn.StepUpChallengeHeader, "mixed-proof")
			if err := m.CheckHTTPSecurity(r); !errors.Is(err, ErrVerificationInvalid) {
				t.Fatal("mixed authenticator and email proofs accepted", err)
			}
			r.Header.Del(authn.StepUpChallengeHeader)
			if err := m.CheckHTTPSecurity(r); err != nil {
				t.Fatal("same-endpoint Verification retry failed", err)
			}
			if event := auditState.Snapshot(); event.StepUpFingerprint == "" || event.StepUpVerifiedAt == 0 {
				t.Fatal("password change lacks sensitive verification audit metadata")
			}
			before := state.values["sensitive:"+identity.SessionID]
			r.Header.Del(authn.TOTPCodeHeader)
			if err := m.CheckHTTPSecurity(r); err != nil {
				t.Fatal("same-session grant was not reused", err)
			}
			if state.values["sensitive:"+identity.SessionID] != before || state.attempts[verificationAttemptKey(identity)] != 1 {
				t.Fatal("password change renewed the grant or consumed another code")
			}
		})
	}
}

func TestPasswordChangePolicyLeavesOnboardingAndChallengeUnchanged(t *testing.T) {
	t.Parallel()
	m, store, ctx, _, _ := newVerificationTest(t)
	secret, _ := newTOTPSecret()
	setUserTOTP(t, store, m, 3, secret, true, 0)
	for _, prefix := range []string{"", "/auth", "/user/auth", "/dictionary/auth"} {
		m.httpPath = prefix
		for _, endpoint := range []struct{ method, path string }{
			{http.MethodPatch, "/reset/pwd"},
			{http.MethodPost, "/challenge"},
			{http.MethodGet, "/info"},
		} {
			r := httptest.NewRequest(endpoint.method, prefix+endpoint.path, nil).WithContext(ctx)
			if err := m.CheckHTTPSecurity(r); err != nil {
				t.Fatalf("%s %s unexpectedly requires step up: %v", endpoint.method, r.URL.Path, err)
			}
		}
	}
}

func TestAuthVerificationUsesOwnedRoutesUnderBusinessMounts(t *testing.T) {
	t.Parallel()
	m, store, ctx, _, state := newVerificationTest(t)
	secret, _ := newTOTPSecret()
	for _, prefix := range []string{"", "/auth", "/user/auth", "/dictionary/auth"} {
		for _, bound := range []bool{false, true} {
			setUserTOTP(t, store, m, 3, secret, bound, 0)
			m.httpPath = prefix
			for _, endpoint := range []struct{ method, path string }{
				{http.MethodGet, "/status"},
				{http.MethodPost, "/totp/setup"},
				{http.MethodPost, "/totp/confirm"},
			} {
				r := httptest.NewRequest(endpoint.method, prefix+endpoint.path, nil).WithContext(ctx)
				var want error
				if bound && (endpoint.path == "/totp/setup" || endpoint.path == "/totp/confirm") {
					want = ErrStepUpRequired
				}
				if err := m.CheckHTTPSecurity(r); !errors.Is(err, want) {
					t.Fatalf("bound=%t %s %s: %v, want %v", bound, endpoint.method, r.URL.Path, err, want)
				}
			}
			if len(state.values) != 0 || len(state.attempts) != 0 {
				t.Fatal("onboarding/logout created sensitive state or consumed a code")
			}
			for _, endpoint := range []struct {
				method, path string
				want         error
			}{
				{http.MethodPatch, "/reset/pwd", nil},
				{http.MethodPost, "/challenge", nil},
				{http.MethodPost, "/totp/test", nil},
				{http.MethodPatch, "/change/pwd", ErrStepUpRequired},
				{http.MethodPost, "/totp/reset/123", ErrStepUpRequired},
			} {
				want := endpoint.want
				if !bound && endpoint.path != "/challenge" {
					want = ErrTOTPEnrollmentRequired
				}
				r := httptest.NewRequest("GET", prefix+"/permission", nil).WithContext(ctx)
				if err := m.checkSensitiveRequest(r, endpoint.method, prefix+endpoint.path); !errors.Is(err, want) {
					t.Fatalf("bound=%t gateway %s %s: %v, want %v", bound, endpoint.method, prefix+endpoint.path, err, want)
				}
			}
		}
	}
}

func TestAuthVerificationOwnershipDoesNotExemptForeignMethodsOrPaths(t *testing.T) {
	t.Parallel()
	m, store, ctx, _, _ := newVerificationTest(t)
	secret, _ := newTOTPSecret()
	setUserTOTP(t, store, m, 3, secret, true, 0)
	m.httpPath = "/user/auth"
	for _, endpoint := range []struct{ method, path string }{
		{http.MethodDelete, "/user/auth/totp/test"},
		{http.MethodPost, "/user/auth/info"},
		{http.MethodPost, "/user/auth/totp/setup/other"},
		{http.MethodPost, "/user/auth/other"},
		{http.MethodPost, "/user/another/totp/setup"},
	} {
		if err := m.checkSensitiveTarget(ctx, endpoint.method, endpoint.path); !errors.Is(err, ErrStepUpRequired) {
			t.Fatalf("foreign route bypassed step-up: %s %s: %v", endpoint.method, endpoint.path, err)
		}
	}
}

func TestSensitiveHTTPPolicy(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"/user", "/role", "/user-group", "/dictionary", "/action"} {
		for _, method := range []string{"POST", "PUT", "PATCH", "DELETE"} {
			if !SensitiveHTTP(method, path) || !SensitiveHTTP(method, path+"/123") {
				t.Errorf("%s %s is not protected", method, path)
			}
		}
		if SensitiveHTTP("GET", path) {
			t.Errorf("read requires step up: %s", path)
		}
	}
	for _, path := range []string{"/msg/inbox/1", "/msg/1", "/future-module/1"} {
		if !SensitiveHTTP("DELETE", path) {
			t.Errorf("delete bypass: %s", path)
		}
	}
	for _, path := range []string{"/user-other", "/role-other", "/pub/login", "/totp/verify", "/totp/test", "/msg"} {
		if SensitiveHTTP("POST", path) {
			t.Errorf("unrelated write protected: %s", path)
		}
	}
}

func TestTOTPTestPolicyNeverUsesSensitiveGrantUnderAuthPrefixes(t *testing.T) {
	t.Parallel()
	m, store, ctx, _, state := newVerificationTest(t)
	secret, _ := newTOTPSecret()
	m.verification.state = &testVerificationAttemptOnlyStore{testVerificationStore: state, t: t}
	for _, prefix := range []string{"", "/auth", "/user/auth", "/dictionary/auth"} {
		t.Run(prefix, func(t *testing.T) {
			m.httpPath = prefix
			auditCtx, auditState := auditctx.WithState(ctx)
			r := httptest.NewRequest(http.MethodPost, prefix+"/totp/test", nil).WithContext(auditCtx)
			r.Header.Set(authn.TOTPCodeHeader, "123456")
			setUserTOTP(t, store, m, 3, secret, true, 0)
			if err := m.CheckHTTPSecurity(r); err != nil {
				t.Fatal("test endpoint treated as sensitive", err)
			}
			if len(state.attempts) != 0 {
				t.Fatal("security gate consumed the header code before the body test")
			}
			if event := auditState.Snapshot(); event.StepUpFingerprint != "" || event.StepUpVerifiedAt != 0 {
				t.Fatal("test gate added sensitive audit metadata")
			}
			setUserTOTP(t, store, m, 3, "", false, 0)
			if err := m.CheckHTTPSecurity(r); !errors.Is(err, ErrTOTPEnrollmentRequired) {
				t.Fatal("test bypassed enrollment restriction", err)
			}
		})
	}
	m.verification.state = state
	m.httpPath = "/auth"
	setUserTOTP(t, store, m, 3, secret, true, 0)
	if err := m.CheckHTTPSecurity(httptest.NewRequest(http.MethodPost, "/user/auth/totp/test", nil).WithContext(ctx)); !errors.Is(err, ErrStepUpRequired) {
		t.Fatal("foreign test-shaped business route bypassed sensitive verification", err)
	}
}

func TestFirstFactorSessionPolicyAfterEnablingTOTP(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, _ := newVerificationTest(t)
	secret, _ := newTOTPSecret()
	identity.Methods = authn.Methods{Primary: authn.EmailCode}
	ctx = verificationContextWithIdentity(t, ctx, identity)
	request := httptest.NewRequest(http.MethodGet, "/info", nil).WithContext(ctx)
	for _, bound := range []bool{false, true} {
		setUserTOTP(t, store, m, 3, secret, bound, 0)
		want := ErrTOTPEnrollmentRequired
		if bound {
			want = ErrUnauthorized
		}
		if err := m.CheckHTTPSecurity(request); !errors.Is(err, want) {
			t.Fatalf("HTTP bound=%t: got %v, want %v", bound, err, want)
		}
{{- if .Computed.enable_grpc_final }}
		_, allowed, err := m.CheckPermission(ctx, PermissionTarget{Resource: "/orders.Order/List"})
		if allowed || !errors.Is(err, want) {
			t.Fatalf("RPC bound=%t: allowed=%t, err=%v", bound, allowed, err)
		}
{{- else }}
		if _, allowed, err := m.CheckPermission(ctx, PermissionTarget{Resource: "/orders.Order/List"}); allowed || err != nil {
			t.Fatalf("disabled RPC bound=%t: allowed=%t, err=%v", bound, allowed, err)
		}
{{- end }}
	}
}

func TestRefreshCannotUpgradeFirstFactorSession(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, _ := newVerificationTest(t)
	secret, _ := newTOTPSecret()
	setUserTOTP(t, store, m, 3, secret, true, 0)
	identity.Methods = authn.Methods{Primary: authn.EmailCode}
	session, err := m.sessions.Issue(ctx, identity, false)
	if err != nil {
		t.Fatal(err)
	}
	if result, err := m.Refresh(ctx, session.RefreshToken); result != nil || !errors.Is(err, ErrUnauthorized) {
		t.Fatal("first-factor refresh authorized a bound account", err)
	}
}

// Credential binding must be protected on both direct and gateway paths.
func TestCredentialBindingRequiresExistingFactor(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, state := newVerificationTest(t)
	secret, _ := newTOTPSecret()
	setUserTOTP(t, store, m, 3, secret, true, 0)
	for _, prefix := range []string{"", "/auth", "/user/auth"} {
		for _, endpoint := range []string{"/totp/setup", "/totp/confirm", "/email/bind"} {
			t.Run(prefix+endpoint, func(t *testing.T) {
				delete(state.values, "sensitive:"+identity.SessionID)
				m.httpPath = prefix
				r := httptest.NewRequest(http.MethodPost, prefix+endpoint, nil).WithContext(ctx)
				if err := m.CheckHTTPSecurity(r); !errors.Is(err, ErrStepUpRequired) {
					t.Fatalf("direct request bypass: %v", err)
				}
				if err := m.checkSensitiveRequest(r, http.MethodPost, prefix+endpoint); !errors.Is(err, ErrStepUpRequired) {
					t.Fatalf("gateway request bypass: %v", err)
				}
				if _, err := m.grantSensitive(ctx, identity, ""); err != nil {
					t.Fatal(err)
				}
				before := state.values["sensitive:"+identity.SessionID]
				if err := m.CheckHTTPSecurity(r); err != nil {
					t.Fatalf("valid grant rejected: %v", err)
				}
				if state.values["sensitive:"+identity.SessionID] != before {
					t.Fatal("grant was extended")
				}
			})
		}
	}
}

func TestEnrollmentRequiresExistingEmailButAllowsFirstFactor(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, state := newVerificationTest(t)
	attachTestEmail(t, m)
	for _, endpoint := range []string{"/totp/setup", "/totp/confirm"} {
		for _, address := range []string{"", "owner@example.test"} {
			t.Run(endpoint+address, func(t *testing.T) {
				delete(state.values, "sensitive:"+identity.SessionID)
				setUserEmail(t, store, 3, address, address != "")
				r := httptest.NewRequest(http.MethodPost, endpoint, nil).WithContext(ctx)
				var want error
				if address != "" {
					want = ErrStepUpRequired
				}
				if err := m.CheckHTTPSecurity(r); !errors.Is(err, want) {
					t.Fatalf("email=%q: %v, want %v", address, err, want)
				}
				if address != "" {
					if _, err := m.grantSensitive(ctx, identity, m.emailCodes.digest("sensitive-binding", address)); err != nil {
						t.Fatal(err)
					}
					if err := m.CheckHTTPSecurity(r); err != nil {
						t.Fatal("verified mailbox did not allow enrollment", err)
					}
				}
			})
		}
	}
}

func TestMailDraftsDoNotRequireSensitiveVerification(t *testing.T) {
	t.Parallel()
	m, store, ctx, _, state := newVerificationTest(t)
	secret, _ := newTOTPSecret()
	setUserTOTP(t, store, m, 3, secret, true, 0)
	for _, endpoint := range []struct {
		method, target string
		sensitive      bool
	}{
		{http.MethodPost, "/mail-template", false},
		{http.MethodPost, "/mail-template/", false},
		{http.MethodPatch, "/mail-template/7", false},
		{http.MethodPatch, "/mail-template/7/", false},
		{http.MethodGet, "/mail-template/7", false},
		{http.MethodPost, "/mail-template/7/publish", true},
		{http.MethodPost, "/mail-template/7/test-send", true},
		{http.MethodDelete, "/mail-template/7", true},
		{http.MethodDelete, "/mail-template", true},
		{http.MethodPatch, "/mail-template/7/publish", true},
		{http.MethodPost, "/mail-template/7/other", true},
	} {
		t.Run(endpoint.method+endpoint.target, func(t *testing.T) {
			r := httptest.NewRequest(endpoint.method, endpoint.target, nil).WithContext(ctx)
			var want error
			if endpoint.sensitive {
				want = ErrStepUpRequired
			}
			if err := m.CheckHTTPSecurity(r); !errors.Is(err, want) {
				t.Fatalf("direct request: got %v, want %v", err, want)
			}
			if err := m.checkSensitiveRequest(r, endpoint.method, endpoint.target); !errors.Is(err, want) {
				t.Fatalf("gateway target: got %v, want %v", err, want)
			}
			if len(state.values) != 0 || len(state.attempts) != 0 {
				t.Fatal("draft or unverified request created sensitive state")
			}
		})
	}
}
