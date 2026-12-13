package action

import (
	"encoding/json"
	"reflect"
	"testing"

	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

func resourceMoveCatalog(key string) localization.Catalog {
	feature := key + ":query"
	return localization.Catalog{SchemaVersion: 2, DefaultLocale: "en-US", Scopes: []string{"admin"}, Operations: localization.FixedOperations, Locales: []localization.Language{ {Tag: "en-US", Name: "English", Enabled: true}}, Messages: map[string]localization.Messages{"en-US": {}}, ResourceCatalog: localization.ResourceCatalog{
		Resources: map[string]localization.Resource{key: {Kind: "resource", Entries: map[string]localization.ResourceEntry{"admin:menu:system:user": {Path: "/system/user"}}, Operations: map[string]localization.ResourceOperation{"read": {EntryKeys: []string{"admin:menu:system:user"}, ButtonKeys: []string{feature}}}}},
		Buttons:   map[string]localization.Feature{feature: {Btn: []string{"admin:btn:system:user:query"}, HTTP: []localization.HTTPPath{ {Method: "GET", Path: "/user"}}, GRPC: []string{}}},
	}}
}

func TestCatalogPublishNarrowsExistingWildcardBinding(t *testing.T) {
	t.Parallel()
	const key = "admin:system:user"
	const word = "admin:all:assigned:ptest"
	before := resourceMoveCatalog(key)
	current := before.ResourceCatalog.Resources[key]
	current.PermissionScope = "*"
	before.ResourceCatalog.Resources[key] = current
	after := resourceMoveCatalog(key)

	raw := json.RawMessage(`{"bindings":[{"resource_key":"admin:system:user","operation":"*","feature_keys":[]}],"permission_scope":"*"}`)
	migrate := func() Config {
		t.Helper()
		got, changed, err := MigrateResourceConfig(before.ResourceCatalog, after, word, raw, nil, nil)
		if err != nil || !changed {
			t.Fatalf("publish: changed=%t err=%v", changed, err)
		}
		var config Config
		if err := json.Unmarshal(got, &config); err != nil {
			t.Fatal(err)
		}
		if config.PermissionScope != "" || config.Bindings == nil || config.UI != nil || config.Endpoints != nil {
			t.Fatalf("unexpected migrated config: %s", got)
		}
		_, changed, err = MigrateResourceConfig(after.ResourceCatalog, after, word, got, nil, nil)
		if err != nil || changed {
			t.Fatalf("repeat publication: changed=%t err=%v", changed, err)
		}
		return config
	}
	config := migrate()
	want := []ResourceBinding{ {ResourceKey: key, Operation: "read", FeatureKeys: []string{key + ":query"}}}
	resolved, err := ResolveConfig(after, word, config)
	if err != nil || !reflect.DeepEqual(*config.Bindings, want) || len(resolved.Endpoints) != 1 || resolved.Endpoints[0].Method != "GET" || resolved.Endpoints[0].Path != "/user" {
		t.Fatalf("expected only configured read access: %+v %+v %v", config, resolved, err)
	}

	update := key + ":edit"
	after.ResourceCatalog.Resources[key].Operations["update"] = localization.ResourceOperation{ButtonKeys: []string{update}}
	after.ResourceCatalog.Buttons[update] = localization.Feature{HTTP: []localization.HTTPPath{ {Method: "PATCH", Path: "/user/{id}"}}}
	config = migrate()
	want = append(want, ResourceBinding{ResourceKey: key, Operation: "update", FeatureKeys: []string{update}})
	resolved, err = ResolveConfig(after, word, config)
	if err != nil || !reflect.DeepEqual(*config.Bindings, want) || len(resolved.Endpoints) != 2 {
		t.Fatalf("expected exactly the two configured operations: %+v %+v %v", config, resolved, err)
	}
	clear(after.ResourceCatalog.Resources[key].Operations)
	config = migrate()
	resolved, err = ResolveConfig(after, word, config)
	if err != nil || len(*config.Bindings) != 0 || len(resolved.Endpoints) != 0 || len(resolved.UI) != 0 {
		t.Fatalf("expected no grant without configured operations: %+v %+v %v", config, resolved, err)
	}
}

func TestResourceMovePreservesActionIdentityAndMigratesExplicitSelections(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearActions(t, store)
	ctx := t.Context()

	const oldKey = "admin:system:user"
	const newKey = "admin:people:person"
	before, _ := json.Marshal(resourceMoveCatalog(oldKey))
	after, _ := json.Marshal(resourceMoveCatalog(newKey))

	ordinary := `{"bindings":[{"resource_key":"admin:system:user","operation":"read","feature_keys":["admin:system:user:query"]}]}`
	defaults := `{"builtin":"default","resource_keys":["admin:system:user"],"feature_keys":["admin:system:user:query"]}`
	id1 := insertActionRow(t, store, "MIGR0001", "admin:business:people", "admin:read:business:people", ordinary)
	id2 := insertActionRow(t, store, "MIGR0002", "admin:system:general", "admin:default:system:default", defaults)

	valid, err := m.ReconcileResourcePermissions(ctx, before, after, map[string]string{oldKey: newKey}, map[string]string{oldKey + ":query": newKey + ":query"})
	if err != nil || !valid {
		t.Fatal(valid, err)
	}

	var word1, group1 string
	var cfg1 Config
	if err := store.DB.QueryRow(ctx, `SELECT word, action_group, config FROM t_action WHERE id = $1`, id1).Scan(&word1, &group1, &cfg1); err != nil {
		t.Fatal(err)
	}
	if word1 != "admin:read:business:people" || group1 != "admin:business:people" || cfg1.Bindings == nil || len(*cfg1.Bindings) != 1 || (*cfg1.Bindings)[0].ResourceKey != newKey || (*cfg1.Bindings)[0].FeatureKeys[0] != newKey+":query" {
		t.Fatalf("migrated ordinary row: word=%q group=%q cfg=%+v", word1, group1, cfg1)
	}

	var word2, group2 string
	var cfg2 Config
	if err := store.DB.QueryRow(ctx, `SELECT word, action_group, config FROM t_action WHERE id = $1`, id2).Scan(&word2, &group2, &cfg2); err != nil {
		t.Fatal(err)
	}
	if word2 != "admin:default:system:default" || group2 != "admin:system:general" || cfg2.ResourceKeys == nil || (*cfg2.ResourceKeys)[0] != newKey || cfg2.FeatureKeys[0] != newKey+":query" {
		t.Fatalf("migrated default row: word=%q group=%q cfg=%+v", word2, group2, cfg2)
	}
}

func TestResourceMigrationRejectsDanglingAndInvalidUpdates(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearActions(t, store)
	ctx := t.Context()

	before, _ := json.Marshal(resourceMoveCatalog("admin:system:user"))
	after, _ := json.Marshal(resourceMoveCatalog("admin:people:person"))

	if valid, err := m.ReconcileResourcePermissions(ctx, before, after, map[string]string{"admin:missing:user": "admin:people:person"}, nil); err != nil || valid {
		t.Fatal(valid, err)
	}
	if valid, err := m.ReconcileResourcePermissions(ctx, before, before, nil, nil); err != nil || !valid {
		t.Fatal(valid, err)
	}
	if valid, err := m.ReconcileResourcePermissions(ctx, before, json.RawMessage(`{"schema_version":9}`), nil, nil); err != nil || valid {
		t.Fatal(valid, err)
	}

	// Insert a valid row plus a dangling row; validation must reject before writing anything.
	idValid := insertActionRow(t, store, "MIGV0001", "admin:business:people", "admin:read:business:people", `{"bindings":[{"resource_key":"admin:system:user","operation":"read","feature_keys":[]}]}`)
	insertActionRow(t, store, "MIGD0002", "admin:business:people", "admin:read:business:dangling", `{"bindings":[{"resource_key":"admin:missing:user","operation":"read","feature_keys":[]}]}`)

	valid, err := m.ReconcileResourcePermissions(ctx, before, after, map[string]string{"admin:system:user": "admin:people:person"}, map[string]string{"admin:system:user:query": "admin:people:person:query"})
	if err != nil || valid {
		t.Fatalf("dangling binding accepted: valid=%v err=%v", valid, err)
	}
	var unchanged Config
	if err := store.DB.QueryRow(ctx, `SELECT config FROM t_action WHERE id = $1`, idValid).Scan(&unchanged); err != nil {
		t.Fatal(err)
	}
	if (*unchanged.Bindings)[0].ResourceKey != "admin:system:user" {
		t.Fatalf("earlier row was mutated before validation completed: %+v", unchanged)
	}

	// Reject rename targeting an already-existing key (merge hijacking) or duplicate targets.
	twoBefore := resourceMoveCatalog("admin:system:user")
	twoBefore.ResourceCatalog.Resources["admin:custom:dummy"] = twoBefore.ResourceCatalog.Resources["admin:system:user"]
	twoAfter := resourceMoveCatalog("admin:system:user")
	if validCatalogRenames(map[string]string{"admin:custom:dummy": "admin:system:user"}, twoBefore.ResourceCatalog.Resources, twoAfter.ResourceCatalog.Resources) {
		t.Fatal("rename into already-existing resource key was accepted")
	}
	twoNew := resourceMoveCatalog("admin:people:merged")
	if validCatalogRenames(map[string]string{"admin:system:user": "admin:people:merged", "admin:custom:dummy": "admin:people:merged"}, twoBefore.ResourceCatalog.Resources, twoNew.ResourceCatalog.Resources) {
		t.Fatal("duplicate rename target was accepted")
	}
}

func TestResourceMigrationPreservesExtensionsAndFeatureSelections(t *testing.T) {
	t.Parallel()
	const oldKey = "admin:system:user"
	const newKey = "admin:people:person"
	const extension = `{"count":9007199254740993}`
	before, after := resourceMoveCatalog(oldKey), resourceMoveCatalog(newKey)
	for _, test := range []struct {
		name, selection, wantSelection string
		endpoints                      int
	}{
		{"omitted", "", "", 1},
		{"null", `,"feature_keys":null`, "null", 1},
		{"empty", `,"feature_keys":[]`, "[]", 0},
		{"explicit", `,"feature_keys":["admin:system:user:query"]`, `["admin:people:person:query"]`, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			raw := json.RawMessage(`{"extension":` + extension + `,"bindings":[{"resource_key":"` + oldKey + `","operation":"read","extension":` + extension + test.selection + `}]}`)
			result, changed, err := MigrateResourceConfig(before.ResourceCatalog, after, "admin:read:business:people", raw, map[string]string{oldKey: newKey}, map[string]string{oldKey + ":query": newKey + ":query"})
			if err != nil || !changed {
				t.Fatalf("migration: changed=%v err=%v", changed, err)
			}
			var document map[string]json.RawMessage
			if err := json.Unmarshal(result, &document); err != nil {
				t.Fatal(err)
			}
			var bindings []map[string]json.RawMessage
			if err := json.Unmarshal(document["bindings"], &bindings); err != nil || len(bindings) != 1 {
				t.Fatalf("bindings=%s err=%v", document["bindings"], err)
			}
			if string(document["extension"]) != extension || string(bindings[0]["extension"]) != extension {
				t.Fatalf("unknown fields changed: %s", result)
			}
			if string(bindings[0]["resource_key"]) != `"`+newKey+`"` || string(bindings[0]["feature_keys"]) != test.wantSelection {
				t.Fatalf("selection changed: %s", document["bindings"])
			}
			var config Config
			if err := json.Unmarshal(result, &config); err != nil {
				t.Fatalf("decode=%v", err)
			}
			if config.UI != nil || config.Endpoints != nil {
				t.Fatalf("persisted derived projections: %s", result)
			}
			resolved, err := ResolveConfig(after, "admin:read:business:people", config)
			if err != nil || len(resolved.Endpoints) != test.endpoints {
				t.Fatalf("endpoints=%+v err=%v", resolved.Endpoints, err)
			}
			if _, changed, err := MigrateResourceConfig(after.ResourceCatalog, after, "admin:read:business:people", result, nil, nil); err != nil || changed {
				t.Fatalf("repeat migration: changed=%v err=%v", changed, err)
			}
		})
	}
}

func TestResourceMigrationRefreshesMappingsWithoutRenames(t *testing.T) {
	t.Parallel()
	const key = "admin:system:user"
	before, after := resourceMoveCatalog(key), resourceMoveCatalog(key)
	feature := after.ResourceCatalog.Buttons[key+":query"]
	feature.HTTP = []localization.HTTPPath{ {Method: "GET", Path: "/people"}}
	after.ResourceCatalog.Buttons[key+":query"] = feature
	raw := json.RawMessage(`{"bindings":[{"resource_key":"admin:system:user","operation":"read","feature_keys":null}],"permission_scope":"*","extension":{"keep":true}}`)
	result, changed, err := MigrateResourceConfig(before.ResourceCatalog, after, "admin:read:business:people", raw, nil, nil)
	if err != nil || !changed {
		t.Fatalf("migration: changed=%v err=%v", changed, err)
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(result, &document); err != nil {
		t.Fatal(err)
	}
	if _, exists := document["permission_scope"]; exists {
		t.Fatalf("stale wildcard projection retained: %s", result)
	}
	if string(document["extension"]) != `{"keep":true}` {
		t.Fatalf("stored extension changed: %s", result)
	}
}
