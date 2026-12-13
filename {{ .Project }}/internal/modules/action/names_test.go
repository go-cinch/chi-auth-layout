package action

import (
	"encoding/json"
	"strings"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/i18n"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

func nameCatalogFixture() localization.Catalog {
	catalog := actionCatalogFixture()
	catalog.Locales = append(catalog.Locales, localization.Language{Tag: "zh-CN", Name: "中文", Enabled: true})
	catalog.Messages = map[string]localization.Messages{
		"en-US": {Frontend: map[string]any{
			"actions":    map[string]any{"admin:custom:system:override": "Custom access"},
			"resources":  map[string]any{"admin:system:user": "User", "admin:demo:record": "Record"},
			"operations": map[string]any{"read": "Read", "update": "Update"},
		}},
		"zh-CN": {Frontend: map[string]any{
			"resources":  map[string]any{"admin:system:user": "用户"},
			"operations": map[string]any{"read": "查看", "update": "更新"},
		}},
	}
	return catalog
}

func TestActionNamesFollowActualBindings(t *testing.T) {
	t.Parallel()
	catalog := nameCatalogFixture()
	read := ResourceBinding{ResourceKey: "admin:system:user", Operation: "read"}
	update := ResourceBinding{ResourceKey: "admin:system:user", Operation: "update"}
	for _, test := range []struct {
		name, word, locale, want string
		bindings                 []ResourceBinding
	}{
		{"canonical", "admin:read:system:user", "en-US", "Read User", []ResourceBinding{read}},
		{"renamed word", "admin:read:custom:users", "en-US", "Read User", []ResourceBinding{read}},
		{"different operation", "admin:read:system:user", "en-US", "Update User", []ResourceBinding{update}},
		{"different resource", "admin:read:demo:record", "en-US", "Read User", []ResourceBinding{read}},
		{"explicit override", "admin:custom:system:override", "zh-CN", "Custom access", []ResourceBinding{read}},
		{"localized", "admin:read:custom:users", "zh-CN", "查看用户", []ResourceBinding{read}},
		{"multiple bindings", "admin:custom:system:access", "en-US", "Update User / Read User", []ResourceBinding{update, read, update}},
		{"missing translation", "admin:read:custom:users", "en-US", "Read admin:unknown:record", []ResourceBinding{ {ResourceKey: "admin:unknown:record", Operation: "read"}}},
		{"missing operation", "admin:read:custom:users", "zh-CN", "export 用户", []ResourceBinding{ {ResourceKey: "admin:system:user", Operation: "export"}}},
		{"partial translation preserves other bindings", "admin:read:custom:users", "zh-CN", "查看用户 / 查看 admin:unknown:record", []ResourceBinding{read, {ResourceKey: "admin:unknown:record", Operation: "read"}}},
		{"no bindings", "admin:all:system:all", "en-US", "admin:all:system:all", nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			value := Action{Word: test.word, Config: Config{Bindings: &test.bindings}}
			value.localizeName(catalog, test.locale)
			if value.Name != test.want {
				t.Fatalf("name=%q want=%q", value.Name, test.want)
			}
		})
	}
}

func installNameCatalog(t *testing.T, m *Module) localization.Catalog {
	t.Helper()
	catalog := nameCatalogFixture()
	raw, err := json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.catalogSource.(*localization.Module).Install(raw); err != nil {
		t.Fatal(err)
	}
	return catalog
}

func TestBindingNamesAgreeAcrossReads(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearActions(t, store)
	installNameCatalog(t, m)

	word := "admin:read:custom:users"
	storedConfig := `{"bindings":[{"resource_key":"admin:system:user","operation":"update"}]}`
	id := insertActionRow(t, store, "NAME0001", "admin:system:user", word, storedConfig)

	ctx := i18n.WithLocale(t.Context(), "en-US")
	detail, err := m.Get(ctx, id)
	if err != nil || detail.Name != "Update User" {
		t.Fatalf("detail=%+v err=%v", detail, err)
	}
	associations, err := m.Lookup(ctx, store.DB, []string{"NAME0001"})
	if err != nil || len(associations) != 1 || associations[0].Name != detail.Name {
		t.Fatalf("associations=%+v err=%v", associations, err)
	}

	// A sparse name read needs labels and binding identities, not the resource graph.
	source := &narrowCatalogSource{source: m.catalogSource.(*localization.Module)}
	m.catalogSource = source
	list, err := m.List(ctx, ListActionsInput{Fields: report.Fields{"name"}})
	if err != nil || len(list.Items) != 1 || list.Items[0].Name != detail.Name {
		t.Fatalf("list=%+v err=%v", list, err)
	}
	if source.fields.Has("resource_catalog") {
		t.Fatal("name-only read loaded resource mappings")
	}
	encoded, err := json.Marshal(list.Items[0])
	if err != nil || string(encoded) != `{"name":"Update User"}` {
		t.Fatalf("projection=%s err=%v", encoded, err)
	}
	summaries, err := m.LookupSummaries(ctx, store.DB, []string{"NAME0001"})
	if err != nil || summaries["NAME0001"].Name != detail.Name {
		t.Fatalf("summaries=%+v err=%v", summaries, err)
	}
}

func TestBindingNamesDriveKeywordAndNameFilters(t *testing.T) {
	t.Parallel()
	for _, field := range []string{"q", "name"} {
		t.Run(field, func(t *testing.T) {
			m, store := newTestModule(t)
			clearActions(t, store)
			installNameCatalog(t, m)
			word := "admin:custom:alias:access"
			cfg := `{"bindings":[{"resource_key":"admin:system:user","operation":"update"}]}`
			insertActionRow(t, store, "FILT0001", "admin:system:user", word, cfg)

			input := ListActionsInput{Scope: "admin", Fields: report.Fields{"name"}}
			if field == "q" {
				input.Q = "Update User"
			} else {
				input.Name = "Update User"
			}
			value, err := m.List(i18n.WithLocale(t.Context(), "en-US"), input)
			if err != nil || value.Total != 1 || len(value.Items) != 1 || value.Items[0].Name != "Update User" {
				t.Fatalf("result=%+v err=%v", value, err)
			}
		})
	}
}

func TestNameFilterDatabaseFailure(t *testing.T) {
	t.Parallel()
	_, err := newRawTestModule(t).List(t.Context(), ListActionsInput{Q: "name"})
	if err == nil || !strings.Contains(err.Error(), "load action filter names") {
		t.Fatalf("error=%v", err)
	}
}
