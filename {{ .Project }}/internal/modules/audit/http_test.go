package audit

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pashagolub/pgxmock/v5"
)

func TestHTTP(t *testing.T) {
	m, mock := setup(t)
	if m.Name() != "/audit" {
		t.Fatal(m.Name())
	}

	router := chi.NewRouter()
	router.Mount("/audit", m.HTTP())

	handler := http.Handler(router)

	call := func(target string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", target, nil))
		if w.Code != status {
			t.Fatalf("%s = %d %s", target, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	for _, q := range []string{"p=", "p=1&p=2", "p=bad", "s=2147483648", "from=bad", "from=-1", "to=-1", "result=bad", "time_zone=missing", "q=%ZZ", "weekday=0", "hour=8", "weekday=0&hour=24", "weekday=7&hour=0", "weekday=0&weekday=1&hour=8", "hour=no&weekday=0", "sort=invalid", "username=a&username=b", "user_id=", "user_id=0", "user_id=-1", "user_id=bad", "user_id=9223372036854775808", "user_id=1&user_id=2"} {
		call("/audit/login?"+q, 400)
	}
	call("/audit/operation?p=bad", 400)
	call("/audit/operation?result=mfa_challenge", 400)
	for _, route := range []string{"summary", "option", "export"} {
		call("/audit/login/"+route+"?p=bad", 400)
		call("/audit/operation/"+route+"?p=bad", 400)
	}
	for _, q := range []string{"f=", "f=metrics&f=trend", "f=unknown", "f=metrics,metrics", "f=metrics,", "f=%zz"} {
		call("/audit/login/summary?"+q, 400)
	}
	call("/audit/operation/summary?f=unknown", 400)
	mock.ExpectQuery("SELECT module").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"name", "total", "failed"}))
	if body := call("/audit/operation/summary?f=modules", 200); !strings.Contains(body, `"modules":[]`) || strings.Contains(body, `"total":`) || strings.Contains(body, `"trend":`) {
		t.Fatal(body)
	}
	for _, q := range []string{"f=", "f=id,id", "f=unknown", "f=id&f=header", "broken=%ZZ"} {
		call("/audit/login/detail/1?"+q, 400)
	}
	call("/audit/login/detail/abc", 400)
	call("/audit/login/detail/0", 400)
	call("/audit/login/missing", 404)
	call("/audit/operation/detail/abc", 400)
	call("/audit/operation/detail/1?f=unknown", 400)
	mock.ExpectQuery("SELECT .* WHERE .*kind=").WithArgs(anySQLArgs{}).WillReturnError(pgx.ErrNoRows)
	call("/audit/login/detail/1", 404)
	mock.ExpectQuery("SELECT .* WHERE .*kind=").WithArgs(anySQLArgs{}).WillReturnRows(detailRow())
	call("/audit/login/detail/1", 200)
	mock.ExpectQuery("SELECT .* WHERE .*kind=").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	call("/audit/login/detail/1", 500)
	mock.ExpectQuery("SELECT .* WHERE .*kind=").WithArgs(anySQLArgs{}).WillReturnError(pgx.ErrNoRows)
	call("/audit/operation/detail/1", 404)
	mock.ExpectQuery("SELECT .* WHERE .*kind=").WithArgs(anySQLArgs{}).WillReturnRows(detailRow())
	call("/audit/operation/detail/1", 200)
	mock.ExpectQuery("SELECT .* WHERE .*kind=").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	call("/audit/operation/detail/1", 500)
	mock.ExpectQuery("SELECT COUNT").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery("SELECT .* ORDER BY").WithArgs(anySQLArgs{}).WillReturnRows(row())
	call("/audit/login?p=1&s=10", 200)
	mock.ExpectQuery("SELECT COUNT").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	call("/audit/login", 500)
	mock.ExpectQuery("SELECT COUNT").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery("SELECT .* ORDER BY").WithArgs(anySQLArgs{}).WillReturnRows(row())
	call("/audit/operation?p=1&s=10", 200)
	mock.ExpectQuery("SELECT COUNT").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	call("/audit/operation", 500)
	mock.ExpectQuery("SELECT DISTINCT").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"username"}).AddRow("alice"))
	call("/audit/login/option", 200)
	mock.ExpectQuery("SELECT DISTINCT").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	call("/audit/login/option", 500)
	mock.ExpectQuery("SELECT DISTINCT").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"username"}).AddRow("alice"))
	call("/audit/operation/option", 200)
	mock.ExpectQuery("SELECT DISTINCT").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	call("/audit/operation/option", 500)
	expectSummary(mock, -1)
	call("/audit/login/summary", 200)
	expectSummary(mock, 0)
	call("/audit/login/summary", 500)
	expectSummary(mock, -1)
	call("/audit/operation/summary", 200)
	expectSummary(mock, 0)
	call("/audit/operation/summary", 500)
	mock.ExpectQuery("SELECT .* LIMIT").WithArgs(anySQLArgs{}).WillReturnRows(row())
	body := call("/audit/login/export", 200)
	if !strings.Contains(body, "alice") || strings.Contains(body, "password") {
		t.Fatal(body)
	}
	mock.ExpectQuery("SELECT .* LIMIT").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	call("/audit/login/export", 500)
	mock.ExpectQuery("SELECT .* LIMIT").WithArgs(anySQLArgs{}).WillReturnRows(row())
	if opBody := call("/audit/operation/export", 200); !strings.Contains(opBody, "alice") || strings.Contains(opBody, "outcome") {
		t.Fatal(opBody)
	}
	mock.ExpectQuery("SELECT .* LIMIT").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	call("/audit/operation/export", 500)
	for _, s := range []string{"=SUM(1)", " +1", "-1", "@cmd"} {
		if !strings.HasPrefix(csvSafe(s), "'") {
			t.Fatal(s)
		}
	}
	if csvSafe("alice") != "alice" {
		t.Fatal("csv")
	}
}

func TestAuditTargets(t *testing.T) {
	m := &Module{}
	cases := []struct{ method, path, kind, operation, id string }{
		{"POST", "/pub/login", "login", "login", ""},
		{"GET", "/pub/login", "", "", ""},
		{"POST", "/pub/register", "operation", "register", ""},
		{"PATCH", "/change/pwd", "operation", "change_password", ""},
		{"PATCH", "/reset/pwd", "operation", "reset_password", ""},
		{"POST", "/logout", "login", "logout", ""},
		{"POST", "/pub/logout", "login", "logout", ""},
		{"PATCH", "/pub/logout", "", "", ""},
		{"POST", "/pub/challenge", "", "", ""},
		{"POST", "/email/bind", "operation", "bind_email", ""},
		{"PATCH", "/email/bind", "", "", ""},
		{"POST", "/email/code", "", "", ""},
		{"POST", "/totp/recovery/confirm", "operation", "reset_totp", ""},
		{"POST", "/pub/totp/reset/confirm", "operation", "recover_totp_email", ""},
		{"PATCH", "/pub/totp/reset/confirm", "", "", ""},
		{"POST", "/totp/recovery/email-code", "", "", ""},
		{"POST", "/pub/totp/reset/email-code", "", "", ""},
		{"POST", "/email/unbind/request", "operation", "request_email_unlink", ""},
		{"POST", "/email/unbind", "operation", "unlink_email", ""},
		{"POST", "/pub/email/unbind", "operation", "confirm_email_unlink", ""},
		{"GET", "/email/unbind/status", "", "", ""},
		{"PATCH", "/pub/email/unbind", "", "", ""},
		{"POST", "/other", "", "", ""},
		{"POST", "/user", "operation", "create", ""},
		{"PATCH", "/user/2", "operation", "update", "2"},
		{"PUT", "/role/2", "operation", "update", "2"},
		{"DELETE", "/user/2,3", "operation", "delete", "2,3"},
		{"PATCH", "/msg/inbox/4", "operation", "read", "4"},
		{"DELETE", "/msg/inbox/4", "operation", "delete_personal", "4"},
		{"POST", "/msg/inbox/read-all", "operation", "read_all", ""},
		{"GET", "/audit/operation", "", "", ""},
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
	for _, prefix := range []string{"", "/auth", "/identity/v2"} {
		m := &Module{}
		m.SetAuthHTTPPath(prefix)
		for _, route := range []string{"/email/bind", "/email/unbind/request", "/email/unbind", "/pub/email/unbind", "/totp/recovery/confirm", "/pub/totp/reset/confirm"} {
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
