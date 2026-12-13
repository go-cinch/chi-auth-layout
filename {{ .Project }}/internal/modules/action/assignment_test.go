package action

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

type assignmentCatalog struct {
	value localization.Catalog
	err   error
}

func (c assignmentCatalog) ActionCatalog(context.Context) (localization.Catalog, error) {
	return c.value, c.err
}

func assignmentFixture() localization.Catalog {
	c := actionCatalogFixture()
	c.Messages["en-US"] = localization.Messages{Frontend: map[string]any{"groups": map[string]any{"admin:system:user": "Users"}}}
	return c
}

func TestResolveAssignmentReusesOnlyExactGrant(t *testing.T) {
	t.Parallel()
	for _, existing := range []bool{true, false} {
		t.Run(map[bool]string{true: "reuse exact", false: "reject broader grant"}[existing], func(t *testing.T) {
			m, store := newTestModule(t)
			clearActions(t, store)
			m.definitions = assignmentCatalog{value: assignmentFixture()}
			binding := ResourceBinding{ResourceKey: "admin:system:user", Operation: "read", FeatureKeys: []string{"admin:system:user:query"}}
			candidate := binding
			if !existing {
				candidate.FeatureKeys = append(candidate.FeatureKeys, "admin:system:user:detail")
			}
			bindings := []ResourceBinding{candidate}
			raw, err := marshalStoredConfig(Config{Bindings: &bindings})
			if err != nil {
				t.Fatal(err)
			}
			insertActionRow(t, store, "ABCDEFGH", "admin:system:user", "admin:read:system:user", string(raw))

			var codes []string
			err = m.store.Tx(t.Context(), func(ctx context.Context) error {
				var err error
				codes, err = ResolveAssignment(ctx, m, "user", "create", []ResourceBinding{binding})
				return err
			})
			if err != nil || len(codes) != 1 {
				t.Fatal(codes, err)
			}
			if existing && codes[0] != "ABCDEFGH" || !existing && codes[0] == "ABCDEFGH" {
				t.Fatal("grant selection broadened", codes)
			}
			if !existing {
				var storedRaw []byte
				if err := store.DB.QueryRow(t.Context(), `SELECT config FROM t_action WHERE code = $1`, codes[0]).Scan(&storedRaw); err != nil {
					t.Fatal(err)
				}
				var stored Config
				if err := json.Unmarshal(storedRaw, &stored); err != nil || stored.Bindings == nil || !reflect.DeepEqual(*stored.Bindings, []ResourceBinding{binding}) || stored.UI != nil || stored.Endpoints != nil {
					t.Fatalf("unexpected stored config: %s", storedRaw)
				}
			}
		})
	}
}

func TestAssignmentValidationAndFailures(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearActions(t, store)
	ctx := t.Context()
	catalog := assignmentFixture()
	m.definitions = assignmentCatalog{value: catalog}

	if _, err := ResolveAssignment(ctx, struct{}{}, "user", "create", nil); err == nil {
		t.Fatal("missing resolver")
	}
	for _, pair := range [][2]string{ {"other", "create"}, {"user", "delete"}} {
		if _, err := m.ResolveAssignment(ctx, pair[0], pair[1], nil); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}

	valid := ResourceBinding{ResourceKey: "admin:system:user", Operation: "read", FeatureKeys: []string{"admin:system:user:query"}}
	for _, bindings := range [][]ResourceBinding{
		{valid, valid},
		{ {ResourceKey: "missing", Operation: "read", FeatureKeys: []string{}}},
		{ {ResourceKey: valid.ResourceKey, Operation: "read", FeatureKeys: []string{"foreign"}}},
	} {
		err := m.store.Tx(ctx, func(tx context.Context) error {
			_, err := m.ResolveAssignment(tx, "role", "update", bindings)
			return err
		})
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("bindings %+v = %v, want ErrInvalid", bindings, err)
		}
	}

	// Nil definitions catalog and catalog load failure.
	m.definitions = nil
	if err := m.store.Tx(ctx, func(tx context.Context) error {
		_, err := m.ResolveAssignment(tx, "user", "create", nil)
		return err
	}); err == nil {
		t.Fatal("missing catalog")
	}
	catalogErr := errors.New("catalog unavailable")
	m.definitions = assignmentCatalog{err: catalogErr}
	if err := m.store.Tx(ctx, func(tx context.Context) error {
		_, err := m.ResolveAssignment(tx, "user", "create", nil)
		return err
	}); !errors.Is(err, catalogErr) {
		t.Fatalf("catalog failure = %v", err)
	}

	// Empty bindings succeeds; nil FeatureKeys rejected; policy denial rejected.
	m.definitions = assignmentCatalog{value: catalog}
	if err := m.store.Tx(ctx, func(tx context.Context) error {
		values, err := m.ResolveAssignment(tx, "user", "create", []ResourceBinding{})
		if err != nil || len(values) != 0 {
			t.Fatalf("empty bindings: %v %v", values, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	invalid := valid
	invalid.FeatureKeys = nil
	if err := m.store.Tx(ctx, func(tx context.Context) error {
		_, err := m.ResolveAssignment(tx, "user", "create", []ResourceBinding{invalid})
		return err
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("implicit all accepted: %v", err)
	}

	m.SetPermissionAdministration(actionPolicy{allowed: true})
	if err := m.store.Tx(ctx, func(tx context.Context) error {
		_, err := m.ResolveAssignment(tx, "user", "create", []ResourceBinding{valid})
		return err
	}); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("policy without assignment interface = %v", err)
	}

	// Empty schema causes candidate query failure.
	rawModule := newRawTestModule(t)
	rawModule.definitions = assignmentCatalog{value: catalog}
	if err := rawModule.store.Tx(ctx, func(tx context.Context) error {
		_, err := rawModule.ResolveAssignment(tx, "user", "create", []ResourceBinding{valid})
		return err
	}); err == nil {
		t.Fatal("expected candidate query failure on empty schema")
	}
}
