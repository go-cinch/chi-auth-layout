package mailtemplate

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func testRouter(m *Module) http.Handler {
	return m.HTTP()
}

func TestHTTPValidationAndErrors(t *testing.T) {
	t.Parallel()
	m, _ := testModule(t)
	h := testRouter(m)
	if m.Name() != "/mail-template" || !m.Idempotent() {
		t.Fatal("module contract")
	}
	cases := []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/bad", "", 400}, {"GET", "/0", "", 400}, {"GET", "/1/version/bad", "", 400}, {"GET", "/bad/version/1", "", 400},
		{"GET", "/?p=", "", 400}, {"GET", "/?p=1&p=2", "", 400}, {"GET", "/?s=no", "", 400}, {"GET", "/?q=a&q=b", "", 400}, {"GET", "/?category=a&category=b", "", 400}, {"GET", "/?q=%zz", "", 400},
		{"POST", "/", "null", 400}, {"POST", "/", "{}", 400}, {"PATCH", "/1", "{", 400}, {"POST", "/1/publish", "{", 400},
		{"PATCH", "/bad", "{}", 400}, {"POST", "/bad/publish", "{}", 400}, {"DELETE", "/bad", "", 400}, {"GET", "/bad/version", "", 400}, {"GET", "/1/missing", "", 404},
	}
	for _, c := range cases {
		t.Run(c.method+c.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(c.method, c.path, strings.NewReader(c.body)))
			if w.Code != c.status {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
		})
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/999999", nil))
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
	rawH := testRouter(rawTestModule(t))
	w = httptest.NewRecorder()
	rawH.ServeHTTP(w, httptest.NewRequest("GET", "/1", nil))
	if w.Code != 500 {
		t.Fatal(w.Code)
	}
	for _, c := range []struct {
		err  error
		code int
	}{
		{authn.ErrUnauthorized, 401},
		{ErrEmailRequired, 403},
		{ErrConflict, 409},
		{ErrDuplicate, 409},
		{ErrDeliveryUnavailable, 503},
		{ErrInvalid, 400},
		{ErrNotFound, 404},
		{authn.ErrPermissionGrantRequired, 403},
		{authn.ErrPermissionAdministrationRequired, 403},
		{errors.New("boom"), 500},
	} {
		w = httptest.NewRecorder()
		writeFailure(w, httptest.NewRequest("GET", "/", nil), c.err)
		if w.Code != c.code {
			t.Fatalf("%v: got %d want %d", c.err, w.Code, c.code)
		}
		if c.err == authn.ErrPermissionGrantRequired && !strings.Contains(w.Body.String(), "AUTH_PERMISSION_GRANT_REQUIRED") {
			t.Fatalf("unexpected forbidden body: %s", w.Body.String())
		}
		if c.err == authn.ErrPermissionAdministrationRequired && !strings.Contains(w.Body.String(), "AUTH_PERMISSION_ADMIN_REQUIRED") {
			t.Fatalf("unexpected admin forbidden body: %s", w.Body.String())
		}
	}
}

func TestHTTPSuccess(t *testing.T) {
	t.Parallel()
	m, _ := testModule(t)
	h := testRouter(m)
	call := func(method, path, body string) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		if w.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}

	raw, _ := json.Marshal(CreateInput{TemplateID: "http.lifecycle", Names: sampleNames(), Category: "notification", Content: sampleContent()})
	var created Record
	if err := json.Unmarshal(call("POST", "/", string(raw)), &created); err != nil {
		t.Fatal(err)
	}
	idPath := "/" + strconv.FormatInt(created.ID, 10)

	call("GET", idPath, "")
	call("GET", "/?p=1&s=20&q=http.lifecycle&category=notification", "")
	call("PATCH", idPath, fmt.Sprintf(`{"revision":%d,"names":{"zh-CN":"其他","en-US":"Other"}}`, created.Revision))
	call("POST", idPath+"/publish", fmt.Sprintf(`{"revision":%d}`, created.Revision+1))
	call("GET", idPath+"/version", "")
	call("GET", idPath+"/version/1", "")
	call("DELETE", idPath, "")
}

func TestHTTPTestSend(t *testing.T) {
	t.Parallel()
	m, store := testModule(t)
	setUserEmail(t, store, 7, "test@example.com")
	created, err := m.Create(t.Context(), CreateInput{TemplateID: "http.testsend", Names: sampleNames(), Category: "notification", Content: sampleContent()})
	if err != nil {
		t.Fatal(err)
	}
	idPath := "/" + strconv.FormatInt(created.ID, 10) + "/test-send"
	raw, _ := json.Marshal(testInput())

	for _, scenario := range []struct {
		name   string
		mod    *Module
		path   string
		sender *testSender
		status int
	}{
		{"sent", m, idPath, &testSender{ready: true}, 200},
		{"missing", m, "/999999/test-send", &testSender{ready: true}, 404},
		{"database unavailable", rawTestModule(t), "/1/test-send", &testSender{ready: true}, 500},
		{"smtp disabled", m, idPath, &testSender{}, 503},
		{"relay rejected", m, idPath, &testSender{ready: true, err: errors.New("relay failed")}, 500},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			scenario.mod.SetTestSender(scenario.sender)
			w := httptest.NewRecorder()
			testRouter(scenario.mod).ServeHTTP(w, testRequest(t, httptest.NewRequest("POST", scenario.path, strings.NewReader(string(raw)))))
			if w.Code != scenario.status {
				t.Fatalf("got %d want %d (%s)", w.Code, scenario.status, w.Body.String())
			}
		})
	}
	for _, req := range []struct{ path, body string }{
		{"/bad/test-send", "{}"},
		{idPath, "{"},
		{idPath, "{}"},
	} {
		w := httptest.NewRecorder()
		testRouter(m).ServeHTTP(w, httptest.NewRequest("POST", req.path, strings.NewReader(req.body)))
		if w.Code != 400 {
			t.Fatalf("%s: got %d", req.path, w.Code)
		}
	}
}

func TestHTTPTestSendRejectsRecipientOverride(t *testing.T) {
	t.Parallel()
	m, _ := testModule(t)
	sender := &testSender{ready: true}
	m.SetTestSender(sender)
	raw, _ := json.Marshal(testInput())
	body := strings.TrimSuffix(string(raw), "}") + `,"recipient":"victim@example.com"}`
	w := httptest.NewRecorder()
	testRouter(m).ServeHTTP(w, testRequest(t, httptest.NewRequest("POST", "/1/test-send", strings.NewReader(body))))
	if w.Code != 400 || sender.calls != 0 {
		t.Fatalf("client recipient accepted: %d", w.Code)
	}
}

func TestListSecondPageHTTPContract(t *testing.T) {
	t.Parallel()
	m, store := testModule(t)
	dbtest.Exec(t, store, `DELETE FROM t_mail_template`)
	contentRaw, _ := json.Marshal(sampleContent())
	namesRaw, _ := json.Marshal(sampleNames())
	dbtest.Exec(t, store, `
INSERT INTO t_mail_template (template_id, names, category, draft_content)
SELECT 'notice.' || lpad(i::text, 3, '0'), $1::jsonb, 4, $2::jsonb
FROM generate_series(1, 101) AS i`, string(namesRaw), string(contentRaw))

	response := httptest.NewRecorder()
	testRouter(m).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/?p=2&s=100&q=notice&category=notification", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("page two: status %d, body %s", response.Code, response.Body)
	}
	var got struct {
		P     int
		S     int
		T     int
		Items []struct {
			TemplateID string `json:"template_id"`
		}
	}
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.P != 2 || got.S != 100 || got.T != 101 || len(got.Items) != 1 || got.Items[0].TemplateID != "notice.001" {
		t.Fatalf("unexpected second page: %+v", got)
	}
}
