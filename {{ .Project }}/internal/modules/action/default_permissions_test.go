package action

import (
	"context"
	"reflect"
	"testing"

	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestDefaultUserCodesJoinTransactionAndDeduplicate(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearActions(t, store)

	// Enable default permissions for admin:demo:record and h5:demo:record, and disable admin:system:user.
	// Keep h5 disabled in t_system_scope so only enabled scopes supply creation-time defaults.
	dbtest.Exec(t, store, `UPDATE t_system_scope SET enabled = (scope_key = 'admin')`)
	dbtest.Exec(t, store, `UPDATE t_system_metadata SET group_defaults = '{"admin:demo:record":true,"h5:demo:record":true,"admin:system:user":false}'::jsonb WHERE id = 1`)
	insertActionRow(t, store, "ABCDEFGH", "admin:demo:record", "admin:read:demo:first", `{"bindings":[]}`)
	insertActionRow(t, store, "QWERTYUI", "admin:demo:record", "admin:read:demo:second", `{"bindings":[]}`)
	// Action in an enabled default group of a disabled scope must not be auto-assigned.
	insertActionRow(t, store, "H5DISABL", "h5:demo:record", "h5:read:demo:first", `{"bindings":[]}`)
	// Wildcard action in an enabled default group must never be auto-assigned.
	insertActionRow(t, store, "WILD0001", "admin:demo:record", "admin:all:demo:wild", `{"permission_scope":"*","bindings":[]}`)
	// Action in a disabled group is not auto-assigned.
	insertActionRow(t, store, "DISABLED", "admin:system:user", "admin:read:system:disabled", `{"bindings":[]}`)

	err := m.store.Tx(t.Context(), func(ctx context.Context) error {
		values, err := m.DefaultUserCodes(ctx, []string{"ABCDEFGH"})
		if err == nil && !reflect.DeepEqual(values, []string{"ABCDEFGH", "QWERTYUI"}) {
			t.Fatalf("default user codes = %v, want [ABCDEFGH QWERTYUI]", values)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	// Enabling the h5 scope activates its enabled default group for future account creations.
	dbtest.Exec(t, store, `UPDATE t_system_scope SET enabled = TRUE WHERE scope_key = 'h5'`)
	err = m.store.Tx(t.Context(), func(ctx context.Context) error {
		values, err := m.DefaultUserCodes(ctx, []string{"ABCDEFGH"})
		if err == nil && !reflect.DeepEqual(values, []string{"ABCDEFGH", "QWERTYUI", "H5DISABL"}) {
			t.Fatalf("default user codes with h5 enabled = %v, want [ABCDEFGH QWERTYUI H5DISABL]", values)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDefaultUserCodesPropagateDatabaseError(t *testing.T) {
	t.Parallel()
	rawModule := newRawTestModule(t)
	if _, err := rawModule.DefaultUserCodes(t.Context(), nil); err == nil {
		t.Fatal("expected error on empty schema")
	}
}
