package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pashagolub/pgxmock/v5"
	"{{ .Computed.module_name_final }}/internal/modules/localization"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/config"
	"{{ .Computed.module_name_final }}/internal/common/server"
)

func TestIdentityValidator(t *testing.T) {
	localizer := localization.New()
	for _, enabled := range []bool{false, true} {
		for _, scenario := range []string{"valid", "reset required", "stale", "pending", "locked", "missing", "database failure", "session failure", "renamed", "changed code", "wrong session user", "wrong session version", "revoked"} {
			t.Run(scenario+map[bool]string{false: "/authorization-off", true: "/authorization-on"}[enabled], func(t *testing.T) {
				m, _, mock := newAuthTestModule(t)
				localizer = m.catalogSource.(*localization.Module)
				identity := authn.Identity{Methods: authn.Methods{Primary: authn.Password}, UserID: 3, Username: "readonly", Code: "EXP78RGH", CredentialVersion: 1}
				issued, err := m.sessions.Issue(t.Context(), identity, false)
				if err != nil {
					t.Fatal(err)
				}
				identity.SessionID = issued.SessionID
				switch scenario {
				case "session failure":
					m.sessions.store = identityReadFailureStore{SessionStore: m.sessions.store, err: errors.New("session storage unavailable")}
				case "wrong session user":
					identity.UserID++
				case "wrong session version":
					identity.CredentialVersion++
				case "revoked":
					if err := m.sessions.Revoke(t.Context(), identity.SessionID); err != nil {
						t.Fatal(err)
					}
				default:
					query := mock.ExpectQuery("SELECT username, code, status, credential_version").WithArgs(int64(3), "EXP78RGH")
					status, version, username, code := userStatusActive, int64(1), "readonly", "EXP78RGH"
					switch scenario {
					case "missing":
						query.WillReturnError(pgx.ErrNoRows)
					case "database failure":
						query.WillReturnError(pgconn.ErrConnClosed)
					default:
						switch scenario {
						case "stale":
							version = 2
						case "pending":
							status = userStatusPending
						case "locked":
							status = userStatusLocked
						case "renamed":
							username = "renamed"
						case "changed code":
							code = "NEWCODE1"
						}
						count := int64(1)
						if scenario == "reset required" {
							count = 0
						}
						query.WillReturnRows(pgxmock.NewRows([]string{"username", "code", "status", "credential_version", "login_count"}).AddRow(username, code, status, version, count))
					}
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
				// A protected business route authenticates even when permission checks are disabled.
				if scenario == "valid" && enabled {
					mock.ExpectQuery("WITH assigned AS").WithArgs(int64(3), "admin").WillReturnRows(permissionRows().AddRow("admin:update:account:profile", permissionConfig(localizer, "PATCH", "/change/pwd")))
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
				if scenario == "database failure" || scenario == "session failure" {
					want = http.StatusInternalServerError
					if response.Body.String() != `{"error_code":"HTTP_INTERNAL","msg":"internal server error"}` {
						t.Fatalf("storage failure response leaked details or continued to handler: %s", response.Body.String())
					}
				}
				if response.Code != want {
					t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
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
	m, _, mock := newAuthTestModule(t)
	identity := authn.Identity{Methods: authn.Methods{Primary: authn.Password}, UserID: 3, Username: "readonly", Code: "EXP78RGH", CredentialVersion: 1}
	issued, err := m.sessions.Issue(t.Context(), identity, false)
	if err != nil {
		t.Fatal(err)
	}
	identity.SessionID = issued.SessionID
	mock.ExpectQuery("SELECT username, code, status, credential_version").WithArgs(int64(3), "EXP78RGH").WillReturnRows(
		pgxmock.NewRows([]string{"username", "code", "status", "credential_version", "login_count"}).AddRow("readonly", "EXP78RGH", userStatusActive, int64(1), int64(0)),
	)
	validator := NewIdentityValidator(m.store, m.sessions)
	resolved, err := validator.ResolveIdentity(t.Context(), identity)
	if err != nil || !resolved.PasswordResetRequired {
		t.Fatalf("resolved identity: %#v %v", resolved, err)
	}
}

func TestIdentityValidatorPreservesStorageErrors(t *testing.T) {
	for _, source := range []string{"session", "database"} {
		for _, failure := range []error{errors.New("storage unavailable"), context.Canceled, context.DeadlineExceeded} {
			t.Run(source+"/"+failure.Error(), func(t *testing.T) {
				m, _, mock := newAuthTestModule(t)
				identity := authn.Identity{Methods: authn.Methods{Primary: authn.Password}, UserID: 3, Username: "readonly", Code: "EXP78RGH", CredentialVersion: 1}
				issued, err := m.sessions.Issue(t.Context(), identity, false)
				if err != nil {
					t.Fatal(err)
				}
				identity.SessionID = issued.SessionID
				if source == "session" {
					m.sessions.store = identityReadFailureStore{SessionStore: m.sessions.store, err: failure}
				} else {
					mock.ExpectQuery("SELECT username, code, status, credential_version").WithArgs(int64(3), "EXP78RGH").WillReturnError(failure)
				}
				validator := NewIdentityValidator(m.store, m.sessions)
				if _, err := validator.ResolveIdentity(t.Context(), identity); !errors.Is(err, failure) || errors.Is(err, authn.ErrUnauthorized) {
					t.Fatalf("identity error = %v, want underlying %v", err, failure)
				}
			})
		}
	}
}
