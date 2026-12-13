package metadata

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

func TestMergeResourceCatalogPatch(t *testing.T) {
	t.Parallel()
	merged, err := mergeResourceCatalogPatch(json.RawMessage(testRCJSON), &ResourceCatalogPatch{
		Resources: map[string]json.RawMessage{
			"admin:system:role": json.RawMessage(`{"kind":"resource","parent":"admin:system","sort":1,"entries":{"admin:menu:system:role":{"path":"/system/role"}},"operations":{"read":{"entry_keys":["admin:menu:system:role"],"button_keys":[]}}}`),
		},
		Buttons: map[string]json.RawMessage{
			"admin:system:user:query": json.RawMessage(`null`),
		},
	})
	if err != nil {
		t.Fatalf("mergeResourceCatalogPatch failed: %v", err)
	}
	if _, ok := merged.Resources["admin:system:role"]; !ok {
		t.Fatal("expected added resource node")
	}
	if _, ok := merged.Buttons["admin:system:user:query"]; ok {
		t.Fatal("expected deleted button node")
	}

	if _, err := mergeResourceCatalogPatch(json.RawMessage(testRCJSON), &ResourceCatalogPatch{
		Resources: map[string]json.RawMessage{"admin:system:bad": json.RawMessage(`"not-an-object"`)},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for non-object resource patch, got %v", err)
	}
	if _, err := mergeResourceCatalogPatch(json.RawMessage(testRCJSON), &ResourceCatalogPatch{
		Buttons: map[string]json.RawMessage{"admin:system:bad": json.RawMessage(`"not-an-object"`)},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for non-object button patch, got %v", err)
	}
	if _, err := mergeResourceCatalogPatch(json.RawMessage(testRCJSON), &ResourceCatalogPatch{
		Resources: map[string]json.RawMessage{"admin:system:bad": json.RawMessage(`{"unknown_field":1}`)},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for unknown resource field, got %v", err)
	}
	if _, err := mergeResourceCatalogPatch(json.RawMessage(`not-json`), &ResourceCatalogPatch{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for malformed current resource catalog, got %v", err)
	}
	if merged, err := mergeResourceCatalogPatch(json.RawMessage(`{}`), &ResourceCatalogPatch{
		Resources: map[string]json.RawMessage{
			"admin:system": json.RawMessage(`{"kind":"directory","sort":1}`),
		},
		Buttons: map[string]json.RawMessage{
			"admin:system:user:query": json.RawMessage(`{"btn":[],"http":[],"grpc":[]}`),
		},
	}); err != nil || len(merged.Resources) != 1 || len(merged.Buttons) != 1 {
		t.Fatalf("expected patch on empty base to succeed, got %+v, %v", merged, err)
	}
	if _, err := mergeResourceCatalogPatch(json.RawMessage(testRCJSON), &ResourceCatalogPatch{
		Resources: map[string]json.RawMessage{"admin:system:user": json.RawMessage(`null`)},
	}); err != nil {
		t.Fatalf("expected delete resource patch to succeed, got %v", err)
	}
}

func TestMergeJSONObjectPatch(t *testing.T) {
	t.Parallel()
	base := json.RawMessage(`{"backend":{"A":"1","B":"2"},"frontend":{"resources":{"r1":"R1","r2":"R2"}}}`)
	patch := json.RawMessage(`{"backend":{"B":null,"C":"3"},"frontend":{"resources":{"r1":"Updated","r2":null}}}`)
	merged, err := mergeJSONObjectPatch(base, patch)
	if err != nil {
		t.Fatalf("mergeJSONObjectPatch failed: %v", err)
	}
	want := `{"backend":{"A":"1","C":"3"},"frontend":{"resources":{"r1":"Updated"}}}`
	if !jsonEqual(merged, []byte(want)) {
		t.Fatalf("merged = %s, want %s", merged, want)
	}

	if _, err := mergeJSONObjectPatch(base, json.RawMessage(`[]`)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for array patch, got %v", err)
	}
}

func TestApplyPublishPatchFields(t *testing.T) {
	t.Parallel()
	before, err := assembleState(
		coreRow{
			id: 1, revision: 1, updatedAt: testUpdatedAt, schemaVersion: 2, defaultLocale: "zh-CN",
			operations: []string{"read", "create", "update", "delete"}, groupOrder: []string{"admin:system:user"},
			groupDefaults: json.RawMessage(`{"admin:system:user":true}`), resourceCatalog: json.RawMessage(testRCJSON), metadata: json.RawMessage(`{"a":1}`),
		},
		[]scopeRow{
			{id: 1, revision: 1, sort: 0, enabled: true, updatedAt: testUpdatedAt, key: "admin", metadata: json.RawMessage(`{}`)},
			{id: 2, revision: 1, sort: 1, enabled: true, updatedAt: testUpdatedAt, key: "h5", metadata: json.RawMessage(`{}`)},
		},
		[]localeRow{
			{id: 1, revision: 1, sort: 0, enabled: true, updatedAt: testUpdatedAt, tag: "zh-CN", name: "简体中文", messages: json.RawMessage(testZhMsg), metadata: json.RawMessage(`{}`)},
			{id: 2, revision: 1, sort: 1, enabled: true, updatedAt: testUpdatedAt, tag: "en-US", name: "English", messages: json.RawMessage(testEnMsg), metadata: json.RawMessage(`{}`)},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	defLocale := "en-US"
	f := false
	tr := true
	order := []string{"admin:system:user"}
	next, _, err := applyPublishPatch(before, PublishInput{
		DefaultLocale:      &defLocale,
		GroupOrder:         &order,
		GroupDefaultsPatch: map[string]*bool{"admin:system:user": &f, "admin:system:role": &tr},
		MetadataPatch:      json.RawMessage(`{"b":2}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if next.DefaultLocale != "en-US" || next.GroupDefaults["admin:system:user"] || !next.GroupDefaults["admin:system:role"] {
		t.Fatalf("unexpected patched doc: %+v", next)
	}
	if !jsonEqual(next.Metadata, []byte(`{"a":1,"b":2}`)) {
		t.Fatalf("metadata = %s", next.Metadata)
	}
}

func TestPublishAffectedScopesIncludesToggledScope(t *testing.T) {
	t.Parallel()
	before, err := assembleState(
		coreRow{
			id: 1, revision: 1, updatedAt: testUpdatedAt, schemaVersion: 2, defaultLocale: "zh-CN",
			operations: []string{"read", "create", "update", "delete"}, groupOrder: []string{"admin:system:user"},
			groupDefaults: json.RawMessage(`{}`), resourceCatalog: json.RawMessage(testRCJSON), metadata: json.RawMessage(`{}`),
		},
		[]scopeRow{
			{id: 1, revision: 1, sort: 0, enabled: true, updatedAt: testUpdatedAt, key: "admin", metadata: json.RawMessage(`{}`)},
			{id: 2, revision: 1, sort: 1, enabled: false, updatedAt: testUpdatedAt, key: "h5", metadata: json.RawMessage(`{}`)},
		},
		[]localeRow{
			{id: 1, revision: 1, sort: 0, enabled: true, updatedAt: testUpdatedAt, tag: "zh-CN", name: "简体中文", messages: json.RawMessage(testZhMsg), metadata: json.RawMessage(`{}`)},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	toggled := []localization.Scope{
		{Key: "admin", Enabled: true},
		{Key: "h5", Enabled: true},
	}
	got := publishAffectedScopes(t.Context(), before, PublishInput{Scopes: &toggled})
	if !slices.Equal(got, []string{"admin", "h5"}) {
		t.Fatalf("publishAffectedScopes(toggled h5) = %v, want [admin h5]", got)
	}
	unchanged := []localization.Scope{
		{Key: "admin", Enabled: true},
		{Key: "h5", Enabled: false},
	}
	gotUnchanged := publishAffectedScopes(t.Context(), before, PublishInput{Scopes: &unchanged})
	if !slices.Equal(gotUnchanged, []string{"admin"}) {
		t.Fatalf("publishAffectedScopes(unchanged) = %v, want [admin]", gotUnchanged)
	}
}
