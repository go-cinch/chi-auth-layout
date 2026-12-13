package usergroup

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
	clearGroups(t, store)
	ctx := t.Context()

	if _, err := m.Create(ctx, CreateUserGroupInput{
		Name:        "Ops",
		Word:        "ops",
		ActionCodes: []string{dbtest.ActionCode(t, store, testWordAdminDefault)},
		UserIDs:     []int64{2, 3},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, CreateUserGroupInput{
		Name:        "Support",
		Word:        "support",
		ActionCodes: []string{dbtest.ActionCode(t, store, testWordH5Default)},
		UserIDs:     []int64{2},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, CreateUserGroupInput{Name: "Empty", Word: "empty"}); err != nil {
		t.Fatal(err)
	}

	value, err := m.Summary(ctx)
	if err != nil || value.Total != 3 || len(value.Counts) != 5 ||
		value.Counts["with_permissions"] != 2 ||
		value.Counts["without_permissions"] != 1 ||
		value.Counts["memberships"] != 3 ||
		value.Counts["unique_members"] != 2 ||
		value.Counts["empty_groups"] != 1 ||
		value.Trend == nil || len(value.Groups) != 3 {
		t.Fatalf("summary: %#v %v", value, err)
	}
	if value.Groups[0].Name != "Ops" || value.Groups[0].Count != 2 || value.Groups[1].Name != "Support" || value.Groups[1].Count != 1 {
		t.Fatalf("groups order: %#v", value.Groups)
	}

	// Selected field projections.
	totalOnly, err := m.Summary(ctx, "total")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(totalOnly)
	if err != nil || string(data) != `{"total":3}` {
		t.Fatalf("total only: %s %v", data, err)
	}
	groupsOnly, err := m.Summary(ctx, "groups")
	if err != nil || len(groupsOnly.Groups) != 3 {
		t.Fatalf("groups only: %#v %v", groupsOnly, err)
	}
	if _, err := m.Summary(ctx, "unknown"); err == nil {
		t.Fatal("accepted unknown field")
	}
	if _, err := newRawTestModule(t).Summary(ctx); err == nil {
		t.Fatal("expected summary error on empty schema")
	}
}

func TestManagementSummaryHTTP(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearGroups(t, store)
	handler := m.HTTP()
	request := func(target string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
		if w.Code != want {
			t.Fatalf("%s: %d %s", target, w.Code, w.Body.String())
		}
		return w.Body.String()
	}

	request("/summary?q=x", http.StatusBadRequest)
	for _, q := range []string{"f=", "f=total&f=counts", "f=unknown", "f=total,total"} {
		request("/summary?"+q, http.StatusBadRequest)
	}
	request("/summary?q=%zz", http.StatusBadRequest)

	body := request("/summary", http.StatusOK)
	if !strings.Contains(body, `"total":0`) || !strings.Contains(body, `"groups":[]`) || !strings.Contains(body, `"trend":[]`) {
		t.Fatal(body)
	}
	totalBody := request("/summary?f=total", http.StatusOK)
	if strings.TrimSpace(totalBody) != `{"total":0}` {
		t.Fatalf("totalBody: %s", totalBody)
	}

	w := httptest.NewRecorder()
	newRawTestModule(t).HTTP().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/summary", nil))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("summary 500: %d %s", w.Code, w.Body.String())
	}
}

func TestGroupRelationFilters(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearGroups(t, store)
	ctx := t.Context()

	adminDefault := dbtest.ActionCode(t, store, testWordAdminDefault)
	if _, err := m.Create(ctx, CreateUserGroupInput{Name: "PermOnly", Word: "perm-only", ActionCodes: []string{adminDefault}}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, CreateUserGroupInput{Name: "MemberOnly", Word: "member-only", UserIDs: []int64{2}}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, CreateUserGroupInput{Name: "Both", Word: "both", ActionCodes: []string{adminDefault}, UserIDs: []int64{2}}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, CreateUserGroupInput{Name: "Neither", Word: "neither"}); err != nil {
		t.Fatal(err)
	}

	handler := m.HTTP()
	for _, field := range []string{"has_permissions", "has_members"} {
		for _, q := range []string{field + "=", field + "=1", field + "=False", field + "=true&" + field + "=false"} {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/?"+q, nil))
			if w.Code != http.StatusBadRequest {
				t.Fatal(q, w.Code)
			}
		}
	}

	tVal, fVal := true, false
	both, err := m.List(ctx, ListUserGroupsInput{HasPermissions: &tVal, HasMembers: &tVal})
	if err != nil || both.Total != 1 || both.Items[0].Word != "both" {
		t.Fatalf("both: %+v %v", both, err)
	}
	neither, err := m.List(ctx, ListUserGroupsInput{HasPermissions: &fVal, HasMembers: &fVal})
	if err != nil || neither.Total != 1 || neither.Items[0].Word != "neither" {
		t.Fatalf("neither: %+v %v", neither, err)
	}

	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/?has_permissions=true&has_members=false", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"word":"perm-only"`) {
		t.Fatal(w.Code, w.Body.String())
	}
}
