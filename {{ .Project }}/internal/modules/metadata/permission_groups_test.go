package metadata

import (
	"encoding/json"
	"errors"
	"testing"

	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

func TestReconcilePermissionGroups(t *testing.T) {
	t.Parallel()
	m, err := New(&db.Store{}, localization.New())
	if err != nil {
		t.Fatal(err)
	}
	before := json.RawMessage(`{
		"schema_version":2,"default_locale":"zh-CN","scopes":["admin"],
		"locales":[{"tag":"zh-CN","name":"简体中文","enabled":true}],
		"messages":{"zh-CN":{"backend":{},"frontend":{"groups":{"admin:system:user":"用户","admin:system:old":"旧组"}}}}
	}`)
	afterRenamed := json.RawMessage(`{
		"schema_version":2,"default_locale":"zh-CN","scopes":["admin"],
		"locales":[{"tag":"zh-CN","name":"简体中文","enabled":true}],
		"messages":{"zh-CN":{"backend":{},"frontend":{"groups":{"admin:system:user":"用户","admin:system:new":"新组"}}}}
	}`)

	// Missing permissionGroups wiring returns error when a group changes.
	if err := m.reconcilePermissionGroups(t.Context(), before, afterRenamed, map[string]string{"admin:system:old": "admin:system:new"}); err == nil {
		t.Fatal("expected error when permissionGroups is nil")
	}

	// Non-empty deleted/renamed group returns ErrGroupNotEmpty.
	m.SetPermissionGroups(fakeGroups{empty: false})
	if err := m.reconcilePermissionGroups(t.Context(), before, afterRenamed, map[string]string{"admin:system:old": "admin:system:new"}); !errors.Is(err, ErrGroupNotEmpty) {
		t.Fatalf("expected ErrGroupNotEmpty, got %v", err)
	}

	// Empty group succeeds.
	m.SetPermissionGroups(fakeGroups{empty: true})
	if err := m.reconcilePermissionGroups(t.Context(), before, afterRenamed, map[string]string{"admin:system:old": "admin:system:new"}); err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}

	// Cross-scope rename rejected.
	if err := m.reconcilePermissionGroups(t.Context(), before, afterRenamed, map[string]string{"admin:system:old": "h5:system:new"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for cross-scope rename, got %v", err)
	}

	// Empty before with moves rejected.
	if err := m.reconcilePermissionGroups(t.Context(), nil, afterRenamed, map[string]string{"admin:system:old": "admin:system:new"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for moves without before, got %v", err)
	}
}
