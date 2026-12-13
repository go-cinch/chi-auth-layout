package msg

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/server"
)

func TestDetailFailureLogIncludesMessageID(t *testing.T) {
	handler := rawTestModule(t).HTTP()

	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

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
	t.Parallel()
	m, _ := testModule(t)
	if m.Name() != "/msg" || !m.Idempotent() || len(m.TransactionalPOSTPaths()) != 1 || m.TransactionalPOSTPaths()[0] != "/msg" {
		t.Fatal("module contract")
	}
	handler := m.HTTP()

	manager, err := authn.New("test", strings.Repeat("k", 64), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := manager.Issue(authn.Identity{
		Methods:           authn.Methods{Primary: authn.Password},
		UserID:            2,
		Username:          "guest",
		Code:              "12345678",
		CredentialVersion: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	doReq := func(h http.Handler, method, path, body string, want int, authenticated bool, headers ...[2]string) []byte {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		for _, hdr := range headers {
			r.Header.Set(hdr[0], hdr[1])
		}
		w := httptest.NewRecorder()
		if authenticated {
			r.Header.Set("Authorization", "Bearer "+token)
			var err error
			r, err = manager.AuthenticateRequest(r)
			if err != nil {
				t.Fatal(err)
			}
		}
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}

	// Unauthenticated requests to personal/write routes return 401.
	for _, route := range []struct{ method, path string }{
		{"GET", "/inbox"},
		{"GET", "/inbox/1"},
		{"PATCH", "/inbox/1"},
		{"DELETE", "/inbox/1"},
		{"POST", "/inbox/read-all"},
		{"GET", "/unread-count"},
		{"POST", "/"},
	} {
		doReq(handler, route.method, route.path, "", 401, false)
	}

	// Validation & routing errors.
	doReq(handler, "GET", "/missing/route", "", 404, true)
	for _, query := range []string{"f=", "f=unknown", "f=title,title", "f=title,", "f=title&f=content", "bad=%zz"} {
		doReq(handler, "GET", "/sent/1?"+query, "", 400, true)
	}
	for _, path := range []string{"/inbox/bad", "/sent/0"} {
		doReq(handler, "GET", path, "", 400, true)
	}
	doReq(handler, "PATCH", "/inbox/bad", "{}", 400, true)
	doReq(handler, "DELETE", "/inbox/bad", "", 400, true)
	doReq(handler, "DELETE", "/sent/bad", "", 400, true)
	for _, body := range []string{`{`, `{} {}`, `{"unknown":1}`, `{}`, `{"read":false}`} {
		doReq(handler, "PATCH", "/inbox/1", body, 400, true)
	}
	doReq(handler, "POST", "/", "{", 400, true)
	doReq(handler, "POST", "/", "{}", 400, true)
	for _, query := range []string{"p=", "p=1&p=2", "p=x", "p=2147483648", "s=x", "s=1&s=2", "read=x", "type=", "scope=", "bad=%zz", "id=", "id=0", "id=-1", "id=x", "id=1.5", "id=9223372036854775808", "id=1&id=2", "f=unknown"} {
		doReq(handler, "GET", "/inbox?"+query, "", 400, true)
	}
	for _, query := range []string{"p=x", "p=1&p=2", "s=x", "s=1&s=2", "type=", "scope=", "bad=%zz", "id=0", "id=1&id=2"} {
		doReq(handler, "GET", "/sent?"+query, "", 400, true)
	}
	doReq(handler, "GET", "/recipient-option?q=a&q=b", "", 400, true)
	doReq(handler, "GET", "/inbox?q=a&q=b", "", 400, true)

	// Full real-PostgreSQL HTTP lifecycle across all endpoints (also exercises OpenAPI recording).
	var created Message
	body := doReq(handler, "POST", "/", `{"title":"hello upgrade","content":"world","type":"system","scope":"all"}`, 200, true, [2]string{server.IdempotencyHeader, "http-key-1"})
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatal(err)
	}
	// Conflicting idempotency key returns 409.
	doReq(handler, "POST", "/", `{"title":"different","content":"world","type":"system","scope":"all"}`, 409, true, [2]string{server.IdempotencyHeader, "http-key-1"})

	idStr := strconv.FormatInt(created.ID, 10)
	doReq(handler, "GET", "/sent/"+idStr+"?f=title", "", 200, true)
	doReq(handler, "GET", "/sent/"+idStr, "", 200, true)
	doReq(handler, "GET", "/sent/999999", "", 404, true)
	doReq(handler, "GET", fmt.Sprintf("/inbox?id=%s&f=id,title", idStr), "", 200, true)
	doReq(handler, "GET", "/inbox?q=upgrade", "", 200, true)
	doReq(handler, "GET", "/inbox/"+idStr, "", 200, true)
	doReq(handler, "GET", "/inbox/999999", "", 404, true)
	doReq(handler, "GET", "/inbox?p=1&s=10&read=false&type=system&scope=all", "", 200, true)
	doReq(handler, "GET", "/sent", "", 200, true)
	doReq(handler, "GET", "/sent?p=1&s=10&type=system&scope=all&id="+idStr, "", 200, true)
	doReq(handler, "GET", "/sent?read=true", "", 200, true)
	doReq(handler, "GET", "/unread-count", "", 200, true)
	doReq(handler, "PATCH", "/inbox/"+idStr, `{"read":true}`, 200, true)
	doReq(handler, "PATCH", "/inbox/999999", `{"read":true}`, 404, true)
	doReq(handler, "POST", "/inbox/read-all", "", 200, true)
	doReq(handler, "DELETE", "/inbox/"+idStr, "", 200, true)
	doReq(handler, "DELETE", "/inbox/999999", "", 404, true)
	doReq(handler, "DELETE", "/sent/999999", "", 404, true)
	doReq(handler, "DELETE", "/sent/"+idStr, "", 200, true)
	doReq(handler, "GET", "/recipient-option?q=guest", "", 200, true)

	// 500 error mapping against an empty schema.
	rawHandler := rawTestModule(t).HTTP()
	doReq(rawHandler, "GET", "/sent", "", 500, true)
	doReq(rawHandler, "GET", "/inbox/1", "", 500, true)
	doReq(rawHandler, "GET", "/sent/1", "", 500, true)
	doReq(rawHandler, "GET", "/inbox", "", 500, true)
	doReq(rawHandler, "GET", "/unread-count", "", 500, true)
	doReq(rawHandler, "PATCH", "/inbox/1", `{"read":true}`, 500, true)
	doReq(rawHandler, "DELETE", "/inbox/1", "", 500, true)
	doReq(rawHandler, "POST", "/inbox/read-all", "", 500, true)
	doReq(rawHandler, "DELETE", "/sent/1", "", 500, true)
	doReq(rawHandler, "GET", "/recipient-option", "", 500, true)
	doReq(rawHandler, "POST", "/", `{"title":"hello","content":"world","type":"system","scope":"all"}`, 500, true)
}
