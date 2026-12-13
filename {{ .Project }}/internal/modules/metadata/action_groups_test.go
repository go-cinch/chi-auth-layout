package metadata

import (
	"errors"
	"slices"
	"testing"

	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
	"{{ .Computed.module_name_final }}/internal/modules/action"
)

func TestWriteActionGroupAndOrder(t *testing.T) {
	t.Parallel()
	m, store, _ := openMinimalModule(t)
	ctx := t.Context()

	// Create a new group.
	if ok, err := m.WriteActionGroup(ctx, action.GroupChange{
		Operation: "create",
		Word:      "admin:system:audit",
		Names:     map[string]string{"zh-CN": "审计", "en-US": "Audit"},
	}); err != nil || !ok {
		t.Fatalf("WriteActionGroup create = (%v, %v)", ok, err)
	}
	snap, err := m.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(snap.Value.GroupOrder, []string{"admin:system:user", "admin:system:audit"}) {
		t.Fatalf("GroupOrder after create = %v", snap.Value.GroupOrder)
	}

	// Duplicate create / unknown scope / unknown locale / missing default label rejected.
	if _, err := m.WriteActionGroup(ctx, action.GroupChange{
		Operation: "create",
		Word:      "admin:system:audit",
		Names:     map[string]string{"zh-CN": "审计"},
	}); !errors.Is(err, action.ErrGroupConflict) {
		t.Fatalf("duplicate create err = %v, want ErrGroupConflict", err)
	}
	if _, err := m.WriteActionGroup(ctx, action.GroupChange{
		Operation: "create",
		Word:      "unknown:system:audit",
		Names:     map[string]string{"zh-CN": "审计"},
	}); !errors.Is(err, action.ErrInvalid) {
		t.Fatalf("unknown scope err = %v, want ErrInvalid", err)
	}
	if _, err := m.WriteActionGroup(ctx, action.GroupChange{
		Operation: "create",
		Word:      "admin:system:other",
		Names:     map[string]string{"zh-CN": "其他", "fr-FR": "Autre"},
	}); !errors.Is(err, action.ErrInvalid) {
		t.Fatalf("unknown locale err = %v, want ErrInvalid", err)
	}
	if _, err := m.WriteActionGroup(ctx, action.GroupChange{
		Operation: "create",
		Word:      "admin:system:other",
		Names:     map[string]string{"en-US": "Other"},
	}); !errors.Is(err, action.ErrInvalid) {
		t.Fatalf("empty default locale err = %v, want ErrInvalid", err)
	}

	// Reorder conflict and invalid group rejected.
	if _, err := m.WriteActionGroupOrder(ctx, action.GroupOrder{
		ExpectedOrder: []string{"wrong"},
		Order:         []string{"admin:system:audit", "admin:system:user"},
	}); !errors.Is(err, action.ErrGroupConflict) {
		t.Fatalf("reorder conflict err = %v, want ErrGroupConflict", err)
	}
	if _, err := m.WriteActionGroupOrder(ctx, action.GroupOrder{
		ExpectedOrder: []string{"admin:system:user", "admin:system:audit"},
		Order:         []string{"admin:system:user", "admin:system:missing"},
	}); !errors.Is(err, action.ErrInvalid) {
		t.Fatalf("reorder invalid key err = %v, want ErrInvalid", err)
	}
	if _, err := m.WriteActionGroupOrder(ctx, action.GroupOrder{
		ExpectedOrder: []string{"admin:system:user", "admin:system:audit"},
		Order:         []string{"admin:system:user"},
	}); !errors.Is(err, action.ErrGroupConflict) {
		t.Fatalf("reorder incomplete err = %v, want ErrGroupConflict", err)
	}

	// Reorder success.
	if ok, err := m.WriteActionGroupOrder(ctx, action.GroupOrder{
		ExpectedOrder: []string{"admin:system:user", "admin:system:audit"},
		Order:         []string{"admin:system:audit", "admin:system:user"},
	}); err != nil || !ok {
		t.Fatalf("WriteActionGroupOrder = (%v, %v)", ok, err)
	}

	// Mark admin:system:user as default group to verify rename/delete carries group_defaults.
	dbtest.Exec(t, store, `UPDATE t_system_metadata SET group_defaults = '{"admin:system:user":true}'::jsonb WHERE id = 1`)

	// Rename group with wrong expected names -> conflict.
	if _, err := m.WriteActionGroup(ctx, action.GroupChange{
		Operation:     "update",
		OriginalWord:  "admin:system:user",
		Word:          "admin:system:members",
		ExpectedNames: map[string]string{"zh-CN": "旧名", "en-US": "Users"},
		Names:         map[string]string{"zh-CN": "成员", "en-US": "Members"},
	}); !errors.Is(err, action.ErrGroupConflict) {
		t.Fatalf("expected ErrGroupConflict on stale names, got %v", err)
	}

	// Rename group succeeds and migrates group_order & group_defaults.
	if ok, err := m.WriteActionGroup(ctx, action.GroupChange{
		Operation:     "update",
		OriginalWord:  "admin:system:user",
		Word:          "admin:system:members",
		ExpectedNames: map[string]string{"zh-CN": "用户", "en-US": "Users"},
		Names:         map[string]string{"zh-CN": "成员", "en-US": "Members"},
	}); err != nil || !ok {
		t.Fatalf("WriteActionGroup update = (%v, %v)", ok, err)
	}
	snap, err = m.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(snap.Value.GroupOrder, []string{"admin:system:audit", "admin:system:members"}) || !snap.Value.GroupDefaults["admin:system:members"] {
		t.Fatalf("state after rename = order %v defaults %v", snap.Value.GroupOrder, snap.Value.GroupDefaults)
	}

	// Non-empty group delete maps ErrGroupNotEmpty -> action.ErrGroupNotEmpty.
	m.SetPermissionGroups(fakeGroups{empty: false})
	if _, err := m.WriteActionGroup(ctx, action.GroupChange{
		Operation:     "delete",
		Word:          "admin:system:members",
		ExpectedNames: map[string]string{"zh-CN": "成员", "en-US": "Members"},
	}); !errors.Is(err, action.ErrGroupNotEmpty) {
		t.Fatalf("expected action.ErrGroupNotEmpty, got %v", err)
	}

	// Delete group succeeds and clears group_defaults.
	m.SetPermissionGroups(fakeGroups{empty: true})
	if ok, err := m.WriteActionGroup(ctx, action.GroupChange{
		Operation:     "delete",
		Word:          "admin:system:members",
		ExpectedNames: map[string]string{"zh-CN": "成员", "en-US": "Members"},
	}); err != nil || !ok {
		t.Fatalf("WriteActionGroup delete = (%v, %v)", ok, err)
	}
	snap, err = m.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(snap.Value.GroupOrder, []string{"admin:system:audit"}) || len(snap.Value.GroupDefaults) != 0 {
		t.Fatalf("state after delete = order %v defaults %v", snap.Value.GroupOrder, snap.Value.GroupDefaults)
	}

	m.RefreshActionGroups(ctx)

	// Missing metadata returns action.ErrGroupConflict.
	dbtest.Exec(t, store, `DELETE FROM t_system_metadata WHERE id = 1`)
	if _, err := m.WriteActionGroup(ctx, action.GroupChange{
		Operation: "create",
		Word:      "admin:system:x",
		Names:     map[string]string{"zh-CN": "X"},
	}); !errors.Is(err, action.ErrGroupConflict) {
		t.Fatalf("missing metadata err = %v, want ErrGroupConflict", err)
	}
}
