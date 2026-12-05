package msg

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pashagolub/pgxmock/v5"
	"{{ .Computed.module_name_final }}/internal/common/authn"
)

func TestDetailFailureLogIncludesMessageID(t *testing.T) {
	m, mock := testModule(t)

	handler := m.HTTP()

	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	mock.ExpectQuery("SELECT m.title FROM t_msg").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/sent/42?f=title&token=private-query-value", nil))
	var entry map[string]any
	if err := json.Unmarshal(output.Bytes(), &entry); err != nil {
		t.Fatal(err)
	}
	if w.Code != 500 || entry["message_id"] != float64(42) || entry["operation"] != "get_sent_message" || entry["outcome"] != "failure" || !strings.Contains(entry["msg"].(string), "message 42 failed") || entry["error"] == nil {
		t.Fatalf("failure log: %s", output.String())
	}
	if strings.Contains(output.String(), "private-query-value") {
		t.Fatal("query secret leaked")
	}
}

func TestHTTP(t *testing.T) {
	m, mock := testModule(t)
	if m.Name() != "/msg" || !m.Idempotent() {
		t.Fatal("module contract")
	}
	handler := m.HTTP()

	manager, _ := authn.New("test", strings.Repeat("k", 64), time.Hour)
	token, _, err := manager.Issue(authn.Identity{Methods: authn.Methods{Primary: authn.Password}, UserID: 2, Username: "guest", Code: "12345678", CredentialVersion: 1})
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path, body string, want int, authenticated bool) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		w := httptest.NewRecorder()
		if authenticated {
			r.Header.Set("Authorization", "Bearer "+token)
			var err error
			r, err = manager.AuthenticateRequest(r)
			if err != nil {
				t.Fatal(err)
			}
		}
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
	}
	for _, route := range []struct{ method, path string }{ {"GET", "/inbox"}, {"GET", "/inbox/1"}, {"PATCH", "/inbox/1"}, {"DELETE", "/inbox/1"}, {"POST", "/inbox/read-all"}, {"GET", "/unread-count"}, {"POST", "/"}} {
		request(route.method, route.path, "", 401, false)
	}
	request("GET", "/missing/route", "", 404, true)
	for _, query := range []string{"f=", "f=unknown", "f=title,title", "f=title,", "f=title&f=content", "bad=%zz"} {
		request("GET", "/sent/1?"+query, "", 400, true)
	}
	mock.ExpectQuery("SELECT m.title FROM t_msg").WithArgs(int64(1)).WillReturnRows(pgxmock.NewRows([]string{"title"}).AddRow("selected"))
	request("GET", "/sent/1?f=title", "", 200, true)
	for _, path := range []string{"/inbox/bad", "/sent/0"} {
		request("GET", path, "", 400, true)
	}
	request("PATCH", "/inbox/bad", "{}", 400, true)
	request("DELETE", "/inbox/bad", "", 400, true)
	request("DELETE", "/sent/bad", "", 400, true)
	for _, body := range []string{`{`, `{} {}`, `{"unknown":1}`, `{}`, `{"read":false}`} {
		request("PATCH", "/inbox/1", body, 400, true)
	}
	request("POST", "/", "{", 400, true)
	request("POST", "/", "{}", 400, true)
	for _, query := range []string{"p=", "p=1&p=2", "p=x", "p=2147483648", "s=x", "read=x", "type=", "bad=%zz", "id=", "id=0", "id=-1", "id=x", "id=1.5", "id=9223372036854775808", "id=1&id=2"} {
		request("GET", "/inbox?"+query, "", 400, true)
	}
	request("GET", "/recipient-option?q=a&q=b", "", 400, true)
	request("GET", "/inbox?q=a&q=b", "", 400, true)
	mock.ExpectQuery("SELECT COUNT.*m.id = ").WithArgs(int64(2), int64(42)).WillReturnRows(pgxmock.NewRows([]string{"count"}).AddRow(0))
	request("GET", "/inbox?id=42&f=id,title", "", 200, true)
	mock.ExpectQuery("SELECT COUNT.*m.title ILIKE.*OR m.content ILIKE").WithArgs(int64(2), "%upgrade%").WillReturnRows(pgxmock.NewRows([]string{"count"}).AddRow(0))
	request("GET", "/inbox?q=upgrade", "", 200, true)
	mock.ExpectQuery("SELECT .* FROM").WithArgs(anySQLArgs{}).WillReturnRows(messageRows("all"))
	request("GET", "/inbox/1", "", 200, true)
	mock.ExpectQuery("SELECT .* FROM").WithArgs(anySQLArgs{}).WillReturnRows(messageRows("all"))
	request("GET", "/sent/1", "", 200, true)
	mock.ExpectQuery("SELECT COUNT").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"count"}).AddRow(0))
	request("GET", "/inbox?p=1&s=10&read=false&type=system&scope=all", "", 200, true)
	mock.ExpectQuery("SELECT COUNT").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"count"}).AddRow(0))
	request("GET", "/sent", "", 200, true)
	mock.ExpectQuery("SELECT COUNT").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"count"}).AddRow(0))
	request("GET", "/sent?read=true", "", 200, true)
	mock.ExpectQuery("SELECT COUNT").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	request("GET", "/sent", "", 500, true)
	mock.ExpectQuery("SELECT unread_count").WithArgs(anySQLArgs{}).WillReturnRows(statusRows(2, time.Now(), nil))
	request("GET", "/unread-count", "", 200, true)
	expectStatusTx(mock)
	mock.ExpectExec("INSERT INTO t_msg_recipient").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	expectStatusRefresh(mock)
	mock.ExpectCommit()
	request("PATCH", "/inbox/1", `{"read":true}`, 200, true)
	expectStatusTx(mock)
	mock.ExpectExec("INSERT INTO t_msg_recipient").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	expectStatusRefresh(mock)
	mock.ExpectCommit()
	request("DELETE", "/inbox/1", "", 200, true)
	expectStatusTx(mock)
	mock.ExpectExec("INSERT INTO t_msg_recipient").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	expectStatusRefresh(mock)
	mock.ExpectCommit()
	request("POST", "/inbox/read-all", "", 200, true)
	expectStatusTx(mock)
	mock.ExpectExec("DELETE FROM t_msg").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 0))
	mock.ExpectRollback()
	request("DELETE", "/sent/999", "", 404, true)
	expectStatusTx(mock)
	mock.ExpectExec("DELETE FROM t_msg").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	expectStatusRefresh(mock)
	mock.ExpectCommit()
	request("DELETE", "/sent/1", "", 200, true)
	mock.ExpectQuery("SELECT id, username").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"id", "username"}).AddRow(2, "guest"))
	request("GET", "/recipient-option?q=guest", "", 200, true)
	expectStatusTx(mock)
	expectStatusRefresh(mock)
	mock.ExpectQuery("INSERT INTO t_msg").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"id", "published_at"}).AddRow(1, time.Now().UnixMilli()))
	expectStatusRefresh(mock)
	mock.ExpectQuery("SELECT .* FROM").WithArgs(anySQLArgs{}).WillReturnRows(messageRows("all"))
	mock.ExpectCommit()
	request("POST", "/", `{"title":"hello","content":"world","type":"system","scope":"all"}`, 200, true)
	for _, path := range []string{"/inbox/1", "/sent/1"} {
		mock.ExpectQuery("SELECT .* FROM").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
		request("GET", path, "", 500, true)
	}
	mock.ExpectQuery("SELECT COUNT").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	request("GET", "/inbox", "", 500, true)
	mock.ExpectQuery("SELECT unread_count").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	request("GET", "/unread-count", "", 500, true)
	expectStatusTx(mock)
	mock.ExpectExec("INSERT INTO t_msg_recipient").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	mock.ExpectRollback()
	request("PATCH", "/inbox/1", `{"read":true}`, 500, true)
	expectStatusTx(mock)
	mock.ExpectExec("INSERT INTO t_msg_recipient").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	mock.ExpectRollback()
	request("DELETE", "/inbox/1", "", 500, true)
	expectStatusTx(mock)
	mock.ExpectExec("INSERT INTO t_msg_recipient").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	mock.ExpectRollback()
	request("POST", "/inbox/read-all", "", 500, true)
	expectStatusTx(mock)
	mock.ExpectExec("DELETE FROM t_msg").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	mock.ExpectRollback()
	request("DELETE", "/sent/1", "", 500, true)
	mock.ExpectQuery("SELECT id, username").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	request("GET", "/recipient-option", "", 500, true)
	expectStatusTx(mock)
	expectStatusRefresh(mock)
	mock.ExpectQuery("INSERT INTO t_msg").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	mock.ExpectRollback()
	request("POST", "/", `{"title":"hello","content":"world","type":"system","scope":"all"}`, 500, true)

}
