package role

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestManagementSummary(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	ctx := t.Context()
	clearRoles(t, store)

	actionDashboard := dbtest.ActionCode(t, store, testWordDashboard)
	actionUserRead := dbtest.ActionCode(t, store, testWordUserRead)
	actionUserAdd := dbtest.ActionCode(t, store, testWordUserAdd)
	if _, err := m.Create(ctx, CreateRoleInput{Name: "No Perm", Word: "sum_none"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, CreateRoleInput{
		Name:        "One Perm",
		Word:        "sum_one",
		ActionCodes: []string{actionDashboard},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, CreateRoleInput{
		Name:        "Two Perm",
		Word:        "sum_two",
		ActionCodes: []string{actionUserRead, actionUserAdd},
	}); err != nil {
		t.Fatal(err)
	}

	value, err := m.Summary(ctx)
	if err != nil || value.Total != 3 || len(value.Counts) != 2 || value.Counts["with_permissions"] != 2 || value.Counts["without_permissions"] != 1 || value.Trend == nil || value.Groups == nil {
		t.Fatalf("summary: %#v %v", value, err)
	}
	if len(value.Groups) != 2 || value.Groups[0].Name != testGroupUser || value.Groups[0].Count != 2 || value.Groups[1].Name != testGroupDashboard || value.Groups[1].Count != 1 {
		t.Fatalf("groups: %#v", value.Groups)
	}

	totalOnly, err := m.Summary(ctx, "total")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(totalOnly)
	if err != nil || string(data) != `{"total":3}` {
		t.Fatal(string(data), err)
	}

	// Selecting only "groups" exercises the table-less projection branch.
	groupsOnly, err := m.Summary(ctx, "groups")
	if err != nil || len(groupsOnly.Groups) != 2 {
		t.Fatalf("groups only: %#v %v", groupsOnly, err)
	}

	if _, err := m.Summary(ctx, "unknown"); err == nil {
		t.Fatal("accepted unknown field")
	}

	rawModule, _ := newTestModuleWithStore(t, dbtest.OpenRaw(t))
	if _, err := rawModule.Summary(ctx); err == nil {
		t.Fatal("query error ignored")
	}
}

func TestManagementSummaryHTTP(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearRoles(t, store)
	handler := m.HTTP()

	request := func(h http.Handler, target string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
		if w.Code != want {
			t.Fatalf("%s: %d %s", target, w.Code, w.Body.String())
		}
		return w.Body.String()
	}

	request(handler, "/summary?q=x", http.StatusBadRequest)
	for _, q := range []string{"f=", "f=total&f=counts", "f=unknown", "f=total,total"} {
		request(handler, "/summary?"+q, http.StatusBadRequest)
	}
	request(handler, "/summary?q=%zz", http.StatusBadRequest)

	body := request(handler, "/summary", http.StatusOK)
	if !strings.Contains(body, `"total":0`) || !strings.Contains(body, `"groups":[]`) || !strings.Contains(body, `"trend":[]`) {
		t.Fatal(body)
	}
	selected := request(handler, "/summary?f=total", http.StatusOK)
	if strings.TrimSpace(selected) != `{"total":0}` {
		t.Fatalf("selected summary: %s", selected)
	}

	rawModule, _ := newTestModuleWithStore(t, dbtest.OpenRaw(t))
	request(rawModule.HTTP(), "/summary", http.StatusInternalServerError)
}

func TestRolePermissionFilter(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	ctx := t.Context()
	clearRoles(t, store)

	if _, err := m.Create(ctx, CreateRoleInput{Name: "Without", Word: "perm_without"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, CreateRoleInput{Name: "With", Word: "perm_with", ActionCodes: []string{dbtest.ActionCode(t, store, testWordDashboard)}}); err != nil {
		t.Fatal(err)
	}

	handler := m.HTTP()
	for _, q := range []string{"has_permissions=", "has_permissions=1", "has_permissions=False", "has_permissions=true&has_permissions=false"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/?"+q, nil))
		if w.Code != http.StatusBadRequest {
			t.Fatal(q, w.Code)
		}
	}

	for _, want := range []bool{true, false} {
		res, err := m.List(ctx, ListRolesInput{HasPermissions: &want})
		if err != nil || res.Total != 1 {
			t.Fatalf("has_permissions=%v: %#v %v", want, res, err)
		}
	}

	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/?has_permissions=false", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"perm_without"`) {
		t.Fatal(w.Code, w.Body.String())
	}
}
