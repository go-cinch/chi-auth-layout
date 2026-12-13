package metadata

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
	"{{ .Computed.module_name_final }}/internal/modules/action"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

const testUpdatedAt int64 = 1760000000000

const testRCJSON = `{"resources":{"admin:system":{"kind":"directory","sort":0},"admin:system:user":{"kind":"resource","parent":"admin:system","sort":0,"entries":{"admin:menu:system:user":{"path":"/system/user"}},"operations":{"read":{"entry_keys":["admin:menu:system:user"],"button_keys":["admin:system:user:query"]}}}},"buttons":{"admin:system:user:query":{"btn":["admin:btn:system:user:query"],"http":[{"method":"GET","path":"/user"}],"grpc":[]}}}`

const testZhMsg = `{"backend":{"METADATA_INVALID":"参数无效"},"frontend":{"groups":{"admin:system:user":"用户"},"resources":{"admin:system:user":"用户管理"},"scopes":{"admin":"管理后台","h5":"移动网页"}}}`
const testEnMsg = `{"backend":{"METADATA_INVALID":"invalid metadata"},"frontend":{"groups":{"admin:system:user":"Users"},"resources":{"admin:system:user":"User Management"},"scopes":{"admin":"Admin","h5":"Mobile H5"}}}`

func seedMinimalMetadata(t *testing.T, store *db.Store) {
	t.Helper()
	dbtest.Exec(t, store, `TRUNCATE TABLE t_action, t_system_metadata, t_system_scope, t_system_locale RESTART IDENTITY CASCADE`)
	dbtest.Exec(t, store,
		`INSERT INTO t_system_locale (sort, enabled, tag, name, messages) VALUES (0, TRUE, 'zh-CN', '简体中文', $1::jsonb), (1, TRUE, 'en-US', 'English', $2::jsonb)`,
		testZhMsg, testEnMsg,
	)
	dbtest.Exec(t, store,
		`INSERT INTO t_system_scope (sort, enabled, scope_key) VALUES (0, TRUE, 'admin'), (1, TRUE, 'h5')`,
	)
	dbtest.Exec(t, store,
		`INSERT INTO t_system_metadata (id, schema_version, default_locale, operations, group_order, group_defaults, resource_catalog, metadata)
		 VALUES (1, 2, 'zh-CN', ARRAY['read','create','update','delete']::text[], ARRAY['admin:system:user']::text[], '{}'::jsonb, $1::jsonb, '{}'::jsonb)`,
		testRCJSON,
	)
}

func openMinimalModule(t *testing.T) (*Module, *db.Store, *localization.Module) {
	t.Helper()
	store := dbtest.Open(t)
	seedMinimalMetadata(t, store)
	loc := localization.New()
	m, err := New(store, loc)
	if err != nil {
		t.Fatal(err)
	}
	m.SetPermissionAdministration(fakeAdminPolicy{allow: true})
	m.SetPermissionGroups(fakeGroups{empty: true})
	m.SetResourcePermissions(fakeResources{valid: true})
	return m, store, loc
}

type fakeAdminPolicy struct {
	allow bool
}

func (f fakeAdminPolicy) RequireAllPermissions(context.Context) error {
	if f.allow {
		return nil
	}
	return authn.ErrPermissionAdministrationRequired
}

func (f fakeAdminPolicy) LockPermissionMutation(context.Context) error { return nil }

type fakeGroups struct{ empty bool }

func (f fakeGroups) ReconcilePermissionGroups(context.Context, map[string]string, []string) (bool, error) {
	return f.empty, nil
}

type fakeResources struct{ valid bool }

func (f fakeResources) ReconcileResourcePermissions(context.Context, json.RawMessage, json.RawMessage, map[string]string, map[string]string) (bool, error) {
	return f.valid, nil
}

func TestNewValidationAndTranslator(t *testing.T) {
	t.Parallel()
	if _, err := New(nil, nil); err == nil {
		t.Fatal("expected error for nil store")
	}
	var nilModule *Module
	if nilModule.Translator() != nil {
		t.Fatal("nil module translator must be nil")
	}
	if err := nilModule.RefreshCoreCatalogIfStale(t.Context()); err != nil {
		t.Fatalf("nil module RefreshCoreCatalogIfStale = %v", err)
	}
	loc := localization.New()
	m, err := New(&db.Store{}, loc)
	if err != nil {
		t.Fatal(err)
	}
	if m.Translator() == nil {
		t.Fatal("expected non-nil translator")
	}
}

func TestLoadAndRefreshLocalizationLifecycle(t *testing.T) {
	t.Parallel()
	m, store, loc := openMinimalModule(t)
	ctx := t.Context()

	if err := m.LoadLocalization(ctx); err != nil {
		t.Fatalf("LoadLocalization failed: %v", err)
	}
	if loc.DefaultLocale() != "zh-CN" {
		t.Fatalf("default locale = %q, want zh-CN", loc.DefaultLocale())
	}
	if m.coreRevision.Load() != 1 {
		t.Fatalf("coreRevision = %d, want 1", m.coreRevision.Load())
	}

	// Fast path: revisions unchanged.
	if err := m.RefreshLocalization(ctx); err != nil {
		t.Fatalf("fast-path RefreshLocalization failed: %v", err)
	}
	if err := m.RefreshCoreCatalogIfStale(ctx); err != nil {
		t.Fatalf("matching RefreshCoreCatalogIfStale failed: %v", err)
	}

	// Bump core revision without changing combined content -> reloads and keeps same raw bytes.
	dbtest.Exec(t, store, `UPDATE t_system_metadata SET revision = revision + 1 WHERE id = 1`)
	if err := m.RefreshCoreCatalogIfStale(ctx); err != nil {
		t.Fatalf("stale RefreshCoreCatalogIfStale failed: %v", err)
	}
	if m.coreRevision.Load() != 2 {
		t.Fatalf("coreRevision after bump = %d, want 2", m.coreRevision.Load())
	}

	// Disable h5 scope in DB -> RefreshLocalization reloads updated enabled scopes.
	dbtest.Exec(t, store, `UPDATE t_system_scope SET enabled = FALSE, revision = revision + 1 WHERE scope_key = 'h5'`)
	if err := m.RefreshLocalization(ctx); err != nil {
		t.Fatalf("reload RefreshLocalization failed: %v", err)
	}
	if enabled := loc.Current().EnabledScopes(); len(enabled) != 1 || enabled[0] != "admin" {
		t.Fatalf("enabled scopes after refresh = %v, want [admin]", enabled)
	}

	// Deleting t_system_metadata resets localizer through RefreshCoreCatalogIfStale and LoadLocalization.
	dbtest.Exec(t, store, `DELETE FROM t_system_metadata WHERE id = 1`)
	if err := m.RefreshCoreCatalogIfStale(ctx); err != nil {
		t.Fatalf("missing row RefreshCoreCatalogIfStale failed: %v", err)
	}
	if m.coreRevision.Load() != 0 {
		t.Fatalf("coreRevision after delete = %d, want 0", m.coreRevision.Load())
	}
	if err := m.RefreshCoreCatalogIfStale(ctx); err != nil {
		t.Fatalf("already-reset RefreshCoreCatalogIfStale failed: %v", err)
	}
	if err := m.LoadLocalization(ctx); err != nil {
		t.Fatalf("LoadLocalization on missing row failed: %v", err)
	}

	// Canceled context when localization gate is busy.
	m.localizationGate <- struct{}{}
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err := m.RefreshLocalization(canceledCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	<-m.localizationGate

	// DB error surfaces from RefreshCoreCatalogIfStale and RefreshLocalization.
	rawStore := dbtest.OpenRaw(t)
	rawMod, err := New(rawStore, localization.New())
	if err != nil {
		t.Fatal(err)
	}
	if err := rawMod.RefreshCoreCatalogIfStale(ctx); err == nil {
		t.Fatal("expected error from RefreshCoreCatalogIfStale on empty schema")
	}
	if err := rawMod.LoadLocalization(ctx); err == nil {
		t.Fatal("expected error from LoadLocalization on empty schema")
	}
}

func TestGetAndPublishDeltaPatchAndValidation(t *testing.T) {
	t.Parallel()
	m, store, loc := openMinimalModule(t)
	ctx := t.Context()

	if err := m.LoadLocalization(ctx); err != nil {
		t.Fatal(err)
	}

	// Missing expected revision rejected early.
	if _, err := m.Publish(ctx, PublishInput{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for missing revision, got %v", err)
	}

	// Get snapshot.
	snap, err := m.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Revisions.Core != 1 || len(snap.Value.Scopes) != 2 || len(snap.Value.Locales) != 2 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}

	// Version conflict returns ErrVersionConflict.
	wrongRevs := Revisions{Core: 99, Scopes: map[string]int32{"admin": 1, "h5": 1}, Locales: map[string]int32{"zh-CN": 1, "en-US": 1}}
	if _, err := m.Publish(ctx, PublishInput{ExpectedRevisions: &wrongRevs}); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("expected ErrVersionConflict, got %v", err)
	}

	// Disabling all scopes is rejected with ErrInvalid.
	allDisabled := []localization.Scope{
		{Key: "admin", Enabled: false},
		{Key: "h5", Enabled: false},
	}
	if _, err := m.Publish(ctx, PublishInput{ExpectedRevisions: &snap.Revisions, Scopes: &allDisabled}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid when disabling all scopes, got %v", err)
	}

	// Duplicate menu path in same scope is rejected with ErrInvalid.
	if _, err := m.Publish(ctx, PublishInput{
		ExpectedRevisions: &snap.Revisions,
		ResourceCatalogPatch: &ResourceCatalogPatch{
			Resources: map[string]json.RawMessage{
				"admin:system:role": json.RawMessage(`{"kind":"resource","parent":"admin:system","sort":1,"entries":{"admin:menu:system:role":{"path":"/system/user"}},"operations":{"read":{"entry_keys":["admin:menu:system:role"],"button_keys":[]}}}`),
			},
		},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for duplicate menu path, got %v", err)
	}

	// NUL byte in metadata is rejected with ErrInvalid.
	if _, err := m.Publish(ctx, PublishInput{
		ExpectedRevisions: &snap.Revisions,
		MetadataPatch:     json.RawMessage(`{"note":"bad\u0000text"}`),
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for NUL metadata, got %v", err)
	}

	// Valid publish: disable h5 scope + patch one zh-CN message + add one button node + patch metadata.
	scopesUpdate := []localization.Scope{
		{Key: "admin", Enabled: true},
		{Key: "h5", Enabled: false},
	}
	updated, err := m.Publish(ctx, PublishInput{
		ExpectedRevisions: &snap.Revisions,
		Scopes:            &scopesUpdate,
		ResourceCatalogPatch: &ResourceCatalogPatch{
			Buttons: map[string]json.RawMessage{
				"admin:system:user:query": json.RawMessage(`{"btn":["admin:btn:system:user:query","admin:btn:system:user:refresh"],"http":[{"method":"GET","path":"/user"}],"grpc":[]}`),
			},
		},
		MessagesPatch: map[string]json.RawMessage{
			"zh-CN": json.RawMessage(`{"backend":{"METADATA_INVALID":"系统元数据无效"}}`),
		},
		MetadataPatch: json.RawMessage(`{"custom":"v1"}`),
	})
	if err != nil {
		t.Fatalf("Publish failed: %v", err)
	}
	if updated.Value.Scopes[1].Enabled {
		t.Fatal("expected h5 scope disabled in updated snapshot")
	}
	if updated.Revisions.Core != 2 || updated.Revisions.Scopes["admin"] != 1 || updated.Revisions.Scopes["h5"] != 2 || updated.Revisions.Locales["zh-CN"] != 2 || updated.Revisions.Locales["en-US"] != 1 {
		t.Fatalf("unexpected delta revisions: %+v", updated.Revisions)
	}
	// Post-write refresh updates in-memory localizer.
	if enabled := loc.Current().EnabledScopes(); len(enabled) != 1 || enabled[0] != "admin" {
		t.Fatalf("localizer enabled scopes = %v, want [admin]", enabled)
	}

	// Toggle en-US enabled without changing messages, and set group_defaults without touching resource_catalog.
	tr := true
	nextLocales := []localization.Language{
		{Tag: "zh-CN", Name: "简体中文", Enabled: true},
		{Tag: "en-US", Name: "English", Enabled: false},
	}
	updated2, err := m.Publish(ctx, PublishInput{
		ExpectedRevisions:  &updated.Revisions,
		Locales:            &nextLocales,
		GroupDefaultsPatch: map[string]*bool{"admin:system:user": &tr},
	})
	if err != nil {
		t.Fatalf("second Publish failed: %v", err)
	}
	if updated2.Revisions.Core != 3 || updated2.Revisions.Locales["en-US"] != 2 || updated2.Revisions.Locales["zh-CN"] != 2 {
		t.Fatalf("unexpected revisions after toggle: %+v", updated2.Revisions)
	}
	if !updated2.Value.GroupDefaults["admin:system:user"] {
		t.Fatalf("expected admin:system:user in group_defaults: %+v", updated2.Value.GroupDefaults)
	}

	// Enabling group_defaults on a group containing a wildcard action is rejected by guardPublish.
	dbtest.Exec(t, store, `INSERT INTO t_action (action_group, code, word, config) VALUES ('admin:system:wild', 'WILD0001', 'admin:manage:system:wild', '{"bindings":[{"operation":"*","feature_keys":[],"resource_key":"admin:system:wild"}],"permission_scope":"*"}'::jsonb)`)
	if _, err := m.Publish(ctx, PublishInput{
		ExpectedRevisions: &updated2.Revisions,
		MessagesPatch: map[string]json.RawMessage{
			"zh-CN": json.RawMessage(`{"frontend":{"groups":{"admin:system:wild":"通配组"}}}`),
			"en-US": json.RawMessage(`{"frontend":{"groups":{"admin:system:wild":"Wild"}}}`),
		},
		GroupDefaultsPatch: map[string]*bool{"admin:system:wild": &tr},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for wildcard default group, got %v", err)
	}

	// Publish guard mapping action.ErrInvalid -> ErrInvalid.
	m.SetPermissionAdministration(fakePublishGuardPolicy{
		fakeAdminPolicy: fakeAdminPolicy{allow: true},
		publishErr:      action.ErrInvalid,
	})
	if _, err := m.Publish(ctx, PublishInput{ExpectedRevisions: &updated2.Revisions}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid from publish guard, got %v", err)
	}
}

func TestPersistDeltaInsertDeleteAndReferencedScopeFK(t *testing.T) {
	t.Parallel()
	m, store, _ := openMinimalModule(t)
	ctx := t.Context()

	snap, err := m.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Insert ja-JP locale + delete en-US locale, insert mini scope + delete unreferenced h5 scope.
	nextLocales := []localization.Language{
		{Tag: "zh-CN", Name: "简体中文", Enabled: true},
		{Tag: "ja-JP", Name: "日本語", Enabled: true},
	}
	nextScopes := []localization.Scope{
		{Key: "admin", Enabled: true},
		{Key: "mini", Enabled: true},
	}
	updated, err := m.Publish(ctx, PublishInput{
		ExpectedRevisions: &snap.Revisions,
		Locales:           &nextLocales,
		Scopes:            &nextScopes,
		MessagesPatch: map[string]json.RawMessage{
			"ja-JP": json.RawMessage(`{"backend":{},"frontend":{"groups":{"admin:system:user":"ユーザー"},"resources":{"admin:system:user":"ユーザー管理"},"scopes":{"admin":"管理","mini":"ミニ"}}}`),
		},
	})
	if err != nil {
		t.Fatalf("Publish insert/delete failed: %v", err)
	}
	if _, ok := updated.Revisions.Locales["ja-JP"]; !ok {
		t.Fatalf("expected ja-JP in locales: %+v", updated.Revisions.Locales)
	}
	if _, ok := updated.Revisions.Locales["en-US"]; ok {
		t.Fatalf("expected en-US deleted: %+v", updated.Revisions.Locales)
	}
	if _, ok := updated.Revisions.Scopes["mini"]; !ok {
		t.Fatalf("expected mini in scopes: %+v", updated.Revisions.Scopes)
	}
	if _, ok := updated.Revisions.Scopes["h5"]; ok {
		t.Fatalf("expected h5 deleted: %+v", updated.Revisions.Scopes)
	}

	// Deleting a scope referenced by t_action triggers real FK violation 23503 -> ErrInvalid.
	dbtest.Exec(t, store, `INSERT INTO t_action (action_group, code, word, config) VALUES ('mini:system:user', 'MINI0001', 'mini:read:system:user', '{"bindings":[{"operation":"read","feature_keys":[],"resource_key":"mini:system:user"}]}'::jsonb)`)
	onlyAdmin := []localization.Scope{
		{Key: "admin", Enabled: true},
	}
	if _, err := m.Publish(ctx, PublishInput{
		ExpectedRevisions: &updated.Revisions,
		Scopes:            &onlyAdmin,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid on referenced scope deletion, got %v", err)
	}
}
