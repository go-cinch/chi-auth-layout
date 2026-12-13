package audit

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/auditctx"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"github.com/go-chi/chi/v5"
)

func TestHTTP(t *testing.T) {
	t.Parallel()
	m, store := openModule(t)
	if m.Name() != "/audit" {
		t.Fatal(m.Name())
	}

	now := time.Now().UnixMilli()
	mustRecord(t, m, auditctx.Event{
		Kind:              "login",
		UserID:            7,
		Username:          "alice",
		Module:            "auth",
		Method:            http.MethodPost,
		Path:              "/pub/login",
		IP:                "127.0.0.1",
		UserAgent:         "agent",
		TraceID:           "trace-login",
		Status:            200,
		DurationMS:        12,
		Operation:         "login",
		ResourceType:      "session",
		StepUpFingerprint: "fp-1",
		StepUpVerifiedAt:  now - 500,
		Header:            json.RawMessage(`{"x-test":"header"}`),
		RequestParams:     json.RawMessage(`{"input":1}`),
		ResponseParams:    json.RawMessage(`{"output":2}`),
		OccurredAt:        now,
	})
	mustRecord(t, m, auditctx.Event{
		Kind:           "operation",
		UserID:         7,
		Username:       "alice",
		Module:         "user",
		Method:         http.MethodPatch,
		Path:           "/user/7",
		IP:             "127.0.0.1",
		TraceID:        "trace-op",
		Status:         200,
		DurationMS:     18,
		Operation:      "update",
		ResourceType:   "user",
		ResourceID:     "7",
		Header:         json.RawMessage(`{"x-op":"1"}`),
		RequestParams:  json.RawMessage(`{"nickname":"Alice"}`),
		ResponseParams: json.RawMessage(`{"ok":true}`),
		OccurredAt:     now,
	})
	loginID := latestEventID(t, store, "login")
	opID := latestEventID(t, store, "operation")

	router := chi.NewRouter()
	router.Mount("/audit", m.HTTP())
	handler := http.Handler(router)

	rawRouter := chi.NewRouter()
	rawRouter.Mount("/audit", openRawModule(t).HTTP())
	rawHandler := http.Handler(rawRouter)

	call := func(h http.Handler, target string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
		if w.Code != status {
			t.Fatalf("%s = %d %s", target, w.Code, w.Body.String())
		}
		return w.Body.String()
	}

	for _, q := range []string{"p=", "p=1&p=2", "p=bad", "s=2147483648", "from=bad", "from=-1", "to=-1", "result=bad", "time_zone=missing", "q=%ZZ", "weekday=0", "hour=8", "weekday=0&hour=24", "weekday=7&hour=0", "weekday=0&weekday=1&hour=8", "hour=no&weekday=0", "sort=invalid", "username=a&username=b", "user_id=", "user_id=0", "user_id=-1", "user_id=bad", "user_id=9223372036854775808", "user_id=1&user_id=2"} {
		call(handler, "/audit/login?"+q, 400)
	}
	call(handler, "/audit/operation?p=bad", 400)
	call(handler, "/audit/operation?result=mfa_challenge", 400)
	for _, route := range []string{"summary", "option", "export"} {
		call(handler, "/audit/login/"+route+"?p=bad", 400)
		call(handler, "/audit/operation/"+route+"?p=bad", 400)
	}
	for _, q := range []string{"f=", "f=metrics&f=trend", "f=unknown", "f=metrics,metrics", "f=metrics,", "f=%zz"} {
		call(handler, "/audit/login/summary?"+q, 400)
	}
	call(handler, "/audit/operation/summary?f=unknown", 400)

	if body := call(handler, "/audit/operation/summary?f=modules", 200); !strings.Contains(body, `"modules":[{"name":"user"`) || strings.Contains(body, `"success_rate":`) || strings.Contains(body, `"trend":`) {
		t.Fatal(body)
	}

	for _, q := range []string{"f=", "f=id,id", "f=unknown", "f=id&f=header", "broken=%ZZ"} {
		call(handler, fmt.Sprintf("/audit/login/detail/%d?%s", loginID, q), 400)
	}
	call(handler, "/audit/login/detail/abc", 400)
	call(handler, "/audit/login/detail/0", 400)
	call(handler, "/audit/login/missing", 404)
	call(handler, "/audit/operation/detail/abc", 400)
	call(handler, fmt.Sprintf("/audit/operation/detail/%d?f=unknown", opID), 400)

	call(handler, "/audit/login/detail/999999", 404)
	call(handler, fmt.Sprintf("/audit/login/detail/%d", loginID), 200)
	call(rawHandler, fmt.Sprintf("/audit/login/detail/%d", loginID), 500)

	call(handler, "/audit/operation/detail/999999", 404)
	call(handler, fmt.Sprintf("/audit/operation/detail/%d", opID), 200)
	call(rawHandler, fmt.Sprintf("/audit/operation/detail/%d", opID), 500)

	call(handler, "/audit/login?p=1&s=10", 200)
	call(rawHandler, "/audit/login", 500)
	call(handler, "/audit/operation?p=1&s=10", 200)
	call(rawHandler, "/audit/operation", 500)

	call(handler, "/audit/login/option", 200)
	call(rawHandler, "/audit/login/option", 500)
	call(handler, "/audit/operation/option", 200)
	call(rawHandler, "/audit/operation/option", 500)

	call(handler, "/audit/login/summary", 200)
	call(rawHandler, "/audit/login/summary", 500)
	call(handler, "/audit/operation/summary", 200)
	call(rawHandler, "/audit/operation/summary", 500)

	body := call(handler, "/audit/login/export", 200)
	if !strings.Contains(body, "alice") || !strings.Contains(body, "outcome") || strings.Contains(body, "password") {
		t.Fatal(body)
	}
	call(rawHandler, "/audit/login/export", 500)

	opBody := call(handler, "/audit/operation/export", 200)
	if !strings.Contains(opBody, "alice") || strings.Contains(opBody, "outcome") {
		t.Fatal(opBody)
	}
	call(rawHandler, "/audit/operation/export", 500)

	for _, s := range []string{"=SUM(1)", " +1", "-1", "@cmd"} {
		if !strings.HasPrefix(csvSafe(s), "'") {
			t.Fatal(s)
		}
	}
	if csvSafe("alice") != "alice" {
		t.Fatal("csv")
	}

	manager, err := authn.New("audit-test", strings.Repeat("k", 64), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := manager.Issue(authn.Identity{Methods: authn.Methods{Primary: authn.Password}, UserID: 7, Username: "alice", Code: "ALICE007", CredentialVersion: 1})
	if err != nil {
		t.Fatal(err)
	}
	callSelf := func(h http.Handler, target string, status int, authenticated bool) string {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, target, nil)
		if authenticated {
			r.Header.Set("Authorization", "Bearer "+token)
			var authErr error
			r, authErr = manager.AuthenticateRequest(r)
			if authErr != nil {
				t.Fatal(authErr)
			}
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s = %d %s", target, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	for _, route := range []string{"/audit/self/login", "/audit/self/operation"} {
		callSelf(handler, route, 401, false)
		for _, q := range []string{"username=bob", "username=", "user_id=2", "user_id=", "p=bad", "q=%ZZ", "f=", "f=unknown"} {
			callSelf(handler, route+"?"+q, 400, true)
		}
	}
	callSelf(handler, "/audit/self/operation?result=mfa_challenge", 400, true)

	callSelf(handler, "/audit/self/login?p=1&s=10", 200, true)
	callSelf(rawHandler, "/audit/self/login", 500, true)
	callSelf(handler, "/audit/self/operation?p=1&s=10", 200, true)
	callSelf(rawHandler, "/audit/self/operation", 500, true)
}

func TestAuditTargets(t *testing.T) {
	t.Parallel()
	m := &Module{}
	cases := []struct{ method, path, kind, operation, id string }{
		{"POST", "/pub/login", "login", "login", ""},
		{"GET", "/pub/login", "", "", ""},
		{"POST", "/pub/register", "operation", "register", ""},
		{"PATCH", "/change/pwd", "operation", "change_password", ""},
		{"PATCH", "/reset/pwd", "operation", "reset_password", ""},
		{"POST", "/logout", "", "", ""},
		{"POST", "/pub/logout", "login", "logout", ""},
		{"PATCH", "/pub/logout", "", "", ""},
		{"POST", "/pub/challenge", "", "", ""},
		{"POST", "/pub/login/email-code", "operation", "send_login_email_code", ""},
		{"GET", "/pub/login/email-code", "", "", ""},
		{"POST", "/email/bind", "operation", "bind_email", ""},
		{"POST", "/email/change", "operation", "change_email", ""},
		{"POST", "/email/change/verify", "", "", ""},
		{"POST", "/email/change/code", "operation", "send_change_email_code", ""},
		{"PATCH", "/email/change/code", "", "", ""},
		{"PATCH", "/email/bind", "", "", ""},
		{"POST", "/email/code", "operation", "send_bind_email_code", ""},
		{"POST", "/email/sensitive-code", "operation", "send_sensitive_email_code", ""},
		{"POST", "/totp/recovery/confirm", "operation", "reset_totp", ""},
		{"POST", "/pub/totp/reset/confirm", "operation", "recover_totp_email", ""},
		{"PATCH", "/pub/totp/reset/confirm", "", "", ""},
		{"POST", "/totp/recovery/email-code", "operation", "send_totp_recovery_code", ""},
		{"POST", "/pub/totp/reset/email-code", "operation", "send_totp_reset_code", ""},
		{"PATCH", "/pub/totp/reset/email-code", "", "", ""},
		{"POST", "/email/unbind/request", "operation", "request_email_unlink", ""},
		{"POST", "/email/unbind", "operation", "unlink_email", ""},
		{"POST", "/pub/email/unbind/inspect", "", "", ""},
		{"POST", "/pub/email/unbind", "operation", "confirm_email_unlink", ""},
		{"POST", "/pub/email/recovery/inspect", "", "", ""},
		{"POST", "/pub/email/recovery/confirm", "operation", "confirm_email_recovery", ""},
		{"PATCH", "/pub/email/recovery/confirm", "", "", ""},
		{"GET", "/email/unbind/status", "", "", ""},
		{"PATCH", "/pub/email/unbind", "", "", ""},
		{"POST", "/other", "", "", ""},
		{"POST", "/user", "operation", "create", ""},
		{"PATCH", "/user/2", "operation", "update", "2"},
		{"POST", "/user/2/lock", "operation", "lock", "2"},
		{"POST", "/user/2/unlock", "operation", "unlock", "2"},
		{"POST", "/user/2/reset-password", "operation", "reset_password", "2"},
		{"PUT", "/role/2", "operation", "update", "2"},
		{"DELETE", "/user/2,3", "operation", "delete", "2,3"},
		{"PATCH", "/msg/inbox/4", "operation", "read", "4"},
		{"DELETE", "/msg/inbox/4", "operation", "delete_personal", "4"},
		{"POST", "/msg/inbox/read-all", "operation", "read_all", ""},
		{"POST", "/mail-template", "operation", "create", ""},
		{"PATCH", "/mail-template/7", "operation", "update", "7"},
		{"DELETE", "/mail-template/7", "operation", "delete", "7"},
		{"POST", "/mail-template/7/publish", "operation", "publish", "7"},
		{"POST", "/mail-template/7/test-send", "operation", "test_send", "7"},
		{"PATCH", "/info", "operation", "update_profile", ""},
		{"POST", "/totp/confirm", "operation", "bind_totp", ""},
		{"POST", "/totp/reset/5", "operation", "reset_totp", "5"},
		{"GET", "/audit/operation", "", "", ""},
		{"GET", "/audit/self/login", "", "", ""},
		{"GET", "/audit/self/operation", "", "", ""},
	}
	for _, c := range cases {
		target := m.AuditTarget(c.method, c.path)
		if c.operation == "logout" && !target.OmitPayload {
			t.Fatal("logout audit must omit credentials")
		}
		if target.Kind != c.kind || target.Operation != c.operation || target.ResourceID != c.id {
			t.Fatalf("%s %s: %+v", c.method, c.path, target)
		}
	}
}

func TestAuditClassificationUsesConfiguredAuthPath(t *testing.T) {
	t.Parallel()
	for _, prefix := range []string{"", "/auth", "/identity/v2"} {
		m := &Module{}
		m.SetAuthHTTPPath(prefix)
		for _, route := range []string{
			"/pub/login/email-code", "/email/code", "/email/change/code", "/email/sensitive-code",
			"/totp/recovery/email-code", "/pub/totp/reset/email-code",
			"/email/bind", "/email/change", "/email/unbind/request", "/email/unbind",
			"/pub/email/unbind", "/pub/email/recovery/confirm",
			"/totp/recovery/confirm", "/pub/totp/reset/confirm",
		} {
			target := m.AuditTarget("POST", prefix+route)
			if target.Kind != "operation" || target.ResourceType != "user" || !target.OmitPayload {
				t.Fatalf("incorrect sensitive audit target: %s %+v", route, target)
			}
		}
		login := m.AuditTarget("POST", prefix+"/pub/login")
		if login.Kind != "login" || login.Operation != "login" {
			t.Fatal(prefix, login)
		}
		reset := m.AuditTarget("PATCH", prefix+"/reset/pwd")
		if reset.Kind != "operation" || reset.Operation != "reset_password" {
			t.Fatal(prefix, reset)
		}
		if user := m.AuditTarget("POST", "/user"); user.Module != "user" {
			t.Fatal(user)
		}
		stale := "/auth/pub/login"
		if prefix == "/auth" {
			stale = "/pub/login"
		}
		if old := m.AuditTarget("POST", stale); old.Kind != "" {
			t.Fatalf("unregistered auth alias audited: %+v", old)
		}
	}
}
