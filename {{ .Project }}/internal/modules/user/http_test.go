package user

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
	authmodule "{{ .Computed.module_name_final }}/internal/modules/auth"
)

type registrationCredentialsStub struct {
	input authmodule.EncryptedRegisterInput
}

func (s *registrationCredentialsStub) OpenRegistrationPassword(_ context.Context, input authmodule.EncryptedRegisterInput) (string, error) {
	s.input = input
	if input.Credential == "server-error" {
		return "", errors.New("challenge store unavailable")
	}
	if input.ChallengeID != "challenge" || input.Credential != "encrypted" {
		return "", authmodule.ErrInvalidRegistrationCredential
	}
	return "secret1", nil
}

func TestUserHTTP(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	credentials := &registrationCredentialsStub{}
	m.registrationCredentials = credentials
	if m.Name() != "/user" || !m.Idempotent() {
		t.Fatalf("identity: name=%q idempotent=%v", m.Name(), m.Idempotent())
	}
	handler := m.HTTP()
	request := func(method, target, body string, want int) string {
		t.Helper()
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(method, target, strings.NewReader(body)))
		if recorder.Code != want {
			t.Fatalf("%s %s: got %d body %s", method, target, recorder.Code, recorder.Body.String())
		}
		return recorder.Body.String()
	}

	// GET validation, not found, and ok.
	request(http.MethodGet, "/bad", "", http.StatusBadRequest)
	request(http.MethodGet, "/0", "", http.StatusBadRequest)
	request(http.MethodGet, "/999999", "", http.StatusNotFound)
	request(http.MethodGet, "/1", "", http.StatusOK)

	// POST validation, credential errors, missing refs, and create.
	request(http.MethodPost, "/", `{}`, http.StatusBadRequest)
	request(http.MethodPost, "/", `{`, http.StatusBadRequest)
	request(http.MethodPost, "/", `{"username":"operator_http","password":"secret1"}`, http.StatusBadRequest)
	request(http.MethodPost, "/", `{"username":"operator_http","challenge_id":"challenge","credential":"encrypted","status":0}`, http.StatusBadRequest)
	request(http.MethodPost, "/", `{"username":"operator_http","challenge_id":"challenge","credential":"server-error"}`, http.StatusInternalServerError)
	request(http.MethodPost, "/", `{"username":"missing_role","challenge_id":"challenge","credential":"encrypted","role_id":999999}`, http.StatusNotFound)
	request(http.MethodPost, "/", `{"username":"missing_act","challenge_id":"challenge","credential":"encrypted","action_codes":["NOEXIST1"]}`, http.StatusNotFound)

	createBody := request(http.MethodPost, "/", `{"username":"operator_http","challenge_id":"challenge","credential":"encrypted","action_codes":[]}`, http.StatusOK)
	if credentials.input.ChallengeID != "challenge" || credentials.input.Credential != "encrypted" {
		t.Fatalf("credential input: %#v", credentials.input)
	}
	var created struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal([]byte(createBody), &created); err != nil || created.ID <= 0 {
		t.Fatalf("decode created: %s %v", createBody, err)
	}
	idPath := "/" + strconv.FormatInt(created.ID, 10)

	// PATCH & account action validation.
	request(http.MethodPatch, "/bad", `{}`, http.StatusBadRequest)
	request(http.MethodPatch, idPath, `{}`, http.StatusBadRequest)
	request(http.MethodPatch, idPath, `{"password":"secret2"}`, http.StatusBadRequest)
	request(http.MethodPatch, idPath, `{"challenge_id":"challenge"}`, http.StatusBadRequest)
	request(http.MethodPost, idPath+"/reset-password", `{"challenge_id":"challenge","credential":"server-error"}`, http.StatusInternalServerError)
	request(http.MethodPost, idPath+"/reset-password", `{"challenge_id":"bad","credential":"bad"}`, http.StatusBadRequest)
	request(http.MethodPatch, idPath, `{"status":2,"lockExpire":0}`, http.StatusBadRequest)
	request(http.MethodPatch, idPath, `{"status":2,"lock_expired_at":0}`, http.StatusBadRequest)
	request(http.MethodPatch, idPath, `{"status":1}`, http.StatusBadRequest)
	request(http.MethodPatch, idPath, `{"challenge_id":"challenge","credential":"encrypted"}`, http.StatusBadRequest)
	request(http.MethodPatch, idPath, `{"metadata":{"lock_expired_at":0}}`, http.StatusBadRequest)
	request(http.MethodPatch, idPath, `{"review_decision":"approve","username":"mix"}`, http.StatusBadRequest)
	request(http.MethodPost, "/bad/lock", `{"lock_expired_at":0}`, http.StatusBadRequest)
	request(http.MethodPost, idPath+"/lock", `{}`, http.StatusBadRequest)
	request(http.MethodPost, "/bad/unlock", "", http.StatusBadRequest)
	request(http.MethodPost, idPath+"/unlock", `{"extra":1}`, http.StatusBadRequest)
	request(http.MethodPost, "/bad/reset-password", `{}`, http.StatusBadRequest)
	request(http.MethodPost, idPath+"/reset-password", `{"password":"secret"}`, http.StatusBadRequest)

	// Lock, unlock, pending review approve, reset-password, and profile update.
	request(http.MethodPost, idPath+"/lock", `{"lock_expired_at":0}`, http.StatusOK)
	request(http.MethodPost, idPath+"/unlock", "", http.StatusOK)
	dbtest.Exec(t, store, `UPDATE t_user SET status = 0 WHERE id = $1`, created.ID)
	request(http.MethodPatch, idPath, `{"review_decision":"reject","reject_reason":"need info"}`, http.StatusOK)
	request(http.MethodPatch, idPath, `{"review_decision":"approve"}`, http.StatusOK)
	request(http.MethodPost, idPath+"/reset-password", `{"challenge_id":"challenge","credential":"encrypted"}`, http.StatusOK)
	request(http.MethodPatch, idPath, `{"username":"updated_http"}`, http.StatusOK)
	request(http.MethodPatch, "/999999", `{"username":"missing_u"}`, http.StatusNotFound)
	request(http.MethodPatch, idPath, `{"role_id":999999}`, http.StatusNotFound)
	request(http.MethodPatch, idPath, `{"action_codes":["NOEXIST1"]}`, http.StatusNotFound)

	// Forbidden responses when permission policy denies mutations.
	m.SetPermissionAdministration(userPermissionPolicy{})
	request(http.MethodPost, "/", `{"username":"denied_u","challenge_id":"challenge","credential":"encrypted","role_id":1}`, http.StatusForbidden)
	request(http.MethodPatch, idPath, `{"username":"denied_u"}`, http.StatusForbidden)
	request(http.MethodDelete, idPath, "", http.StatusForbidden)
	m.SetPermissionAdministration(nil)

	// List query validation and OK responses.
	request(http.MethodDelete, "/bad", "", http.StatusBadRequest)
	request(http.MethodGet, "/?status=wrong", "", http.StatusBadRequest)
	request(http.MethodGet, "/?status=1,wrong", "", http.StatusBadRequest)
	request(http.MethodGet, "/?status=1&status=2", "", http.StatusBadRequest)
	request(http.MethodGet, "/?status=3", "", http.StatusBadRequest)
	request(http.MethodGet, "/?p=x", "", http.StatusBadRequest)
	request(http.MethodGet, "/?p=1&p=2", "", http.StatusBadRequest)
	request(http.MethodGet, "/?s=x", "", http.StatusBadRequest)
	request(http.MethodGet, "/?s=1&s=2", "", http.StatusBadRequest)
	request(http.MethodGet, "/?exclude_user_group_id=bad", "", http.StatusBadRequest)
	request(http.MethodGet, "/?exclude_user_group_id=1&exclude_user_group_id=2", "", http.StatusBadRequest)
	request(http.MethodGet, "/?exclude_user_group_id=0", "", http.StatusBadRequest)

	listBody := request(http.MethodGet, "/?username=no_such_user_xyz", "", http.StatusOK)
	if !strings.Contains(listBody, `"t":0`) || strings.Contains(listBody, `"total"`) {
		t.Fatalf("list response: %s", listBody)
	}
	request(http.MethodGet, "/?p=1&s=2&status=1", "", http.StatusOK)
	request(http.MethodGet, "/?status=0,2", "", http.StatusOK)
	request(http.MethodGet, "/?exclude_user_group_id=1", "", http.StatusOK)

	// Delete created user and 404 on missing user.
	request(http.MethodDelete, idPath, "", http.StatusOK)
	request(http.MethodDelete, "/999999", "", http.StatusNotFound)

	// Database errors map to 500 Internal Server Error.
	rawHandler := newRawTestModule(t).HTTP()
	for _, target := range []string{"/1", "/"} {
		w := httptest.NewRecorder()
		rawHandler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("GET %s on empty schema: %d %s", target, w.Code, w.Body.String())
		}
	}
}

func TestUserLastLoggedInRangeHTTP(t *testing.T) {
	t.Parallel()
	m, _ := newTestModule(t)
	handler := m.HTTP()
	request := func(query string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/?"+query, nil))
		if w.Code != want {
			t.Fatalf("%s: %d %s", query, w.Code, w.Body.String())
		}
	}
	for _, query := range []string{
		"last_logged_in_from=", "last_logged_in_to=", "last_logged_in_from=-1", "last_logged_in_to=-1",
		"last_logged_in_from=bad", "last_logged_in_to=1.5", "last_logged_in_from=9007199254740992", "last_logged_in_to=9223372036854775808",
		"last_logged_in_from=1&last_logged_in_from=2", "last_logged_in_to=1&last_logged_in_to=2",
		"last_logged_in_from=2&last_logged_in_to=2", "last_logged_in_from=3&last_logged_in_to=2",
	} {
		request(query, http.StatusBadRequest)
	}
	request("last_logged_in_from=0", http.StatusOK)
	request("last_logged_in_to=9007199254740991", http.StatusOK)
	request("last_logged_in_from=100&last_logged_in_to=200&status=1", http.StatusOK)
}

func TestUserKeywordHTTP(t *testing.T) {
	t.Parallel()
	m, _ := newTestModule(t)
	handler := m.HTTP()
	for _, query := range []string{"q=one&q=two", "q=%zz"} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/?"+query, nil))
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("invalid keyword %q: %d", query, recorder.Code)
		}
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/?q=+Mixed%25_!+", nil))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"t":0`) {
		t.Fatalf("keyword: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestUserHTTPFailureLogsAreQueryableWithoutCredentials(t *testing.T) {
	for _, tc := range []struct {
		name, method, target, body, operation string
		userID                                int64
		count                                 int
	}{
		{
			name: "get", method: http.MethodGet, target: "/42?token=query-secret", operation: "get_user", userID: 42,
		},
		{
			name: "delete", method: http.MethodDelete, target: "/42,43?token=query-secret", operation: "delete_users", count: 2,
		},
		{
			name: "credential", method: http.MethodPost, target: "/?token=query-secret", operation: "decrypt_user_creation_credential",
			body: `{"username":"private-username","challenge_id":"challenge-secret","credential":"server-error"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newRawTestModule(t)
			m.registrationCredentials = &registrationCredentialsStub{}
			handler := m.HTTP()
			var logs bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
			defer slog.SetDefault(previous)

			request := httptest.NewRequest(tc.method, tc.target, strings.NewReader(tc.body))
			request.Header.Set("Authorization", "Bearer header-secret")
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			if recorder.Code != http.StatusInternalServerError {
				t.Fatalf("status = %d: %s", recorder.Code, recorder.Body.String())
			}
			var entry map[string]any
			if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
				t.Fatalf("decode failure log: %v: %s", err, logs.String())
			}
			if entry["operation"] != tc.operation || entry["outcome"] != "failure" || entry["error"] == "" {
				t.Fatalf("unexpected log entry: %#v", entry)
			}
			if tc.userID != 0 && entry["user_id"] != float64(tc.userID) {
				t.Fatalf("user_id is not numeric: %#v", entry["user_id"])
			}
			if tc.count != 0 && entry["count"] != float64(tc.count) {
				t.Fatalf("count is not numeric: %#v", entry["count"])
			}
			for _, secret := range []string{"query-secret", "header-secret", "private-username", "challenge-secret", "server-error"} {
				if strings.Contains(logs.String(), secret) {
					t.Fatalf("request secret %q leaked: %s", secret, logs.String())
				}
			}
		})
	}
}
