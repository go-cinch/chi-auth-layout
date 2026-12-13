package tests

import (
	"errors"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/i18n"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/modules/action"
	"{{ .Computed.module_name_final }}/internal/modules/auth"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
	"{{ .Computed.module_name_final }}/internal/modules/metadata"
)

func TestActionGroupControlsPostgres(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	catalog := testLocalization(t, store)
	limits, _ := pagination.New(100, 100)
	groups := action.New(store, limits, catalog)
	metaModule, err := metadata.New(store, catalog)
	if err != nil {
		t.Fatal(err)
	}
	if err := metaModule.LoadLocalization(t.Context()); err != nil {
		t.Fatal(err)
	}
	groups.SetGroupStorage(metaModule)
	metaModule.SetPermissionGroups(groups)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := store.DB.Exec(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO t_action(code,word,action_group,config) VALUES('GRPCTRL1','admin:update:test:groups','admin:system:action','{"bindings":[]}')`)
	exec("UPDATE t_user SET role_id=NULL WHERE id=2")
	exec("DELETE FROM t_user_action_relation WHERE user_id=2")
	exec("INSERT INTO t_user_action_relation (user_id, action_id) SELECT 2, id FROM t_action WHERE code='GRPCTRL1'")
	exec("DELETE FROM t_user_user_group_relation WHERE user_id=2")
	grant := func(operation, feature string) {
		t.Helper()
		exec(`UPDATE t_action SET config=jsonb_build_object('bindings',jsonb_build_array(jsonb_build_object('resource_key','admin:system:action','operation',$1::text,'feature_keys',jsonb_build_array($2::text)))) WHERE code='GRPCTRL1'`, operation, "admin:system:action:"+feature)
	}
	manager, err := authn.New("test", strings.Repeat("a", 32), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	identity := authn.Identity{Methods: authn.Methods{Primary: authn.Password}}
	if err := store.DB.QueryRow(t.Context(), "SELECT u.id,u.username,u.code,s.credential_version FROM t_user AS u JOIN t_user_security AS s ON s.user_id=u.id WHERE u.id=2").Scan(&identity.UserID, &identity.Username, &identity.Code, &identity.CredentialVersion); err != nil {
		t.Fatal(err)
	}
	token, _, err := manager.Issue(identity)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/info", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req, err = manager.AuthenticateRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	ctx := req.Context()
	policy := auth.New(store, manager, nil, nil, nil, nil, nil, catalog, nil, &auth.Verification{})
	groups.SetPermissionAdministration(policy)
	initial, err := metaModule.ActionCatalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for control, op := range map[string]string{"create-group": "create", "edit-group": "update", "reorder-groups": "update", "delete-group": "delete"} {
		key := "admin:system:action:" + control
		feature := initial.ResourceCatalog.Buttons[key]
		path := "/action/group"
		if control == "reorder-groups" {
			path += "/order"
		}
		if len(feature.HTTP) != 1 || feature.HTTP[0] != (localization.HTTPPath{Method: "PATCH", Path: path}) ||
			!slices.Contains(feature.Btn, "admin:btn:system:action:"+control) ||
			!slices.Contains(initial.ResourceCatalog.Resources["admin:system:action"].Operations[op].ButtonKeys, key) {
			t.Fatalf("incorrect %s mapping: %+v", control, feature)
		}
	}
	old := "admin:test:groups"
	next := "admin:test:renamed"
	names := map[string]string{"en-US": "Group", "zh-CN": "分组"}
	create := action.GroupChange{Operation: "create", Word: old, Names: names}
	grant("create", "create-group")
	for _, path := range []string{"/dictionary/3", "/metadata", "/action/group/order"} {
		if ok, err := policy.AuthorizeHTTP(ctx, "PATCH", path); err != nil || ok {
			t.Fatalf("create-group unexpectedly grants %s: %t %v", path, ok, err)
		}
	}
	if err := groups.UpdateGroup(ctx, create); err != nil {
		t.Fatal(err)
	}
	listed, err := groups.ListGroups(ctx, old)
	if err != nil || !reflect.DeepEqual(listed.Items, []string{old}) {
		t.Fatalf("empty group missing from ListGroups by key: %+v %v", listed, err)
	}
	listed, err = groups.ListGroups(i18n.WithLocale(ctx, "zh-CN"), "分组")
	if err != nil || !slices.Contains(listed.Items, old) {
		t.Fatalf("empty group missing from localized ListGroups: %+v %v", listed, err)
	}
	if err := groups.UpdateGroup(ctx, create); !errors.Is(err, action.ErrGroupConflict) {
		t.Fatalf("duplicate: %v", err)
	}
	change := action.GroupChange{Operation: "update", Word: next, OriginalWord: old, ExpectedNames: names}
	if err := groups.UpdateGroup(ctx, change); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("create grant edited a group: %v", err)
	}
	order := action.GroupOrder{ExpectedOrder: append(slices.Clone(initial.GroupOrder), old), Order: append([]string{old}, initial.GroupOrder...)}
	if err := groups.ReorderGroups(ctx, order); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("create grant reordered: %v", err)
	}
	grant("update", "reorder-groups")
	if err := groups.ReorderGroups(ctx, order); err != nil {
		t.Fatal(err)
	}
	listed, err = groups.ListGroups(ctx, "")
	if err != nil || len(listed.Items) == 0 || listed.Items[0] != old {
		t.Fatalf("reordered empty group not first in ListGroups: %+v %v", listed, err)
	}
	if err := groups.ReorderGroups(ctx, order); !errors.Is(err, action.ErrGroupConflict) {
		t.Fatalf("stale reorder: %v", err)
	}
	grant("update", "edit-group")
	stale := change
	stale.ExpectedNames = map[string]string{"zh-CN": "old", "en-US": "stale"}
	if err := groups.UpdateGroup(ctx, stale); !errors.Is(err, action.ErrGroupConflict) {
		t.Fatalf("stale edit: %v", err)
	}
	exec("UPDATE t_action SET action_group=$1 WHERE code='GRPCTRL1'", old)
	if err := groups.UpdateGroup(ctx, change); err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := store.DB.QueryRow(ctx, "SELECT action_group FROM t_action WHERE code='GRPCTRL1'").Scan(&stored); err != nil || stored != next {
		t.Fatalf("rename: %s %v", stored, err)
	}
	change = action.GroupChange{Operation: "delete", Word: next, ExpectedNames: names}
	if err := groups.UpdateGroup(ctx, change); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("edit grant deleted a group: %v", err)
	}
	grant("delete", "delete-group")
	if err := groups.UpdateGroup(ctx, change); !errors.Is(err, action.ErrGroupNotEmpty) {
		t.Fatalf("occupied: %v", err)
	}
	exec("UPDATE t_action SET action_group='admin:system:action' WHERE code='GRPCTRL1'")
	if err := groups.UpdateGroup(ctx, change); err != nil {
		t.Fatal(err)
	}
	listed, err = groups.ListGroups(ctx, next)
	if err != nil || len(listed.Items) != 0 {
		t.Fatalf("deleted group still listed: %+v %v", listed, err)
	}
	final, err := metaModule.ActionCatalog(ctx)
	if err != nil || !reflect.DeepEqual(final, initial) {
		t.Fatalf("final group state: %v", err)
	}
}
