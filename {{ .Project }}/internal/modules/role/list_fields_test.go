package role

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
	m, store := newTestModule(t)
	ctx := t.Context()
	clearRoles(t, store)

	if _, err := m.Create(ctx, CreateRoleInput{Name: "Projected", Word: "projected"}); err != nil {
		t.Fatal(err)
	}

	// Nil association module makes accidental enrichment fail immediately.
	noActions := &Module{store: store, limits: pagination.Limits{MaxP: 10000, MaxS: 10000}}
	input := ListRolesInput{Fields: report.Fields{"name"}}
	value, err := noActions.List(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if len(value.Items) != 1 {
		t.Fatalf("items: %+v", value)
	}
	encoded, err := json.Marshal(value.Items[0])
	if err != nil || string(encoded) != `{"name":"Projected"}` {
		t.Fatalf("projection: %s %v", encoded, err)
	}

	for _, fields := range []report.Fields{
		{},
		{"unknown"},
		{"name", "name"},
	} {
		input.Fields = fields
		if _, err := noActions.List(ctx, input); err == nil {
			t.Fatal("accepted invalid selector")
		}
	}

	handler := noActions.HTTP()
	for _, query := range []string{"f=", "f=unknown", "f=name,name", "f=name,", "f=name&f=name", "f=Key"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/?"+query, nil))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", query, response.Code, response.Body.String())
		}
	}

	// An empty selected page retains the normal pagination envelope.
	clearRoles(t, store)
	input.Fields = report.Fields{"name"}
	value, err = noActions.List(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err = json.Marshal(value)
	if err != nil || string(encoded) != `{"items":[],"t":0,"p":1,"s":1}` {
		t.Fatalf("empty page: %s %v", encoded, err)
	}
}

func TestRoleListSelectedCodesAndEmptyAssociations(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	ctx := t.Context()
	clearRoles(t, store)

	if _, err := m.Create(ctx, CreateRoleInput{Name: "No Actions", Word: "no_actions"}); err != nil {
		t.Fatal(err)
	}

	for _, fields := range []report.Fields{
		{"action_codes"}, {"actions"}, {"action_codes", "actions"},
	} {
		value, err := m.List(ctx, ListRolesInput{Fields: fields})
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(value.Items[0])
		if err != nil {
			t.Fatal(err)
		}
		var result map[string][]any
		if err := json.Unmarshal(encoded, &result); err != nil {
			t.Fatal(err)
		}
		if len(result) != len(fields) {
			t.Fatal(string(encoded))
		}
		for _, field := range fields {
			if values, ok := result[field]; !ok || values == nil || len(values) != 0 {
				t.Fatal(string(encoded))
			}
		}
	}
}

func TestSelectedActionSummaries(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	ctx := t.Context()
	clearRoles(t, store)

	actionDashboard := dbtest.ActionCode(t, store, testWordDashboard)
	actionUserRead := dbtest.ActionCode(t, store, testWordUserRead)
	if _, err := m.Create(ctx, CreateRoleInput{Name: "empty", Word: "summary_empty"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, CreateRoleInput{
		Name:        "assigned",
		Word:        "summary_assigned",
		ActionCodes: []string{actionDashboard, actionUserRead},
	}); err != nil {
		t.Fatal(err)
	}

	size := int32(2)
	// Summaries-only lookup path (actionsLoaded == false).
	value, err := m.List(ctx, ListRolesInput{PageSize: &size, Fields: report.Fields{"name", "action_summaries"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(value.Items) != 2 || value.Items[0].Name != "assigned" || value.Items[0].ActionSummaries == nil || len(*value.Items[0].ActionSummaries) != 2 {
		t.Fatalf("summaries only: %#v", value.Items)
	}
	if value.Items[1].Name != "empty" || value.Items[1].ActionSummaries == nil || len(*value.Items[1].ActionSummaries) != 0 {
		t.Fatalf("empty summaries: %#v", value.Items[1])
	}
	if (*value.Items[0].ActionSummaries)[0].Code != actionDashboard || (*value.Items[0].ActionSummaries)[1].Code != actionUserRead {
		t.Fatalf("summary order: %#v", *value.Items[0].ActionSummaries)
	}

	// Reusing already-loaded actions path (actionsLoaded == true).
	withActions, err := m.List(ctx, ListRolesInput{PageSize: &size, Fields: report.Fields{"actions", "action_summaries"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(withActions.Items) != 2 || withActions.Items[0].ActionSummaries == nil || len(*withActions.Items[0].ActionSummaries) != 2 {
		t.Fatalf("actions+summaries: %#v", withActions.Items)
	}
}
