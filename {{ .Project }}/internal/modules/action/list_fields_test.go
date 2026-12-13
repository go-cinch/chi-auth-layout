package action

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

func TestListFieldProjection(t *testing.T) {
	t.Parallel()
	store := dbtest.Open(t)
	clearActions(t, store)
	insertActionRow(t, store, "PROJ0001", "admin:demo:record", "admin:read:demo:record", `{"bindings":[]}`)

	localizer := localization.New()
	m := &Module{store: store, catalogSource: localizer, limits: pagination.Limits{MaxP: 10000, MaxS: 10000}}
	input := ListActionsInput{Fields: report.Fields{"word"}}
	value, err := m.List(t.Context(), input)
	if err != nil || len(value.Items) != 1 {
		t.Fatalf("items: %+v %v", value, err)
	}
	encoded, err := json.Marshal(value.Items[0])
	if err != nil || string(encoded) != `{"word":"admin:read:demo:record"}` {
		t.Fatalf("projection: %s %v", encoded, err)
	}

	for _, fields := range []report.Fields{ {}, {"unknown"}, {"word", "word"}} {
		input.Fields = fields
		if _, err := m.List(t.Context(), input); err == nil {
			t.Fatal("accepted invalid selector")
		}
	}

	handler := m.HTTP()
	for _, query := range []string{"f=", "f=unknown", "f=word,word", "f=word,", "f=word&f=word", "f=Key"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/?"+query, nil))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", query, response.Code, response.Body.String())
		}
	}

	// An empty selected page retains the normal pagination envelope.
	clearActions(t, store)
	input.Fields = report.Fields{"word"}
	value, err = m.List(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err = json.Marshal(value)
	if err != nil || string(encoded) != `{"items":[],"t":0,"p":1,"s":1}` {
		t.Fatalf("empty page: %s %v", encoded, err)
	}
}

func TestListFieldSelectionUsesCurrentCatalog(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearActions(t, store)
	localizer := m.catalogSource.(*localization.Module)
	word := "admin:read:system:user"
	stored := Config{Bindings: &[]ResourceBinding{ {ResourceKey: "admin:system:user", Operation: "read", FeatureKeys: []string{"admin:system:user:query"}}}}
	if err := resolveStoredConfig(localizer.Current(), word, &stored); err != nil {
		t.Fatal(err)
	}
	rawStored, err := marshalStoredConfig(stored)
	if err != nil {
		t.Fatal(err)
	}
	id := insertActionRow(t, store, "ABCDEFGH", "admin:system:user", word, string(rawStored))

	// Update catalog after insertion and verify both Get and sparse List project the current catalog.
	catalog := localizer.Current()
	feature := catalog.ResourceCatalog.Buttons["admin:system:user:query"]
	feature.HTTP = []localization.HTTPPath{ {Method: "GET", Path: "/new-user"}}
	feature.Btn = []string{"admin:btn:system:user:current"}
	catalog.ResourceCatalog.Buttons["admin:system:user:query"] = feature
	node := catalog.ResourceCatalog.Resources["admin:system:user"]
	entry := node.Entries["admin:menu:system:user"]
	entry.Path = "/current-user"
	node.Entries["admin:menu:system:user"] = entry
	catalog.ResourceCatalog.Resources["admin:system:user"] = node
	rawCatalog, _ := json.Marshal(catalog)
	if err := localizer.Install(rawCatalog); err != nil {
		t.Fatal(err)
	}

	detail, err := m.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	result, err := m.List(t.Context(), ListActionsInput{Fields: report.Fields{"config"}})
	if err != nil || len(result.Items) != 1 {
		t.Fatalf("list config: %+v %v", result, err)
	}
	expected, _ := json.Marshal(detail)
	actual, _ := json.Marshal(result.Items[0])
	var full, selected map[string]json.RawMessage
	if err := json.Unmarshal(expected, &full); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(actual, &selected); err != nil {
		t.Fatal(err)
	}
	if len(selected) != 1 || string(full["config"]) != string(selected["config"]) {
		t.Fatalf("config differs: detail=%s selected=%s", full["config"], actual)
	}
}

type unneededCatalogSource struct{}

func (unneededCatalogSource) Select([]string) localization.Catalog {
	panic("unselected catalog was loaded")
}

func (unneededCatalogSource) Current() localization.Catalog { panic("unselected catalog was loaded") }

func TestIdentityProjectionSkipsCatalogAndMappingDependencies(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearActions(t, store)
	id := insertActionRow(t, store, "IDONLY01", "admin:demo:record", "admin:read:demo:record", `{"bindings":[]}`)

	m.catalogSource = unneededCatalogSource{}
	result, err := m.List(t.Context(), ListActionsInput{Fields: report.Fields{"id"}})
	if err != nil || len(result.Items) != 1 {
		t.Fatalf("list id: %+v %v", result, err)
	}
	raw, err := json.Marshal(result.Items[0])
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(raw, &got); err != nil || got.ID != id {
		t.Fatalf("raw=%s want id=%d", raw, id)
	}
}
