package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/config"
	"{{ .Computed.module_name_final }}/internal/common/idempotency"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/common/server"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
	"{{ .Computed.module_name_final }}/internal/modules/msg"
)

func encryptedResetInput(t *testing.T, c *Credentials, id, password, typ string) EncryptedPasswordResetInput {
	t.Helper()
	enc, err := jose.NewEncrypter(credentialContentAlgorithm, jose.Recipient{Algorithm: credentialKeyAlgorithm, Key: &c.privateKey.PublicKey, KeyID: c.keyID}, (&jose.EncrypterOptions{}).WithType(jose.ContentType(typ)))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]string{"challenge_id": id, "new_password": password})
	object, err := enc.Encrypt(raw)
	if err != nil {
		t.Fatal(err)
	}
	value, err := object.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return EncryptedPasswordResetInput{ChallengeID: id, Credential: value}
}

func TestResetCredentialBinding(t *testing.T) {
	t.Parallel()
	c := newCredentialTestManager(t, time.Minute)
	for _, scenario := range []string{"valid", "wrong user", "wrong purpose", "wrong type", "empty password"} {
		t.Run(scenario, func(t *testing.T) {
			challenge, err := c.PasswordResetChallenge(t.Context(), 3)
			if err != nil {
				t.Fatal(err)
			}
			userID, typ, password := int64(3), passwordResetCredentialType, "new-secret"
			switch scenario {
			case "wrong user":
				userID = 4
			case "wrong type":
				typ = passwordCredentialType
			case "wrong purpose":
				challenge, err = c.PasswordChangeChallenge(t.Context(), 3)
			case "empty password":
				password = ""
			}
			if err != nil {
				t.Fatal(err)
			}
			input := encryptedResetInput(t, c, challenge.ChallengeID, password, typ)
			opened, err := c.OpenPasswordReset(t.Context(), userID, input)
			if scenario == "valid" {
				if err != nil || opened.NewPassword != password {
					t.Fatalf("open: %#v %v", opened, err)
				}
				if _, err := c.OpenPasswordReset(t.Context(), 3, input); !errors.Is(err, ErrInvalidPasswordCredential) {
					t.Fatalf("replay: %v", err)
				}
			} else if !errors.Is(err, ErrInvalidPasswordCredential) {
				t.Fatalf("open: %v", err)
			}
		})
	}
}

func TestPasswordResetTransactions(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	if _, err := m.ResetPassword(context.Background(), PasswordResetInput{NewPassword: "secret1"}); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	ctx := authenticatedContext(t, manager, m.sessions)
	if _, err := m.ResetPassword(ctx, PasswordResetInput{NewPassword: "   "}); !errors.Is(err, ErrInvalidPasswordReset) {
		t.Fatal(err)
	}

	for _, scenario := range []string{"same password", "already reset", "stale", "locked", "success"} {
		t.Run(scenario, func(t *testing.T) {
			dbtest.Exec(t, store, `UPDATE t_user SET status=$1, lock_expired_at=NULL WHERE id=3`, userStatusActive)
			dbtest.Exec(t, store, `UPDATE t_user_security SET password_hash=$1, credential_version=1, login_count=0 WHERE user_id=3`, passwordHash(t, authTestPassword))
			ctx := authenticatedContext(t, manager, m.sessions)
			oldIdentity, _ := authn.FromContext(ctx)
			password := "new-secret"
			switch scenario {
			case "stale":
				dbtest.Exec(t, store, `UPDATE t_user_security SET credential_version=2 WHERE user_id=3`)
			case "locked":
				dbtest.Exec(t, store, `UPDATE t_user SET status=$1, lock_expired_at=$2 WHERE id=3`, userStatusLocked, time.Now().Add(time.Hour).UnixMilli())
			case "already reset":
				dbtest.Exec(t, store, `UPDATE t_user_security SET login_count=1 WHERE user_id=3`)
			case "same password":
				password = authTestPassword
			}
			result, err := m.ResetPassword(ctx, PasswordResetInput{NewPassword: password})
			if scenario != "success" {
				if err == nil || result != nil {
					t.Fatalf("reset unexpectedly succeeded: %#v %v", result, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("reset: %#v %v", result, err)
			}
			identity, err := manager.Parse(result.AccessToken)
			if err != nil || identity.CredentialVersion != 2 || identity.SessionID == oldIdentity.SessionID {
				t.Fatalf("new identity: %#v %v", identity, err)
			}
			if _, err := m.sessions.ReadRefresh(ctx, result.RefreshToken); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestResetHTTPRestrictedSession(t *testing.T) {
	t.Parallel()
	m, _, store := newAuthTestModule(t)
	installAuthCatalog(t, m.catalogSource.(*localization.Module))
	clearUserPermissions(t, store, 3)
	grantCustomAction(t, store, 3, "TSTRST01", "admin:update:account:profile", `{"bindings":[{"resource_key":"admin:account:profile","operation":"update","feature_keys":["admin:account:profile:modify"]}]}`)
	manager, err := authn.New("test", authTestKey, time.Hour, NewIdentityValidator(m.store, m.sessions))
	if err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{false, true} {
		dbtest.Exec(t, store, `UPDATE t_user_security SET password_hash=$1, credential_version=1, login_count=0 WHERE user_id=3`, passwordHash(t, authTestPassword))
		identity := authn.Identity{Methods: authn.Methods{Primary: authn.Password}, UserID: 3, Username: "readonly", Code: "EXP78RGH", CredentialVersion: 1}
		session, err := m.sessions.Issue(t.Context(), identity, true)
		if err != nil {
			t.Fatal(err)
		}
		identity.SessionID = session.SessionID
		token, _, err := manager.Issue(identity)
		if err != nil {
			t.Fatal(err)
		}
		cfg := &config.Config{}
		cfg.Auth.Authorization.Enabled = enabled
		cfg.Idempotency.TTL = time.Minute
		messages := msg.New(m.store, pagination.Limits{MaxP: 10000, MaxS: 10000})
		handler, err := server.NewRouter(cfg, manager, idempotency.NewMemoryStore(), m, messages)
		if err != nil {
			t.Fatal(err)
		}
		request := func(method, path, body string, want int) *httptest.ResponseRecorder {
			t.Helper()
			r := httptest.NewRequest(method, path, strings.NewReader(body))
			r.Header.Set("Authorization", "Bearer "+token)
			r.Header.Set(permissionHeaderMethod, "GET")
			r.Header.Set(permissionHeaderPath, "/user")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != want {
				t.Fatalf("%s %s = %d %s", method, path, w.Code, w.Body.String())
			}
			if got := w.Header().Get("X-Password-Reset-Required"); got != "" {
				t.Fatalf("%s %s reset header = %q, want empty", method, path, got)
			}
			return w
		}
		for _, path := range []string{"/info", "/permission", "/msg/unread-count"} {
			request("GET", path, "", 403)
		}
		request("PATCH", "/change/pwd", "{}", 403)
		request("POST", "/challenge", `{"purpose":"password_change"}`, 403)
		response := request("POST", "/challenge", `{"purpose":"password_reset"}`, 200)
		var challenge CredentialChallenge
		if err := json.Unmarshal(response.Body.Bytes(), &challenge); err != nil {
			t.Fatal(err)
		}
		request("PATCH", "/reset/pwd", `{"new_password":"plaintext"}`, 400)
		request("PATCH", "/reset/pwd", `{} {}`, 400)
		request("PATCH", "/reset/pwd", `{"challenge_id":"bad","credential":"bad"}`, 400)
		input := encryptedResetInput(t, m.credentials, challenge.ChallengeID, "new-secret", passwordResetCredentialType)
		body, _ := json.Marshal(input)
		r := httptest.NewRequest(http.MethodPatch, "/reset/pwd", strings.NewReader(string(body)))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != 200 || w.Header().Get("X-Password-Reset-Required") != "" {
			t.Fatalf("reset HTTP: %d %s", w.Code, w.Body.String())
		}
		var result LoginResult
		if json.Unmarshal(w.Body.Bytes(), &result) != nil || result.AccessToken == "" {
			t.Fatal("invalid reset response")
		}
		assertNoPasswordResetPayload(t, w.Body.Bytes())
		renewed, err := m.sessions.ReadRefresh(t.Context(), result.RefreshToken)
		if err != nil || !renewed.RememberMe {
			t.Fatalf("remember me lost: %#v %v", renewed, err)
		}
	}
}

func TestPasswordResetPreservesSessionStorageError(t *testing.T) {
	t.Parallel()
	m, manager, _ := newAuthTestModule(t)
	ctx := authenticatedContext(t, manager, m.sessions)
	failure := errors.New("temporary session storage failure")
	m.sessions.store = identityReadFailureStore{SessionStore: m.sessions.store, err: failure}
	if _, err := m.ResetPassword(ctx, PasswordResetInput{NewPassword: "new-secret"}); !errors.Is(err, failure) || errors.Is(err, ErrUnauthorized) {
		t.Fatalf("session storage failure was not preserved: %v", err)
	}
}
