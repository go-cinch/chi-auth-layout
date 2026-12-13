package role

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestRoleHTTP(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearRoles(t, store)
	if m.Name() != "/role" || !m.Idempotent() {
		t.Fatal(m.Name())
	}
	handler := m.HTTP()
	request := func(h http.Handler, method, target, body string, want int) string {
		t.Helper()
		recorder := httptest.NewRecorder()
		h.ServeHTTP(recorder, httptest.NewRequest(method, target, strings.NewReader(body)))
		if recorder.Code != want {
			t.Fatalf("%s %s: got %d body %s", method, target, recorder.Code, recorder.Body.String())
		}
		return recorder.Body.String()
	}

	request(handler, http.MethodGet, "/bad", "", http.StatusBadRequest)
	request(handler, http.MethodGet, "/0", "", http.StatusBadRequest)
	request(handler, http.MethodGet, "/999999", "", http.StatusNotFound)

	request(handler, http.MethodPost, "/", `{}`, http.StatusBadRequest)
	request(handler, http.MethodPost, "/", `{`, http.StatusBadRequest)
	request(handler, http.MethodPost, "/", `{"name":"Missing","word":"missing","action_codes":["MISSING1"]}`, http.StatusNotFound)

	createdBody := request(handler, http.MethodPost, "/", `{"name":"Operator","word":"http_operator","action_codes":[]}`, http.StatusOK)
	var created Role
	if err := json.Unmarshal([]byte(createdBody), &created); err != nil || created.ID <= 0 {
		t.Fatalf("decode created role: %s %v", createdBody, err)
	}
	idPath := fmt.Sprintf("/%d", created.ID)

	request(handler, http.MethodPost, "/", `{"name":"Dup","word":"http_operator"}`, http.StatusBadRequest)
	request(handler, http.MethodGet, idPath, "", http.StatusOK)

	request(handler, http.MethodPatch, "/bad", `{}`, http.StatusBadRequest)
	request(handler, http.MethodPatch, idPath, `{`, http.StatusBadRequest)
	request(handler, http.MethodPatch, idPath, `{}`, http.StatusBadRequest)
	request(handler, http.MethodPatch, "/999999", `{"name":"Missing"}`, http.StatusNotFound)
	request(handler, http.MethodPatch, idPath, `{"action_codes":["MISSING1"]}`, http.StatusNotFound)
	request(handler, http.MethodPatch, idPath, `{"name":"Updated"}`, http.StatusOK)

	request(handler, http.MethodDelete, "/bad", "", http.StatusBadRequest)
	request(handler, http.MethodDelete, "/0", "", http.StatusBadRequest)
	tooMany := strings.TrimRight(strings.Repeat("1,", 101), ",")
	request(handler, http.MethodDelete, "/"+tooMany, "", http.StatusBadRequest)

	request(handler, http.MethodGet, "/?p=x", "", http.StatusBadRequest)
	request(handler, http.MethodGet, "/?p=1&p=2", "", http.StatusBadRequest)
	request(handler, http.MethodGet, "/?s=x", "", http.StatusBadRequest)
	request(handler, http.MethodGet, "/?s=1&s=2", "", http.StatusBadRequest)
	request(handler, http.MethodGet, "/?has_permissions=invalid", "", http.StatusBadRequest)

	listBody := request(handler, http.MethodGet, "/", "", http.StatusOK)
	if !strings.Contains(listBody, `"t":1`) || strings.Contains(listBody, `"total"`) {
		t.Fatalf("list response: %s", listBody)
	}
	request(handler, http.MethodGet, "/?p=1&s=2", "", http.StatusOK)

	// Denied permission administration returns 403 across create/update/delete.
	m.SetPermissionAdministration(rolePermissionPolicy{grant: false})
	request(handler, http.MethodPost, "/", `{"name":"Denied","word":"denied","action_codes":["`+dbtest.ActionCode(t, store, testWordDashboard)+`"]}`, http.StatusForbidden)
	request(handler, http.MethodPatch, idPath, `{"name":"Denied"}`, http.StatusForbidden)
	request(handler, http.MethodDelete, idPath, "", http.StatusForbidden)
	m.SetPermissionAdministration(nil)

	request(handler, http.MethodDelete, idPath, "", http.StatusOK)
	request(handler, http.MethodDelete, "/999999", "", http.StatusNotFound)

	// Database errors surface as 500 across HTTP endpoints.
	rawModule, _ := newTestModuleWithStore(t, dbtest.OpenRaw(t))
	rawHandler := rawModule.HTTP()
	request(rawHandler, http.MethodGet, "/1", "", http.StatusInternalServerError)
	request(rawHandler, http.MethodGet, "/", "", http.StatusInternalServerError)
	request(rawHandler, http.MethodPost, "/", `{"name":"Raw","word":"raw"}`, http.StatusInternalServerError)
	request(rawHandler, http.MethodPatch, "/1", `{"name":"Raw"}`, http.StatusInternalServerError)
	request(rawHandler, http.MethodDelete, "/1", "", http.StatusInternalServerError)
}

func TestRoleAllGroupsHTTP(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	ctx := t.Context()
	clearRoles(t, store)

	actionDashboard := dbtest.ActionCode(t, store, testWordDashboard)
	actionUserRead := dbtest.ActionCode(t, store, testWordUserRead)
	if _, err := m.Create(ctx, CreateRoleInput{
		Name:        "Both Groups",
		Word:        "both_groups",
		ActionCodes: []string{actionDashboard, actionUserRead},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, CreateRoleInput{
		Name:        "Only Dashboard",
		Word:        "only_dashboard",
		ActionCodes: []string{actionDashboard},
	}); err != nil {
		t.Fatal(err)
	}

	handler := m.HTTP()
	invalid := []string{"", "null", `{}`, `"Finance"`, `["Finance",null]`, `[1]`, `[true]`, `[["Finance"]]`, `["Finance"] []`, `["Finance"`}
	for _, value := range invalid {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/?groups_all="+url.QueryEscape(value), nil))
		if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), `"error_code":"HTTP_INVALID_QUERY"`) {
			t.Fatalf("invalid all-groups value %q: %d %s", value, recorder.Code, recorder.Body.String())
		}
	}
	for _, query := range []string{"groups_all=%zz", "groups_all=%5B%5D&groups_all=%5B%5D", "groups_all=%5B%22A%22%5D&groups_all=%5B%22B%22%5D"} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/?"+query, nil))
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("invalid all-groups query %q: %d %s", query, recorder.Code, recorder.Body.String())
		}
	}

	cases := []struct {
		query     string
		wantTotal int64
	}{
		{"groups_all=" + url.QueryEscape(`[]`), 2},
		{"groups_all=" + url.QueryEscape(`["`+testGroupDashboard+`","`+testGroupUser+`","`+testGroupDashboard+`"]`), 1},
		{"groups_all=" + url.QueryEscape(`["`+testGroupDashboard+`","admin:nonexistent:group"]`), 0},
		{"has_permissions=true&groups_all=" + url.QueryEscape(`["`+testGroupDashboard+`"]`), 2},
	}
	for _, tc := range cases {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/?s=10&"+tc.query, nil))
		if recorder.Code != http.StatusOK {
			t.Fatalf("all-groups query %q: %d %s", tc.query, recorder.Code, recorder.Body.String())
		}
		var result ListRolesResult
		if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil || result.Total != tc.wantTotal {
			t.Fatalf("all-groups query %q: got total=%d want=%d body=%s", tc.query, result.Total, tc.wantTotal, recorder.Body.String())
		}
	}
}

func TestRoleKeywordHTTP(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	ctx := t.Context()
	clearRoles(t, store)

	if _, err := m.Create(ctx, CreateRoleInput{Name: "Special 100%_! Role", Word: "operator_special"}); err != nil {
		t.Fatal(err)
	}

	handler := m.HTTP()
	for _, query := range []string{"q=one&q=two", "q=%zz"} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/?"+query, nil))
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("invalid keyword %q: %d", query, recorder.Code)
		}
	}
	for _, tc := range []struct {
		keyword   string
		wantTotal int64
	}{
		{"  OpErAtOr  ", 1},
		{"100%_!", 1},
		{"no_match_keyword", 0},
		{"", 1},
	} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/?q="+url.QueryEscape(tc.keyword), nil))
		if recorder.Code != http.StatusOK {
			t.Fatalf("keyword %q: %d %s", tc.keyword, recorder.Code, recorder.Body.String())
		}
		var result ListRolesResult
		if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil || result.Total != tc.wantTotal {
			t.Fatalf("keyword %q: total=%d want=%d body=%s", tc.keyword, result.Total, tc.wantTotal, recorder.Body.String())
		}
	}
}
