package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/config"
	"{{ .Computed.module_name_final }}/internal/common/server"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

func TestIdentityValidator(t *testing.T) {
	t.Parallel()
	m, _, store := newAuthTestModule(t)
	localizer := m.catalogSource.(*localization.Module)
	installAuthCatalog(t, localizer)
	clearUserPermissions(t, store, 3)
	grantCustomAction(t, store, 3, "TSTCHPWD", "admin:update:account:profile", permissionConfig(localizer, "PATCH", "/change/pwd"))

	resetUser3 := func() {
		dbtest.Exec(t, store, `UPDATE t_user SET username='readonly', code='EXP78RGH', status=$1, lock_expired_at=NULL WHERE id=3`, userStatusActive)
		dbtest.Exec(t, store, `UPDATE t_user_security SET credential_version=1, login_count=1 WHERE user_id=3`)
	}

	baseSessionStore := m.sessions.store
	for _, enabled := range []bool{false, true} {
		for _, scenario := range []string{"valid", "reset required", "stale", "pending", "locked", "missing", "session failure", "renamed", "changed code", "wrong session user", "wrong session version", "revoked"} {
			t.Run(scenario+map[bool]string{false: "/authorization-off", true: "/authorization-on"}[enabled], func(t *testing.T) {
				resetUser3()
				m.sessions.store = baseSessionStore
				identity := authn.Identity{Methods: authn.Methods{Primary: authn.Password}, UserID: 3, Username: "readonly", Code: "EXP78RGH", CredentialVersion: 1}
				issued, err := m.sessions.Issue(t.Context(), identity, false)
				if err != nil {
					t.Fatal(err)
				}
				identity.SessionID = issued.SessionID
				switch scenario {
				case "session failure":
					m.sessions.store = identityReadFailureStore{SessionStore: baseSessionStore, err: errors.New("session storage unavailable")}
				case "wrong session user":
					identity.UserID++
				case "wrong session version":
					identity.CredentialVersion++
				case "revoked":
					if err := m.sessions.Revoke(t.Context(), identity.SessionID); err != nil {
						t.Fatal(err)
					}
				case "missing":
					identity.UserID = 99999
					issued2, err := m.sessions.Issue(t.Context(), identity, false)
					if err != nil {
						t.Fatal(err)
					}
					identity.SessionID = issued2.SessionID
				case "stale":
					dbtest.Exec(t, store, `UPDATE t_user_security SET credential_version=2 WHERE user_id=3`)
				case "pending":
					dbtest.Exec(t, store, `UPDATE t_user SET status=$1 WHERE id=3`, userStatusPending)
				case "locked":
					dbtest.Exec(t, store, `UPDATE t_user SET status=$1, lock_expired_at=$2 WHERE id=3`, userStatusLocked, time.Now().Add(time.Hour).UnixMilli())
				case "renamed":
					dbtest.Exec(t, store, `UPDATE t_user SET username='renamed' WHERE id=3`)
				case "changed code":
					dbtest.Exec(t, store, `UPDATE t_user SET code='NEWCODE1' WHERE id=3`)
				case "reset required":
					dbtest.Exec(t, store, `UPDATE t_user_security SET login_count=0 WHERE user_id=3`)
				}
				manager, err := authn.New("test", authTestKey, time.Hour, NewIdentityValidator(m.store, m.sessions))
				if err != nil {
					t.Fatal(err)
				}
				cfg := &config.Config{}
				cfg.Auth.Authorization.Enabled = enabled
				router, err := server.NewRouter(cfg, manager, nil, m)
				if err != nil {
					t.Fatal(err)
				}
				token, _, err := manager.Issue(identity)
				if err != nil {
					t.Fatal(err)
				}
				request := httptest.NewRequest(http.MethodPatch, "/change/pwd", strings.NewReader("{"))
				request.Header.Set("Authorization", "Bearer "+token)
				response := httptest.NewRecorder()
				router.ServeHTTP(response, request)
				want := http.StatusUnauthorized
				if scenario == "valid" {
					want = http.StatusBadRequest
				}
				if scenario == "reset required" {
					want = http.StatusForbidden
				}
				if scenario == "session failure" {
					want = http.StatusInternalServerError
					if response.Body.String() != `{"error_code":"HTTP_INTERNAL","msg":"internal server error"}` {
						t.Fatalf("storage failure response leaked details or continued to handler: %s", response.Body.String())
					}
				}
				if response.Code != want {
					t.Fatalf("status = %d, want %d, body = %s", response.Code, want, response.Body.String())
				}
			})
		}
	}
}

type identityReadFailureStore struct {
	SessionStore
	err error
}

func (s identityReadFailureStore) Get(context.Context, string) (string, error) {
	return "", s.err
}

func TestIdentityValidatorRequiresFirstLoginPasswordReset(t *testing.T) {
	t.Parallel()
	m, _, store := newAuthTestModule(t)
	dbtest.Exec(t, store, `UPDATE t_user_security SET login_count=0 WHERE user_id=3`)
	identity := authn.Identity{Methods: authn.Methods{Primary: authn.Password}, UserID: 3, Username: "readonly", Code: "EXP78RGH", CredentialVersion: 1}
	issued, err := m.sessions.Issue(t.Context(), identity, false)
	if err != nil {
		t.Fatal(err)
	}
	identity.SessionID = issued.SessionID
	validator := NewIdentityValidator(m.store, m.sessions)
	resolved, err := validator.ResolveIdentity(t.Context(), identity)
	if err != nil || !resolved.PasswordResetRequired {
		t.Fatalf("resolved identity: %#v %v", resolved, err)
	}
}

func TestIdentityValidatorPreservesStorageErrors(t *testing.T) {
	t.Parallel()
	m, _, _ := newAuthTestModule(t)
	baseStore := m.sessions.store
	for _, failure := range []error{errors.New("storage unavailable"), context.Canceled, context.DeadlineExceeded} {
		t.Run("session/"+failure.Error(), func(t *testing.T) {
			m.sessions.store = baseStore
			identity := authn.Identity{Methods: authn.Methods{Primary: authn.Password}, UserID: 3, Username: "readonly", Code: "EXP78RGH", CredentialVersion: 1}
			issued, err := m.sessions.Issue(t.Context(), identity, false)
			if err != nil {
				t.Fatal(err)
			}
			identity.SessionID = issued.SessionID
			m.sessions.store = identityReadFailureStore{SessionStore: baseStore, err: failure}
			validator := NewIdentityValidator(m.store, m.sessions)
			if _, err := validator.ResolveIdentity(t.Context(), identity); !errors.Is(err, failure) || errors.Is(err, authn.ErrUnauthorized) {
				t.Fatalf("identity error = %v, want underlying %v", err, failure)
			}
		})
	}
	t.Run("database/context canceled", func(t *testing.T) {
		m.sessions.store = baseStore
		identity := authn.Identity{Methods: authn.Methods{Primary: authn.Password}, UserID: 3, Username: "readonly", Code: "EXP78RGH", CredentialVersion: 1}
		issued, err := m.sessions.Issue(t.Context(), identity, false)
		if err != nil {
			t.Fatal(err)
		}
		identity.SessionID = issued.SessionID
		validator := NewIdentityValidator(m.store, m.sessions)
		if _, err := validator.ResolveIdentity(canceledContext(t), identity); !errors.Is(err, context.Canceled) || errors.Is(err, authn.ErrUnauthorized) {
			t.Fatalf("database identity error = %v, want context.Canceled", err)
		}
	})
}
