package metadata

import (
	"encoding/json"
	"errors"
	"testing"

	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

func TestMigrateResourcePermissions(t *testing.T) {
	t.Parallel()
	m, err := New(&db.Store{}, localization.New())
	if err != nil {
		t.Fatal(err)
	}
	before := json.RawMessage(`{
		"schema_version":2,"default_locale":"zh-CN","scopes":["admin"],
		"resource_catalog":` + testRCJSON + `,
		"locales":[{"tag":"zh-CN","name":"简体中文","enabled":true}],
		"messages":{"zh-CN":{"backend":{},"frontend":{"resources":{"admin:system:user":"用户"}}}}
	}`)
	after := json.RawMessage(`{
		"schema_version":2,"default_locale":"zh-CN","scopes":["admin"],
		"resource_catalog":{"resources":{"admin:system":{"kind":"directory","sort":0},"admin:system:user":{"kind":"resource","parent":"admin:system","sort":0,"entries":{"admin:menu:system:user":{"path":"/people/user"}},"operations":{"read":{"entry_keys":["admin:menu:system:user"],"button_keys":["admin:system:user:query"]}}}},"buttons":{"admin:system:user:query":{"btn":["admin:btn:system:user:query"],"http":[{"method":"GET","path":"/user"}],"grpc":[]}}},
		"locales":[{"tag":"zh-CN","name":"简体中文","enabled":true}],
		"messages":{"zh-CN":{"backend":{},"frontend":{"resources":{"admin:system:user":"用户"}}}}
	}`)

	// Unchanged resource catalog is a no-op even without resourcePermissions wired.
	if err := m.migrateResourcePermissions(t.Context(), before, before, nil, nil); err != nil {
		t.Fatalf("unchanged catalog failed: %v", err)
	}

	// Changed resource catalog without resourcePermissions fails.
	if err := m.migrateResourcePermissions(t.Context(), before, after, nil, nil); err == nil {
		t.Fatal("expected error when resourcePermissions is nil")
	}

	// Rejected by reconciler -> ErrInvalid.
	m.SetResourcePermissions(fakeResources{valid: false})
	if err := m.migrateResourcePermissions(t.Context(), before, after, nil, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid, got %v", err)
	}

	// Accepted by reconciler -> nil.
	m.SetResourcePermissions(fakeResources{valid: true})
	if err := m.migrateResourcePermissions(t.Context(), before, after, nil, nil); err != nil {
		t.Fatalf("expected nil, got %v", err)
	}
}
