package usergroup

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestListFieldProjection(t *testing.T) {
	t.Parallel()
	store := dbtest.Open(t)
	clearGroups(t, store)
	dbtest.Exec(t, store, `INSERT INTO t_user_group (name, word) VALUES ('Auditors', 'auditors')`)

	// Nil association modules make accidental enrichment fail immediately.
	m := &Module{store: store, limits: pagination.Limits{MaxP: 10000, MaxS: 10000}}
	input := ListUserGroupsInput{Fields: report.Fields{"name"}}
	value, err := m.List(t.Context(), input)
	if err != nil || len(value.Items) != 1 {
		t.Fatalf("items: %+v %v", value, err)
	}
	encoded, err := json.Marshal(value.Items[0])
	if err != nil || string(encoded) != `{"name":"Auditors"}` {
		t.Fatalf("projection: %s %v", encoded, err)
	}

	for _, fields := range []report.Fields{
		{}, {"unknown"}, {"name", "name"},
	} {
		input.Fields = fields
		if _, err := m.List(t.Context(), input); err == nil {
			t.Fatal("accepted invalid selector")
		}
	}

	handler := m.HTTP()
	for _, query := range []string{"f=", "f=unknown", "f=name,name", "f=name,", "f=name&f=name", "f=Key"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/?"+query, nil))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", query, response.Code, response.Body.String())
		}
	}

	// An empty selected page retains the normal pagination envelope.
	clearGroups(t, store)
	input.Fields = report.Fields{"name"}
	value, err = m.List(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err = json.Marshal(value)
	if err != nil || string(encoded) != `{"items":[],"t":0,"p":1,"s":1}` {
		t.Fatalf("empty page: %s %v", encoded, err)
	}
}

func TestGroupScalarAndMemberProjection(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearGroups(t, store)
	if _, err := m.Create(t.Context(), CreateUserGroupInput{Name: "group", Word: "group"}); err != nil {
		t.Fatal(err)
	}

	// The internal id is loaded for the aggregate but omitted from JSON.
	value, err := m.List(t.Context(), ListUserGroupsInput{Fields: report.Fields{"name", "member_count"}})
	if err != nil || len(value.Items) != 1 {
		t.Fatalf("%+v %v", value, err)
	}
	encoded, err := json.Marshal(value.Items[0])
	if err != nil || string(encoded) != `{"member_count":0,"name":"group"}` {
		t.Fatalf("%s %v", encoded, err)
	}
}

func TestGroupScalarAndEmptyActions(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearGroups(t, store)
	if _, err := m.Create(t.Context(), CreateUserGroupInput{Name: "group", Word: "group"}); err != nil {
		t.Fatal(err)
	}

	value, err := m.List(t.Context(), ListUserGroupsInput{Fields: report.Fields{"name", "actions"}})
	if err != nil || len(value.Items) != 1 {
		t.Fatalf("%+v %v", value, err)
	}
	encoded, err := json.Marshal(value.Items[0])
	if err != nil || string(encoded) != `{"actions":[],"name":"group"}` {
		t.Fatalf("%s %v", encoded, err)
	}
}

func TestGroupSelectedCodesSkipAssociations(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearGroups(t, store)
	if _, err := m.Create(t.Context(), CreateUserGroupInput{
		Name:        "coded",
		Word:        "coded",
		ActionCodes: []string{dbtest.ActionCode(t, store, testWordAdminDefault), dbtest.ActionCode(t, store, testWordH5Default)},
	}); err != nil {
		t.Fatal(err)
	}

	// Nil out association modules to prove action_codes skips lookups.
	m.actions = nil
	m.users = nil
	value, err := m.List(t.Context(), ListUserGroupsInput{Fields: report.Fields{"action_codes"}})
	if err != nil || len(value.Items) != 1 {
		t.Fatalf("%+v %v", value, err)
	}
	encoded, err := json.Marshal(value.Items[0])
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		ActionCodes []string `json:"action_codes"`
	}
	if err := json.Unmarshal(encoded, &got); err != nil || len(got.ActionCodes) != 2 {
		t.Fatalf("%s %v", encoded, err)
	}
}

func TestSelectedActionSummaries(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearGroups(t, store)
	ctx := t.Context()

	empty, err := m.Create(ctx, CreateUserGroupInput{Name: "empty", Word: "empty"})
	if err != nil {
		t.Fatal(err)
	}
	assigned, err := m.Create(ctx, CreateUserGroupInput{
		Name:        "assigned",
		Word:        "assigned",
		ActionCodes: []string{dbtest.ActionCode(t, store, testWordAdminDefault), dbtest.ActionCode(t, store, testWordH5Default)},
	})
	if err != nil {
		t.Fatal(err)
	}

	size := int32(2)
	value, err := m.List(ctx, ListUserGroupsInput{PageSize: &size, Fields: report.Fields{"name", "action_summaries"}})
	if err != nil || len(value.Items) != 2 {
		t.Fatalf("%+v %v", value, err)
	}
	if value.Items[0].Name != "assigned" || value.Items[0].ActionSummaries == nil || len(*value.Items[0].ActionSummaries) != 2 {
		t.Fatalf("assigned summaries: %+v", value.Items[0])
	}
	if value.Items[1].Name != "empty" || value.Items[1].ActionSummaries == nil || len(*value.Items[1].ActionSummaries) != 0 {
		t.Fatalf("empty summaries: %+v", value.Items[1])
	}

	// When both actions and action_summaries are requested, summaries derive from loaded actions.
	got, err := m.Get(ctx, assigned.ID, "actions", "action_summaries")
	if err != nil || len(got.Actions) != 2 || got.ActionSummaries == nil || len(*got.ActionSummaries) != 2 {
		t.Fatalf("combined get: %+v %v", got, err)
	}
	gotEmpty, err := m.Get(ctx, empty.ID, "action_summaries")
	if err != nil || gotEmpty.ActionSummaries == nil || len(*gotEmpty.ActionSummaries) != 0 {
		t.Fatalf("empty get: %+v %v", gotEmpty, err)
	}
}
