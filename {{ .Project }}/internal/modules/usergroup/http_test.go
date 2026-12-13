package usergroup

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/auditctx"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestUserGroupHTTP(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearGroups(t, store)
	if m.Name() != "/user-group" || !m.Idempotent() {
		t.Fatalf("module identity: name=%q idempotent=%v", m.Name(), m.Idempotent())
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

	// Validation & error paths.
	request(http.MethodGet, "/bad", "", http.StatusBadRequest)
	request(http.MethodGet, "/0", "", http.StatusBadRequest)
	request(http.MethodGet, "/999999", "", http.StatusNotFound)
	request(http.MethodPost, "/", `{}`, http.StatusBadRequest)
	request(http.MethodPost, "/", `{`, http.StatusBadRequest)
	request(http.MethodPost, "/", `{"name":"Missing","word":"missing","user_ids":[999999]}`, http.StatusNotFound)
	request(http.MethodPost, "/", `{"name":"MissingAction","word":"missing-action","action_codes":["NOEXIST1"]}`, http.StatusNotFound)
	request(http.MethodPatch, "/bad", `{}`, http.StatusBadRequest)
	request(http.MethodPatch, "/1", `{`, http.StatusBadRequest)
	request(http.MethodPatch, "/1", `{}`, http.StatusBadRequest)
	request(http.MethodPatch, "/999999", `{"name":"Missing"}`, http.StatusNotFound)
	request(http.MethodDelete, "/bad", "", http.StatusBadRequest)
	request(http.MethodDelete, "/999999", "", http.StatusNotFound)
	request(http.MethodGet, "/?p=wrong", "", http.StatusBadRequest)
	request(http.MethodGet, "/?p=1&p=2", "", http.StatusBadRequest)
	request(http.MethodGet, "/?s=wrong", "", http.StatusBadRequest)
	request(http.MethodGet, "/?s=1&s=2", "", http.StatusBadRequest)
	request(http.MethodGet, "/?broken=%zz", "", http.StatusBadRequest)

	// Empty list response uses compact pagination envelope.
	listBody := request(http.MethodGet, "/", "", http.StatusOK)
	if !strings.Contains(listBody, `"t":0`) || strings.Contains(listBody, `"total"`) {
		t.Fatalf("list response: %s", listBody)
	}

	// Create, Get, Update, List, Delete lifecycle.
	createBody := request(http.MethodPost, "/", `{"name":"Auditors","word":"auditor","action_codes":["`+dbtest.ActionCode(t, store, testWordAdminDefault)+`"],"user_ids":[2]}`, http.StatusOK)
	var created struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal([]byte(createBody), &created); err != nil || created.ID <= 0 {
		t.Fatalf("decode created: %s %v", createBody, err)
	}
	idPath := "/" + strconv.FormatInt(created.ID, 10)

	getBody := request(http.MethodGet, idPath, "", http.StatusOK)
	if !strings.Contains(getBody, `"word":"auditor"`) {
		t.Fatalf("get response: %s", getBody)
	}
	patchBody := request(http.MethodPatch, idPath, `{"name":"Updated"}`, http.StatusOK)
	if !strings.Contains(patchBody, `"name":"Updated"`) {
		t.Fatalf("patch response: %s", patchBody)
	}
	request(http.MethodPatch, idPath, `{"add_user_ids":[999999]}`, http.StatusNotFound)
	request(http.MethodPatch, idPath, `{"action_codes":["NOEXIST1"]}`, http.StatusNotFound)
	request(http.MethodGet, "/?p=1&s=2", "", http.StatusOK)

	// Forbidden responses when permission policy rejects mutations.
	m.SetPermissionAdministration(groupPermissionPolicy{})
	request(http.MethodPost, "/", `{"name":"Denied","word":"denied","user_ids":[2]}`, http.StatusForbidden)
	request(http.MethodPatch, idPath, `{"name":"Denied"}`, http.StatusForbidden)
	request(http.MethodDelete, idPath, "", http.StatusForbidden)
	m.SetPermissionAdministration(nil)

	request(http.MethodDelete, idPath, "", http.StatusOK)

	// Database errors map to 500 Internal Server Error.
	rawHandler := newRawTestModule(t).HTTP()
	for _, tc := range []struct {
		method, target, body string
	}{
		{http.MethodGet, "/1", ""},
		{http.MethodGet, "/", ""},
		{http.MethodPost, "/", `{"name":"Err","word":"err"}`},
		{http.MethodPatch, "/1", `{"name":"Err"}`},
		{http.MethodDelete, "/1", ""},
	} {
		w := httptest.NewRecorder()
		rawHandler.ServeHTTP(w, httptest.NewRequest(tc.method, tc.target, strings.NewReader(tc.body)))
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("%s %s on empty schema: got %d body %s", tc.method, tc.target, w.Code, w.Body.String())
		}
	}
}

func TestMemberAndSelectionHTTP(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearGroups(t, store)
	var guestID, readonlyID int64
	if err := store.DB.QueryRow(t.Context(), `SELECT id FROM t_user WHERE username='guest'`).Scan(&guestID); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow(t.Context(), `SELECT id FROM t_user WHERE username='readonly'`).Scan(&readonlyID); err != nil {
		t.Fatal(err)
	}
	group, err := m.Create(t.Context(), CreateUserGroupInput{Name: "Readers", Word: "readers", UserIDs: []int64{guestID, readonlyID}})
	if err != nil {
		t.Fatal(err)
	}
	idStr := strconv.FormatInt(group.ID, 10)
	handler := m.HTTP()
	request := func(method, target, body string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, target, strings.NewReader(body)))
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, target, w.Code, w.Body.String())
		}
		return w.Body.String()
	}

	for _, path := range []string{"/", "/" + idStr} {
		for _, q := range []string{"f=", "f=unknown", "f=users,users", "f=users,,actions", "f=users&f=actions", "f=%zz"} {
			request(http.MethodGet, path+"?"+q, "", http.StatusBadRequest)
		}
	}
	for _, method := range []string{http.MethodPost, http.MethodPatch} {
		path := "/"
		if method == http.MethodPatch {
			path = "/" + idStr
		}
		for _, q := range []string{"f=unknown", "f=%zz"} {
			request(method, path+"?"+q, `{}`, http.StatusBadRequest)
		}
	}
	for _, target := range []string{
		"/bad/member", "/0/member",
		"/" + idStr + "/member?q=a&q=b",
		"/" + idStr + "/member?p=",
		"/" + idStr + "/member?p=1&p=2",
		"/" + idStr + "/member?p=2147483648",
		"/" + idStr + "/member?s=x",
		"/" + idStr + "/member?s=1&s=2",
		"/" + idStr + "/member?x=%zz",
	} {
		request(http.MethodGet, target, "", http.StatusBadRequest)
	}

	request(http.MethodGet, "/"+idStr+"/member?p=0", "", http.StatusOK)
	request(http.MethodGet, "/"+idStr+"/member?s=-1", "", http.StatusOK)
	body := request(http.MethodGet, "/"+idStr+"/member?p=1&s=20&q=readonly", "", http.StatusOK)
	if !strings.Contains(body, `"t":1`) || !strings.Contains(body, `"username":"readonly"`) {
		t.Fatal(body)
	}
	request(http.MethodGet, "/999999/member", "", http.StatusNotFound)

	rawHandler := newRawTestModule(t).HTTP()
	w := httptest.NewRecorder()
	rawHandler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/1/member", nil))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("member 500: %d %s", w.Code, w.Body.String())
	}

	body = request(http.MethodGet, "/"+idStr+"?f=member_count", "", http.StatusOK)
	if strings.Contains(body, `"users"`) || strings.Contains(body, `"actions"`) || !strings.Contains(body, `"member_count":2`) {
		t.Fatal(body)
	}
	body = request(http.MethodPatch, "/"+idStr+"?f=member_count", `{"remove_user_ids":[`+strconv.FormatInt(readonlyID, 10)+`]}`, http.StatusOK)
	if strings.Contains(body, `"users"`) || !strings.Contains(body, `"member_count":1`) {
		t.Fatal(body)
	}

	// POST /user-group?f=name omits id from response JSON yet still records the real created ID in audit context.
	auditCtx, auditState := auditctx.WithState(t.Context())
	createReq := httptest.NewRequest(http.MethodPost, "/?f=name", strings.NewReader(`{"name":"Auditors","word":"auditors"}`)).WithContext(auditCtx)
	createRec := httptest.NewRecorder()
	handler.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusOK {
		t.Fatalf("POST /?f=name: got %d body %s", createRec.Code, createRec.Body.String())
	}
	if strings.Contains(createRec.Body.String(), `"id"`) || !strings.Contains(createRec.Body.String(), `"name":"Auditors"`) {
		t.Fatalf("unexpected POST /?f=name body: %s", createRec.Body.String())
	}
	event := auditState.Snapshot()
	if event.ResourceID == "" || event.ResourceID == "0" || event.Operation != "create" {
		t.Fatalf("POST /?f=name audit event = %+v, want operation=create and non-zero resource_id", event)
	}
}
