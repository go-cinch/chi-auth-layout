package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pashagolub/pgxmock/v5"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/config"
	"{{ .Computed.module_name_final }}/internal/common/server"
)

func TestAuthenticatedChallengeAndChangePasswordHTTP(t *testing.T) {
	m, authenticator, mock, _, request := newAuthHTTPTest(t)
	token := issueTestAccessToken(t, m, authenticator)

	request(http.MethodPost, "/challenge", `{`, token, http.StatusBadRequest)
	request(http.MethodPost, "/challenge", `{} {}`, token, http.StatusBadRequest)
	request(http.MethodPost, "/challenge", `{"purpose":"login"}`, token, http.StatusBadRequest)
	request(http.MethodPost, "/challenge", `{"purpose":"totp_setup"}`, token, http.StatusServiceUnavailable)
	request(http.MethodPost, "/challenge", `{"purpose":"sensitive"}`, token, http.StatusOK)
	request(http.MethodPost, "/challenge", `{"purpose":"email_bind"}`, token, http.StatusOK)
	request(http.MethodPost, "/challenge", `{"purpose":"email_unbind"}`, token, http.StatusOK)

	passwordChallengeRecorder := request(http.MethodPost, "/challenge", `{"purpose":"password_change"}`, token, http.StatusOK)
	if passwordChallengeRecorder.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("password challenge cache control = %q", passwordChallengeRecorder.Header().Get("Cache-Control"))
	}
	var passwordChallenge CredentialChallenge
	if err := json.Unmarshal(passwordChallengeRecorder.Body.Bytes(), &passwordChallenge); err != nil {
		t.Fatalf("password challenge response: %s %v", passwordChallengeRecorder.Body.String(), err)
	}
	if err := m.credentials.consumeChallenge(t.Context(), passwordChallenge.ChallengeID, passwordCredentialType, 3, ErrInvalidPasswordCredential); err != nil {
		t.Fatalf("password challenge purpose: %v", err)
	}

	request(http.MethodPatch, "/change/pwd", `{`, token, http.StatusBadRequest)
	request(http.MethodPatch, "/change/pwd", `{} {}`, token, http.StatusBadRequest)
	request(http.MethodPatch, "/change/pwd", `{"old_password":"`+authTestPassword+`","new_password":"new-secret"}`, token, http.StatusBadRequest)
	request(http.MethodPatch, "/change/pwd", `{"challenge_id":"missing","credential":"invalid"}`, token, http.StatusBadRequest)
	passwordChangeBody := func(oldPassword, newPassword string, captcha ...PasswordChangeInput) string {
		t.Helper()
		input := encryptedPasswordChangeInput(t, m.credentials, 3, oldPassword, newPassword, captcha...)
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	var passwordFailure PasswordChangeFailureResponse
	for attempt := 1; attempt <= 3; attempt++ {
		expectPasswordChangeLock(mock, false)
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT password, credential_version FROM t_user").WithArgs(int64(3), "EXP78RGH").WillReturnRows(
			pgxmock.NewRows([]string{"password", "credential_version"}).AddRow(passwordHash(t, authTestPassword), int64(1)),
		)
		mock.ExpectRollback()
		failureRecorder := request(http.MethodPatch, "/change/pwd", passwordChangeBody("wrong-password", "new-secret"), token, http.StatusBadRequest)
		if attempt == 3 {
			if err := json.Unmarshal(failureRecorder.Body.Bytes(), &passwordFailure); err != nil || !passwordFailure.CaptchaRequired || passwordFailure.Captcha == nil || passwordFailure.Msg != ErrIncorrectPassword.Error() {
				t.Fatalf("password captcha failure: %s %v", failureRecorder.Body.String(), err)
			}
		}
	}
	expectPasswordChangeLock(mock, false)
	missingCaptchaRecorder := request(http.MethodPatch, "/change/pwd", passwordChangeBody(authTestPassword, "new-secret"), token, http.StatusBadRequest)
	if err := json.Unmarshal(missingCaptchaRecorder.Body.Bytes(), &passwordFailure); err != nil || passwordFailure.Captcha == nil || passwordFailure.Msg != ErrPointCaptchaRequired.Error() {
		t.Fatalf("missing password captcha: %s %v", missingCaptchaRecorder.Body.String(), err)
	}
	answer := storedPointCaptchaAnswer(t, m.captcha.store.(*memoryPointCaptchaStore), passwordFailure.Captcha.CaptchaID)
	expectPasswordChangeLock(mock, false)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT password, credential_version FROM t_user").WithArgs(int64(3), "EXP78RGH").WillReturnRows(
		pgxmock.NewRows([]string{"password", "credential_version"}).AddRow(passwordHash(t, authTestPassword), int64(1)),
	)
	mock.ExpectExec("UPDATE t_user SET password").WithArgs(pgxmock.AnyArg(), pgxmock.AnyArg(), int64(3), "EXP78RGH").WillReturnResult(pgxmock.NewResult("EXEC", 1))
	mock.ExpectCommit()
	passwordChangeRecorder := request(http.MethodPatch, "/change/pwd", passwordChangeBody(authTestPassword, "new-secret", PasswordChangeInput{
		CaptchaID: passwordFailure.Captcha.CaptchaID, CaptchaPoints: answer.Points,
	}), token, http.StatusOK)
	if passwordChangeRecorder.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("password change cache control = %q", passwordChangeRecorder.Header().Get("Cache-Control"))
	}
	expectPasswordChangeLock(mock, true)
	lockedPasswordRecorder := request(http.MethodPatch, "/change/pwd", passwordChangeBody(authTestPassword, "another-secret"), token, http.StatusForbidden)
	if err := json.Unmarshal(lockedPasswordRecorder.Body.Bytes(), &passwordFailure); err != nil || passwordFailure.Msg != ErrPasswordChangeLocked.Error() || passwordFailure.CaptchaRequired {
		t.Fatalf("locked password change: %s %v", lockedPasswordRecorder.Body.String(), err)
	}
}

func TestConfiguredAuthPathPreservesResetRestriction(t *testing.T) {
	for _, prefix := range []string{"", "/auth"} {
		t.Run(prefix, func(t *testing.T) {
			m, _, mock := newAuthTestModule(t)
			m.httpPath = prefix
			manager, err := authn.New("test", authTestKey, time.Hour, NewIdentityValidator(m.store, m.sessions))
			if err != nil {
				t.Fatal(err)
			}
			token := issueTestAccessToken(t, m, manager)
			cfg := &config.Config{}
			cfg.Auth.Path = prefix
			handler, err := server.NewRouter(cfg, manager, nil, m)
			if err != nil {
				t.Fatal(err)
			}
			for _, test := range []struct {
				method, path, body string
				want               int
			}{
				{"GET", "/info", "", 403},
				{"PATCH", "/change/pwd", "{}", 403},
				{"POST", "/challenge", `{"purpose":"password_change"}`, 403},
				{"POST", "/challenge", `{"purpose":"password_reset"}`, 200},
				{"PATCH", "/reset/pwd", "{}", 400},
			} {
				mock.ExpectQuery("SELECT username, code, status, credential_version, login_count").WithArgs(int64(3), "EXP78RGH").WillReturnRows(pgxmock.NewRows([]string{"username", "code", "status", "credential_version", "login_count"}).AddRow("readonly", "EXP78RGH", 1, 1, 0))
				r := httptest.NewRequest(test.method, prefix+test.path, strings.NewReader(test.body))
				r.Header.Set("Authorization", "Bearer "+token)
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, r)
				if response.Code != test.want {
					t.Fatalf("%s %s: %d want %d: %s", test.method, prefix+test.path, response.Code, test.want, response.Body.String())
				}
			}
		})
	}
}
