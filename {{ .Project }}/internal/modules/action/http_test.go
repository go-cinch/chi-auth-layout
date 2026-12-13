package action

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

func TestActionHTTP(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearActions(t, store)
	localizer := m.catalogSource.(*localization.Module)
	if m.Name() != "/action" || !m.Idempotent() {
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

	// Group commands never accept an entire dictionary or default-policy flags.
	request(http.MethodPatch, "/group", `{"operation":"create","word":"admin:test:one","value":{}}`, http.StatusBadRequest)
	request(http.MethodPatch, "/group", `{"operation":"update","word":"admin:test:two","original_word":"admin:test:one"}`, http.StatusBadRequest)
	request(http.MethodPatch, "/group", `{"operation":"delete","word":"admin:bad","expected_names":{}}`, http.StatusBadRequest)
	request(http.MethodPatch, "/group/order", `{"order":[],"group_defaults":{}}`, http.StatusBadRequest)
	request(http.MethodPatch, "/group/order", `{"order":[]}`, http.StatusBadRequest)
	// Without group policy, valid group mutation returns 403.
	request(http.MethodPatch, "/group", `{"operation":"create","word":"admin:test:one","names":{"en-US":"One"}}`, http.StatusForbidden)
	request(http.MethodPatch, "/group/order", `{"order":["admin:test:one"],"expected_order":[]}`, http.StatusForbidden)

	// GET validation and 404.
	request(http.MethodGet, "/bad", "", http.StatusBadRequest)
	request(http.MethodGet, "/0", "", http.StatusBadRequest)
	request(http.MethodGet, "/999999", "", http.StatusNotFound)

	// POST validation and create.
	request(http.MethodPost, "/", `{}`, http.StatusBadRequest)
	request(http.MethodPost, "/", `{"name":"x","word":"x","unknown":1}`, http.StatusBadRequest)
	request(http.MethodPost, "/", `{"word":"admin:read:demo:record","config":{"bindings":[{"resource_key":"admin:demo:record","operation":"read"}],"endpoints":[{"protocol":"http","method":"GET","path":"/user"}]}}`, http.StatusBadRequest)

	createBody := request(http.MethodPost, "/", `{"word":"admin:read:demo:record","config":{"bindings":[{"resource_key":"admin:demo:record","operation":"read","feature_keys":null}]}}`, http.StatusOK)
	var created struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal([]byte(createBody), &created); err != nil || created.ID <= 0 {
		t.Fatalf("decode created: %s %v", createBody, err)
	}
	idPath := "/" + strconv.FormatInt(created.ID, 10)
	request(http.MethodGet, idPath, "", http.StatusOK)

	// PATCH validation, update, and permission conflict.
	request(http.MethodPatch, idPath, `{}`, http.StatusBadRequest)
	request(http.MethodPatch, "/bad", `{}`, http.StatusBadRequest)
	request(http.MethodPatch, "/999999", `{"group":"admin:demo:record"}`, http.StatusNotFound)
	request(http.MethodPatch, idPath, `{"group":"admin:system:user"}`, http.StatusOK)

	secondBody := request(http.MethodPost, "/", `{"word":"admin:read:system:user","group":"admin:system:user","config":{"bindings":[{"resource_key":"admin:system:user","operation":"read","feature_keys":["admin:system:user:query"]}]}}`, http.StatusOK)
	var second struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal([]byte(secondBody), &second); err != nil || second.ID <= 0 {
		t.Fatalf("decode second: %s %v", secondBody, err)
	}
	conflictBody := request(http.MethodPatch, "/"+strconv.FormatInt(second.ID, 10), `{"config":{"bindings":[{"resource_key":"admin:demo:record","operation":"read","feature_keys":null}]}}`, http.StatusBadRequest)
	if !strings.Contains(conflictBody, apperror.Code(ErrPermissionConflict)) {
		t.Fatalf("update duplicate body = %s, want %s", conflictBody, apperror.Code(ErrPermissionConflict))
	}

	// Policy forbidden responses on POST/PATCH/DELETE.
	m.SetPermissionAdministration(actionPolicy{})
	request(http.MethodPost, "/", `{"word":"admin:read:demo:denied","config":{"bindings":[{"resource_key":"admin:demo:record","operation":"read"}]}}`, http.StatusForbidden)
	request(http.MethodPatch, idPath, `{"group":"admin:demo:record"}`, http.StatusForbidden)
	request(http.MethodDelete, idPath, "", http.StatusForbidden)
	m.SetPermissionAdministration(nil)

	// Query validation and /group search.
	request(http.MethodDelete, "/bad", "", http.StatusBadRequest)
	request(http.MethodGet, "/?p=x", "", http.StatusBadRequest)
	request(http.MethodGet, "/?p=1&p=2", "", http.StatusBadRequest)
	request(http.MethodGet, "/?s=x", "", http.StatusBadRequest)
	request(http.MethodGet, "/?s=1&s=2", "", http.StatusBadRequest)
	request(http.MethodGet, "/?scope=BAD", "", http.StatusBadRequest)
	request(http.MethodGet, "/?broken=%zz", "", http.StatusBadRequest)
	request(http.MethodGet, "/group?q=a&q=b", "", http.StatusBadRequest)
	request(http.MethodGet, "/group?q="+strings.Repeat("x", 51), "", http.StatusBadRequest)
	groupBody := request(http.MethodGet, "/group?q=User", "", http.StatusOK)
	if !strings.Contains(groupBody, `"admin:system:user"`) {
		t.Fatalf("group response: %s", groupBody)
	}
	m.catalogSource = nil
	request(http.MethodGet, "/group", "", http.StatusInternalServerError)
	m.catalogSource = localizer

	// List & Delete.
	listBody := request(http.MethodGet, "/?p=1&s=10", "", http.StatusOK)
	if !strings.Contains(listBody, `"t":2`) || strings.Contains(listBody, `"total"`) {
		t.Fatalf("list response: %s", listBody)
	}
	request(http.MethodDelete, idPath, "", http.StatusOK)
	request(http.MethodDelete, "/999999", "", http.StatusNotFound)

	// Database errors map to 500 Internal Server Error.
	rawHandler := newRawTestModule(t).HTTP()
	for _, tc := range []struct {
		method, target string
	}{
		{http.MethodGet, "/1"},
		{http.MethodGet, "/"},
		{http.MethodDelete, "/1"},
	} {
		w := httptest.NewRecorder()
		rawHandler.ServeHTTP(w, httptest.NewRequest(tc.method, tc.target, nil))
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("%s %s on empty schema: got %d body %s", tc.method, tc.target, w.Code, w.Body.String())
		}
	}
}

func TestActionMultipleExactGroupsHTTP(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearActions(t, store)
	insertActionRow(t, store, "EXACT001", "admin:system:user", "admin:read:system:user", `{"bindings":[]}`)
	handler := m.HTTP()
	for _, value := range []string{`null`, `[null]`, `[1]`, `"User"`, `{}`, `["User",false]`} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/?groups_exact="+url.QueryEscape(value), nil))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("invalid groups %s: %d", value, w.Code)
		}
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/?groups_exact=%5B%5D&groups_exact=%5B%5D", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatal(w.Code)
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/?groups_exact="+url.QueryEscape(`["admin:system:user","admin:other:group"]`), nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"t":1`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/?groups_exact=%5B%5D", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"t":1`) {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestActionKeywordHTTP(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearActions(t, store)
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

func TestActionCatalogHTTP(t *testing.T) {
	t.Parallel()
	m, _ := newTestModule(t)
	handler := m.HTTP()
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/catalog?f=scopes,enabled_scopes,operations,resource_catalog", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("catalog with enabled_scopes: %d %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), `"enabled_scopes"`) {
		t.Fatalf("expected enabled_scopes in response, got %s", recorder.Body.String())
	}
}
