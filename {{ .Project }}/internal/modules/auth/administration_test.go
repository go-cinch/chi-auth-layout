package auth

import (
	"encoding/json"
	"errors"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
	"{{ .Computed.module_name_final }}/internal/modules/action"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

func TestPermissionAdministrationUsesConfiguredResources(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	installAuthCatalog(t, m.catalogSource.(*localization.Module))
	ctx := authenticatedContext(t, manager, m.sessions)

	for _, test := range []struct {
		name, code, word, config, method, path string
		all, allowed                           bool
	}{
		{"word alone grants nothing", "TSTA0001", "admin:grant:system:permission-admin", `{"bindings":[]}`, "PATCH", "/user/3", false, false},
		{"explicit user update", "TSTA0002", "admin:read:arbitrary:name", `{"bindings":[{"resource_key":"admin:system:user","operation":"update"}]}`, "PATCH", "/user/3", false, true},
		{"update does not grant create", "TSTA0002", "admin:read:arbitrary:name", `{"bindings":[{"resource_key":"admin:system:user","operation":"update"}]}`, "POST", "/user", false, false},
		{"wildcard has no named identity", "TSTA0002", "admin:read:arbitrary:name", `{"bindings":[{"resource_key":"admin:system:scope","operation":"*"}]}`, "DELETE", "/anything/3", false, true},
		{"wildcard authorizes administration", "TSTA0002", "admin:read:arbitrary:name", `{"bindings":[{"resource_key":"admin:system:scope","operation":"*"}]}`, "", "", true, true},
		{"ordinary endpoint is not wildcard", "TSTA0003", "admin:all:system:all", `{"bindings":[{"resource_key":"admin:system:user","operation":"update"}]}`, "", "", true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			clearUserPermissions(t, store, 3)
			grantCustomAction(t, store, 3, test.code, test.word, test.config)
			var err error
			if test.all {
				err = m.RequireAllPermissions(ctx)
			} else {
				err = m.RequirePermissionEndpoint(ctx, test.method, test.path)
			}
			if (err == nil) != test.allowed {
				t.Fatalf("allowed=%v err=%v", test.allowed, err)
			}
		})
	}
	if !errors.Is(m.RequireAllPermissions(t.Context()), authn.ErrPermissionAdministrationRequired) {
		t.Fatal("missing identity accepted")
	}
}

func TestPermissionManagementOperationsFollowSelectedBindings(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	ctx := authenticatedContext(t, manager, m.sessions)
	baseLocalizer := m.catalogSource.(*localization.Module)

	for _, test := range []struct {
		name, config, target, operation, featureMethod, featurePath string
		allowed                                                     bool
	}{
		{name: "selected update", config: userEditPermissionConfig, target: "user", operation: "update", allowed: true},
		{name: "foreign resource", config: userEditPermissionConfig, target: "role", operation: "update"},
		{name: "foreign operation", config: userEditPermissionConfig, target: "user", operation: "create"},
		{name: "empty features", config: `{"bindings":[{"resource_key":"admin:system:user","operation":"update","feature_keys":[]}]}`, target: "user", operation: "update"},
		{name: "menu only", config: `{"bindings":[{"resource_key":"admin:system:user","operation":"read","feature_keys":[]}]}`, target: "user", operation: "read"},
		{name: "wrong owning operation", config: userReadPermissionConfig, target: "user", operation: "update", featureMethod: "PATCH", featurePath: "/user/{id}"},
		{name: "parameter name normalization", config: userEditPermissionConfig, target: "user", operation: "update", featureMethod: "PATCH", featurePath: "/user/{user_id}", allowed: true},
		{name: "static subroute is not collection", config: userReadPermissionConfig, target: "user", operation: "read", featureMethod: "GET", featurePath: "/user/summary"},
		{name: "scoped wildcard", config: `{"bindings":[{"resource_key":"admin:system:scope","operation":"*","feature_keys":[]}]}`, target: "role", operation: "delete", allowed: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			installAuthCatalog(t, baseLocalizer)
			m.catalogSource = baseLocalizer
			if test.featureMethod != "" {
				catalog := baseLocalizer.Current()
				key := "admin:system:user:edit"
				if test.config == userReadPermissionConfig {
					key = "admin:system:user:query"
				}
				feature := catalog.ResourceCatalog.Buttons[key]
				feature.HTTP = []localization.HTTPPath{ {Method: test.featureMethod, Path: test.featurePath}}
				catalog.ResourceCatalog.Buttons[key] = feature
				raw, err := json.Marshal(catalog)
				if err != nil {
					t.Fatal(err)
				}
				localizer := localization.New()
				if err := localizer.Install(raw); err != nil {
					t.Fatal(err)
				}
				m.catalogSource = localizer
			}
			clearUserPermissions(t, store, 3)
			grantCustomAction(t, store, 3, "TSTA0010", "admin:read:any:identity", test.config)
			err := m.RequirePermissionOperation(ctx, test.target, test.operation)
			if (err == nil) != test.allowed {
				t.Fatal(test.name, err)
			}
			if !test.allowed && !errors.Is(err, authn.ErrPermissionGrantRequired) {
				t.Fatal(err)
			}
		})
	}
}

func TestPermissionOperationRejectsUnknownSubjects(t *testing.T) {
	t.Parallel()
	m, _, _ := newAuthTestModule(t)
	for _, pair := range [][2]string{ {"unknown", "read"}, {"user", "unknown"}} {
		if err := m.RequirePermissionOperation(t.Context(), pair[0], pair[1]); !errors.Is(err, authn.ErrPermissionGrantRequired) {
			t.Fatal(err)
		}
	}
	if err := m.RequirePermissionOperation(t.Context(), "user", "read"); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatal(err)
	}
}

func installExtendedSecurityCatalog(t *testing.T, localizer *localization.Module) {
	t.Helper()
	c := localizer.Current()
	c.Scopes = []string{"admin", "h5"}
{{- if .Computed.enable_grpc_final }}
	q := c.ResourceCatalog.Buttons["admin:system:user:query"]
	q.GRPC = []string{"/auth.v1.Service/Do"}
	c.ResourceCatalog.Buttons["admin:system:user:query"] = q
{{- end }}
	c.ResourceCatalog.Resources["admin:system:developer"] = localization.Resource{
		Kind:    "resource",
		Entries: map[string]localization.ResourceEntry{"admin:menu:system:developer": {Path: "/system/developer", ParentMenuKey: "admin:menu:system"}},
		Operations: map[string]localization.ResourceOperation{
			"update": {EntryKeys: []string{"admin:menu:system:developer"}, ButtonKeys: []string{"admin:system:developer:publish"}},
		},
	}
	c.ResourceCatalog.Buttons["admin:system:developer:publish"] = localization.Feature{
		Btn:  []string{"admin:btn:system:developer:publish"},
		HTTP: []localization.HTTPPath{ {Method: "PATCH", Path: "/metadata"}},
		GRPC: []string{},
	}
	c.ResourceCatalog.Resources["admin:system:user-group"] = localization.Resource{
		Kind:    "resource",
		Entries: map[string]localization.ResourceEntry{"admin:menu:system:user-group": {Path: "/system/user-group", ParentMenuKey: "admin:menu:system"}},
		Operations: map[string]localization.ResourceOperation{
			"update": {EntryKeys: []string{"admin:menu:system:user-group"}, ButtonKeys: []string{"admin:system:user-group:edit"}},
		},
	}
	c.ResourceCatalog.Buttons["admin:system:user-group:edit"] = localization.Feature{
		Btn:  []string{"admin:btn:system:user-group:edit"},
		HTTP: []localization.HTTPPath{ {Method: "PATCH", Path: "/user-group/{id}"}},
		GRPC: []string{},
	}
	c.ResourceCatalog.Resources["admin:system:action"] = localization.Resource{
		Kind:    "resource",
		Entries: map[string]localization.ResourceEntry{"admin:menu:system:action": {Path: "/system/action", ParentMenuKey: "admin:menu:system"}},
		Operations: map[string]localization.ResourceOperation{
			"update": {EntryKeys: []string{"admin:menu:system:action"}, ButtonKeys: []string{"admin:system:action:edit-group"}},
		},
	}
	c.ResourceCatalog.Buttons["admin:system:action:edit-group"] = localization.Feature{
		Btn:  []string{"admin:btn:system:action:edit-group"},
		HTTP: []localization.HTTPPath{ {Method: "PATCH", Path: "/action/group"}},
		GRPC: []string{},
	}
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := localizer.Install(raw); err != nil {
		t.Fatal(err)
	}
}

func TestGrantDominationAndScopePolicies(t *testing.T) {
	t.Parallel()
	m, authenticator, store := newAuthTestModule(t)
	localizer := m.catalogSource.(*localization.Module)
	installAuthCatalog(t, localizer)
	installExtendedSecurityCatalog(t, localizer)
	ctx := authenticatedContext(t, authenticator, m.sessions)

	const developerPublishConfig = `{"bindings":[{"resource_key":"admin:system:developer","operation":"update","feature_keys":["admin:system:developer:publish"]}]}`
	const userGroupEditConfig = `{"bindings":[{"resource_key":"admin:system:user-group","operation":"update","feature_keys":["admin:system:user-group:edit"]}]}`
	const actionGroupEditConfig = `{"bindings":[{"resource_key":"admin:system:action","operation":"update","feature_keys":["admin:system:action:edit-group"]}]}`
	const adminWildcardConfig = `{"bindings":[{"resource_key":"admin:system:scope","operation":"*","feature_keys":[]}]}`
	const h5WildcardConfig = `{"bindings":[{"resource_key":"h5:system:scope","operation":"*","feature_keys":[]}]}`

	readActionID := upsertTestAction(t, store, "TSTGR001", "admin:read:system:user", "admin:system:user", userReadPermissionConfig)
	editActionID := upsertTestAction(t, store, "TSTGR002", "admin:update:system:user", "admin:system:user", userEditPermissionConfig)
	devActionID := upsertTestAction(t, store, "TSTGR003", "admin:update:system:developer", "admin:system:developer", developerPublishConfig)
	groupActionID := upsertTestAction(t, store, "TSTGR004", "admin:update:system:user-group", "admin:system:user-group", userGroupEditConfig)
	actGrpActionID := upsertTestAction(t, store, "TSTGR005", "admin:update:system:action", "admin:system:action", actionGroupEditConfig)
	allActionID := upsertTestAction(t, store, "TSTGR006", "admin:all:system:all", "admin:system:high-risk", adminWildcardConfig)
	h5AllActionID := upsertTestAction(t, store, "TSTGR007", "h5:all:system:all", "h5:system:scope", h5WildcardConfig)

	var editActionCode string
	if err := store.DB.QueryRow(t.Context(), `SELECT code FROM t_action WHERE id=$1`, editActionID).Scan(&editActionCode); err != nil {
		t.Fatal(err)
	}

	grantIDs := func(ids ...int64) {
		clearUserPermissions(t, store, 3)
		for _, id := range ids {
			dbtest.Exec(t, store, `INSERT INTO t_user_action_relation (user_id, action_id) VALUES (3, $1) ON CONFLICT DO NOTHING`, id)
		}
	}

	// RequireActionCodesAllowed blocks granting unheld permissions.
	grantIDs(readActionID)
	if err := m.RequireActionCodesAllowed(ctx, []string{editActionCode}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("escalation via action code = %v, want ErrPermissionGrantRequired", err)
	}

	// RequireRoleAllowed allows dominating a subordinate role and blocks a superior user group.
	var subRoleID, supGroupID int64
	if err := store.DB.QueryRow(t.Context(), `INSERT INTO t_role (name, word) VALUES ('SubRole', 'subrole') RETURNING id`).Scan(&subRoleID); err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, store, `INSERT INTO t_role_action_relation (role_id, action_id) VALUES ($1, $2)`, subRoleID, readActionID)
	if err := m.RequireRoleAllowed(ctx, subRoleID); err != nil {
		t.Fatalf("equal role rejected: %v", err)
	}

	if err := store.DB.QueryRow(t.Context(), `INSERT INTO t_user_group (name, word) VALUES ('SupGroup', 'supgroup') RETURNING id`).Scan(&supGroupID); err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, store, `INSERT INTO t_user_group_action_relation (user_group_id, action_id) VALUES ($1, $2)`, supGroupID, editActionID)
	if err := m.RequireUserGroupAllowed(ctx, supGroupID); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("superior user group allowed: %v", err)
	}

	// RequireActionDefinitionAllowed rejects ordinary editor adding developer:publish.
	grantIDs(editActionID)
	reservedBindings := []action.ResourceBinding{
		{ResourceKey: "admin:system:developer", Operation: "update", FeatureKeys: []string{"admin:system:developer:publish"}},
	}
	reservedCfg := action.Config{Bindings: &reservedBindings}
	catalog := m.catalogSource.Select(report.Fields{"resource_catalog"})
	if err := m.RequireActionDefinitionAllowed(ctx, "", nil, "admin:update:system:dev", &reservedCfg, catalog); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("non-catalog-admin created reserved action: %v", err)
	}

	// Non-wildcard catalog admin cannot escalate own/unassigned/new/existing actions to/from *.
	grantIDs(devActionID)
	wildcardBindings := []action.ResourceBinding{
		{ResourceKey: "admin:system:scope", Operation: "*", FeatureKeys: []string{}},
	}
	wildcardCfg := action.Config{Bindings: &wildcardBindings}
	emptyBindings := []action.ResourceBinding{}
	emptyCfg := action.Config{Bindings: &emptyBindings}
	if err := m.RequireActionDefinitionAllowed(ctx, "admin:update:system:developer", &reservedCfg, "admin:update:system:developer", &wildcardCfg, catalog); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("catalog admin escalated own assigned action to wildcard: %v", err)
	}
	if err := m.RequireActionDefinitionAllowed(ctx, "admin:read:system:user", &emptyCfg, "admin:read:system:user", &wildcardCfg, catalog); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("catalog admin escalated unassigned action to wildcard: %v", err)
	}
	if err := m.RequireActionDefinitionAllowed(ctx, "", nil, "admin:all:system:custom", &wildcardCfg, catalog); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("catalog admin created wildcard action: %v", err)
	}
	if err := m.RequireActionDefinitionAllowed(ctx, "admin:all:system:all", &wildcardCfg, "admin:all:system:all", &emptyCfg, catalog); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("catalog admin stripped wildcard action: %v", err)
	}

	// Non-wildcard developer cannot add unheld non-wildcard permissions to own or other actions.
	unheldUserBindings := []action.ResourceBinding{
		{ResourceKey: "admin:system:user", Operation: "update", FeatureKeys: []string{"admin:system:user:edit"}},
	}
	unheldUserCfg := action.Config{Bindings: &unheldUserBindings}
	if err := m.RequireActionDefinitionAllowed(ctx, "admin:update:system:developer", &reservedCfg, "admin:update:system:developer", &unheldUserCfg, catalog); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("non-wildcard developer added unheld non-wildcard permissions to own action: %v", err)
	}
	if err := m.RequireActionDefinitionAllowed(ctx, "admin:update:system:user", &emptyCfg, "admin:update:system:user", &unheldUserCfg, catalog); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("non-wildcard developer added unheld non-wildcard permissions to ordinary action: %v", err)
	}

	// RequireActionDeleteAllowed blocks non-catalog-admin from deleting a reserved/unheld action.
	grantIDs(readActionID)
	if err := m.RequireActionDeleteAllowed(ctx, []int64{devActionID}, catalog); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("non-catalog-admin deleted reserved action: %v", err)
	}

	// RequireScopeCatalogAdministration enforces per-scope catalog admin and wildcard rules.
	c := localizer.Current()
	c.ResourceCatalog.Resources["h5:system:scope"] = localization.Resource{Kind: "resource", PermissionScope: "*"}
	if raw, err := json.Marshal(c); err != nil {
		t.Fatal(err)
	} else if err := localizer.Install(raw); err != nil {
		t.Fatal(err)
	}

	grantIDs(devActionID)
	if err := m.RequireScopeCatalogAdministration(ctx, []string{"admin"}); err != nil {
		t.Fatalf("admin catalog admin denied admin scope: %v", err)
	}
	if err := m.RequireScopeCatalogAdministration(ctx, []string{"h5"}); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("admin catalog admin allowed h5 scope: %v", err)
	}
	grantIDs(allActionID)
	if err := m.RequireScopeCatalogAdministration(ctx, []string{"admin", "mini", "partner"}); err != nil {
		t.Fatalf("admin wildcard super denied cross-scope catalog administration: %v", err)
	}
	grantIDs(h5AllActionID)
	if err := m.RequireScopeCatalogAdministration(ctx, []string{"admin"}); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("h5 wildcard allowed admin scope catalog administration: %v", err)
	}
	if err := m.RequireScopeCatalogAdministration(ctx, []string{"h5"}); err != nil {
		t.Fatalf("h5 wildcard denied own h5 scope catalog administration: %v", err)
	}

	// RequireUserGroupEditControl & RequireActionGroupControlInScopes.
	grantIDs(groupActionID)
	if err := m.RequireUserGroupEditControl(ctx, "edit"); err != nil {
		t.Fatalf("valid user-group edit control denied: %v", err)
	}
	if err := m.RequireUserGroupEditControl(ctx, "unknown"); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("unknown user-group control accepted: %v", err)
	}
	grantIDs(actGrpActionID)
	if err := m.RequireActionGroupControlInScopes(ctx, "edit-group", []string{"admin", "admin"}); err != nil {
		t.Fatalf("valid action group control denied: %v", err)
	}
	grantIDs(allActionID)
	if err := m.RequireActionGroupControlInScopes(ctx, "edit-group", []string{"mini", "partner"}); err != nil {
		t.Fatalf("admin wildcard super denied cross-scope action group control: %v", err)
	}
	if err := m.RequireActionGroupControlInScopes(ctx, "unknown", []string{"admin"}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("unknown action group control accepted: %v", err)
	}

	// ManageableActions & CatalogScopeAccess.
	grantIDs(devActionID)
	manageable, err := m.ManageableActions(ctx, []int64{allActionID, readActionID, devActionID})
	if err != nil || manageable[allActionID] || manageable[readActionID] || !manageable[devActionID] {
		t.Fatalf("non-wildcard developer ManageableActions = %+v err=%v", manageable, err)
	}
	grantIDs(allActionID)
	superManageable, err := m.ManageableActions(ctx, []int64{allActionID, readActionID})
	if err != nil || !superManageable[allActionID] || !superManageable[readActionID] {
		t.Fatalf("super ManageableActions = %+v err=%v", superManageable, err)
	}
	if all, scopes, err := m.CatalogScopeAccess(ctx, []string{"admin", "h5"}); err != nil || !all || len(scopes) != 2 {
		t.Fatalf("super CatalogScopeAccess = all=%v scopes=%v err=%v", all, scopes, err)
	}
	grantIDs(devActionID)
	if all, scopes, err := m.CatalogScopeAccess(ctx, []string{"admin", "h5", "admin", ""}); err != nil || all || len(scopes) != 1 || scopes[0] != "admin" {
		t.Fatalf("developer CatalogScopeAccess = all=%v scopes=%v err=%v", all, scopes, err)
	}
	if _, _, err := m.CatalogScopeAccess(t.Context(), []string{"admin"}); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("unauthenticated CatalogScopeAccess = %v", err)
	}
}

func TestGrantDominationMenuEntries(t *testing.T) {
	t.Parallel()
	m, authenticator, store := newAuthTestModule(t)
	localizer := m.catalogSource.(*localization.Module)
	installAuthCatalog(t, localizer)
	installExtendedSecurityCatalog(t, localizer)
	c := localizer.Current()
	c.ResourceCatalog.Resources["admin:dashboard:overview"] = localization.Resource{
		Kind:    "resource",
		Entries: map[string]localization.ResourceEntry{"admin:menu:dashboard:overview": {Path: "/dashboard/overview", ParentMenuKey: "admin:menu:dashboard"}},
		Operations: map[string]localization.ResourceOperation{
			"read": {EntryKeys: []string{"admin:menu:dashboard:overview"}, ButtonKeys: []string{}},
		},
	}
	c.ResourceCatalog.Resources["h5:dashboard:workspace"] = localization.Resource{
		Kind:    "resource",
		Entries: map[string]localization.ResourceEntry{"h5:menu:dashboard:workspace": {Path: "/dashboard/workspace", ParentMenuKey: "h5:menu:dashboard"}},
		Operations: map[string]localization.ResourceOperation{
			"read": {EntryKeys: []string{"h5:menu:dashboard:workspace"}, ButtonKeys: []string{}},
		},
	}
	if raw, err := json.Marshal(c); err != nil {
		t.Fatal(err)
	} else if err := localizer.Install(raw); err != nil {
		t.Fatal(err)
	}

	ctx := authenticatedContext(t, authenticator, m.sessions)
	catalog := m.catalogSource.Select(report.Fields{"resource_catalog"})
	const overviewConfig = `{"bindings":[{"resource_key":"admin:dashboard:overview","operation":"read","feature_keys":[]}]}`
	const h5WorkspaceConfig = `{"bindings":[{"resource_key":"h5:dashboard:workspace","operation":"read","feature_keys":[]}]}`
	const userPageOnlyConfig = `{"bindings":[{"resource_key":"admin:system:user","operation":"read","feature_keys":[]}]}`

	readActionID := upsertTestAction(t, store, "TSTMN001", "admin:read:system:user", "admin:system:user", userReadPermissionConfig)
	overviewID := upsertTestAction(t, store, "OVRV0001", "admin:read:dashboard:overview", "admin:dashboard:overview", overviewConfig)
	h5WorkID := upsertTestAction(t, store, "H5WK0001", "h5:read:dashboard:workspace", "h5:dashboard:workspace", h5WorkspaceConfig)
	userPageID := upsertTestAction(t, store, "UPG00001", "admin:read:system:user-page", "admin:system:user", userPageOnlyConfig)

	codeOf := func(id int64) string {
		var code string
		if err := store.DB.QueryRow(t.Context(), `SELECT code FROM t_action WHERE id=$1`, id).Scan(&code); err != nil {
			t.Fatal(err)
		}
		return code
	}
	overviewCode, h5WorkCode, userPageCode := codeOf(overviewID), codeOf(h5WorkID), codeOf(userPageID)

	grantIDs := func(ids ...int64) {
		clearUserPermissions(t, store, 3)
		for _, id := range ids {
			dbtest.Exec(t, store, `INSERT INTO t_user_action_relation (user_id, action_id) VALUES (3, $1) ON CONFLICT DO NOTHING`, id)
		}
	}

	grantIDs(readActionID)
	if err := m.RequireActionCodesAllowed(ctx, []string{overviewCode}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("unheld menu-only action allowed = %v, want ErrPermissionGrantRequired", err)
	}

	grantIDs(overviewID)
	if err := m.RequireActionCodesAllowed(ctx, []string{h5WorkCode}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("cross-scope unheld menu-only action allowed = %v, want ErrPermissionGrantRequired", err)
	}
	if err := m.RequireActionAssignmentAllowed(ctx, []action.ResourceBinding{
		{ResourceKey: "admin:system:user", Operation: "read", FeatureKeys: []string{}},
	}, catalog); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("unheld page-only binding allowed = %v, want ErrPermissionGrantRequired", err)
	}

	grantIDs(readActionID, overviewID)
	if err := m.RequireActionCodesAllowed(ctx, []string{overviewCode, userPageCode}); err != nil {
		t.Fatalf("held menu-only/page-only actions denied: %v", err)
	}

	caller := newGrantSet()
	required := newGrantSet()
	required.addResolved("admin", action.Config{
		UI: []action.UIBinding{
			{MenuKey: "admin:menu:system:user", PageEntry: false},
		},
	})
	if !caller.dominates(required) {
		t.Fatal("non-page-entry UI unexpectedly required menu domination")
	}
}

func TestRequireMetadataPublishAllowed(t *testing.T) {
	t.Parallel()
	before := localization.ResourceCatalog{
		Resources: map[string]localization.Resource{
			"admin:high-risk:all": {Kind: "resource", PermissionScope: "*"},
			"admin:system:user": {
				Kind:    "resource",
				Entries: map[string]localization.ResourceEntry{"admin:menu:system:user": {Path: "/system/user"}},
				Operations: map[string]localization.ResourceOperation{
					"read": {EntryKeys: []string{"admin:menu:system:user"}, ButtonKeys: []string{"admin:system:user:query"}},
				},
			},
			"h5:system:developer": {
				Kind:    "resource",
				Entries: map[string]localization.ResourceEntry{"h5:menu:system:developer": {Path: "/h5/developer"}},
				Operations: map[string]localization.ResourceOperation{
					"update": {EntryKeys: []string{"h5:menu:system:developer"}, ButtonKeys: []string{"h5:system:developer:publish"}},
				},
			},
		},
		Buttons: map[string]localization.Feature{
			"admin:system:user:query": {
				Btn:  []string{"admin:btn:system:user:query"},
				HTTP: []localization.HTTPPath{ {Method: "GET", Path: "/user"}, {Method: "GET", Path: "/user/{id}"}},
				GRPC: []string{"/admin.v1.User/List"},
			},
			"h5:system:developer:publish": {
				Btn:  []string{"h5:btn:system:developer:publish"},
				HTTP: []localization.HTTPPath{ {Method: "PATCH", Path: "/metadata"}},
				GRPC: []string{},
			},
		},
	}

	cloneRC := func() localization.ResourceCatalog {
		raw, err := json.Marshal(before)
		if err != nil {
			t.Fatal(err)
		}
		var out localization.ResourceCatalog
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	h5Wildcard := newGrantSet()
	h5Wildcard.wildcard["h5"] = true
	h5Wildcard.scopes["h5"] = struct{}{}

	for _, stolen := range []localization.HTTPPath{
		{Method: "GET", Path: "/user"},
		{Method: "GET", Path: "/user/42"},
		{Method: "GET", Path: "/{any}"},
	} {
		after := cloneRC()
		feat := after.Buttons["h5:system:developer:publish"]
		feat.HTTP = append(feat.HTTP, stolen)
		after.Buttons["h5:system:developer:publish"] = feat
		if err := requireResourceCatalogPatchWithCaller(h5Wildcard, before, after, nil, nil); !errors.Is(err, authn.ErrPermissionGrantRequired) {
			t.Fatalf("h5 wildcard stole %+v: got %v, want ErrPermissionGrantRequired", stolen, err)
		}
	}
	afterRPC := cloneRC()
	featRPC := afterRPC.Buttons["h5:system:developer:publish"]
	featRPC.GRPC = append(featRPC.GRPC, "/admin.v1.User/List")
	afterRPC.Buttons["h5:system:developer:publish"] = featRPC
	if err := requireResourceCatalogPatchWithCaller(h5Wildcard, before, afterRPC, nil, nil); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("h5 wildcard stole admin gRPC route: got %v, want ErrPermissionGrantRequired", err)
	}

	afterOwn := cloneRC()
	featOwn := afterOwn.Buttons["h5:system:developer:publish"]
	featOwn.HTTP = append(featOwn.HTTP, localization.HTTPPath{Method: "GET", Path: "/h5/custom/feed"})
	afterOwn.Buttons["h5:system:developer:publish"] = featOwn
	if err := requireResourceCatalogPatchWithCaller(h5Wildcard, before, afterOwn, nil, nil); err != nil {
		t.Fatalf("h5 wildcard denied own custom route: %v", err)
	}

	adminDev := newGrantSet()
	adminDev.scopes["admin"] = struct{}{}
	adminDev.buttons["admin"] = map[string]bool{"admin:btn:system:developer:publish": true}
	adminDev.menus["admin"] = map[string]bool{"admin:menu:system:developer": true}
	adminDev.endpoints["admin"] = map[action.Endpoint]bool{
		{Protocol: "http", Method: "PATCH", Path: "/metadata"}:     true,
		{Protocol: "grpc", Method: "GRPC", Path: "/h5.v1.S/Known"}: true,
	}
	afterStrip := cloneRC()
	hr := afterStrip.Resources["admin:high-risk:all"]
	hr.PermissionScope = ""
	afterStrip.Resources["admin:high-risk:all"] = hr
	if err := requireResourceCatalogPatchWithCaller(adminDev, before, afterStrip, nil, nil); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("non-wildcard admin developer stripped wildcard resource: got %v", err)
	}
	afterUnheldHTTP := cloneRC()
	afterUnheldHTTP.Buttons["admin:system:developer:publish"] = localization.Feature{
		Btn:  []string{"admin:btn:system:developer:publish"},
		HTTP: []localization.HTTPPath{ {Method: "DELETE", Path: "/user/{id}"}},
		GRPC: []string{},
	}
	if err := requireResourceCatalogPatchWithCaller(adminDev, before, afterUnheldHTTP, nil, nil); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("non-wildcard admin added unheld HTTP: got %v", err)
	}
	afterUnheldGRPC := cloneRC()
	afterUnheldGRPC.Buttons["admin:system:developer:publish"] = localization.Feature{
		Btn:  []string{"admin:btn:system:developer:publish"},
		HTTP: []localization.HTTPPath{ {Method: "PATCH", Path: "/metadata"}},
		GRPC: []string{"/admin.v1.User/List"},
	}
	if err := requireResourceCatalogPatchWithCaller(adminDev, before, afterUnheldGRPC, nil, nil); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("non-wildcard admin added unheld gRPC: got %v", err)
	}
	afterUnheldBtn := cloneRC()
	afterUnheldBtn.Buttons["admin:system:developer:publish"] = localization.Feature{
		Btn:  []string{"admin:btn:system:developer:publish", "admin:btn:system:user:query"},
		HTTP: []localization.HTTPPath{ {Method: "PATCH", Path: "/metadata"}},
		GRPC: []string{},
	}
	if err := requireResourceCatalogPatchWithCaller(adminDev, before, afterUnheldBtn, nil, nil); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("non-wildcard admin hijacked existing button: got %v", err)
	}
	afterUnheldEntry := cloneRC()
	afterUnheldEntry.Buttons["admin:system:developer:publish"] = localization.Feature{
		Btn:       []string{"admin:btn:system:developer:publish"},
		EntryKeys: []string{"admin:menu:system:user"},
		HTTP:      []localization.HTTPPath{ {Method: "PATCH", Path: "/metadata"}},
		GRPC:      []string{},
	}
	if err := requireResourceCatalogPatchWithCaller(adminDev, before, afterUnheldEntry, nil, nil); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("non-wildcard admin hijacked existing feature entry: got %v", err)
	}
	afterOpEntry := cloneRC()
	afterOpEntry.Resources["admin:system:developer"] = localization.Resource{
		Kind: "resource",
		Operations: map[string]localization.ResourceOperation{
			"update": {EntryKeys: []string{"admin:menu:system:user"}, ButtonKeys: []string{"admin:system:developer:publish"}},
		},
	}
	if err := requireResourceCatalogPatchWithCaller(adminDev, before, afterOpEntry, nil, nil); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("non-wildcard admin hijacked existing operation entry: got %v", err)
	}
	afterHeld := cloneRC()
	afterHeld.Buttons["admin:system:developer:custom"] = localization.Feature{
		Btn:       []string{"admin:btn:system:developer:custom"},
		EntryKeys: []string{"admin:menu:system:developer"},
		HTTP:      []localization.HTTPPath{ {Method: "PATCH", Path: "/metadata"}},
		GRPC:      []string{"/h5.v1.S/Known"},
	}
	if err := requireResourceCatalogPatchWithCaller(adminDev, before, afterHeld, nil, nil); err != nil {
		t.Fatalf("non-wildcard admin denied held endpoints/entries: %v", err)
	}
	afterPureRename := cloneRC()
	afterPureRename.Resources["admin:system:member"] = afterPureRename.Resources["admin:system:user"]
	delete(afterPureRename.Resources, "admin:system:user")
	afterPureRename.Buttons["admin:system:member:query"] = afterPureRename.Buttons["admin:system:user:query"]
	delete(afterPureRename.Buttons, "admin:system:user:query")
	if err := requireResourceCatalogPatchWithCaller(adminDev, before, afterPureRename,
		map[string]string{"admin:system:user": "admin:system:member"},
		map[string]string{"admin:system:user:query": "admin:system:member:query"},
	); err != nil {
		t.Fatalf("legitimate 1:1 rename rejected for non-wildcard admin: %v", err)
	}
	afterMergeHijack := cloneRC()
	beforeWithDummy := cloneRC()
	beforeWithDummy.Resources["admin:custom:dummy"] = localization.Resource{Kind: "resource"}
	beforeWithDummy.Buttons["admin:custom:dummy:f1"] = localization.Feature{Btn: []string{}, HTTP: []localization.HTTPPath{}, GRPC: []string{}}
	if err := requireResourceCatalogPatchWithCaller(adminDev, beforeWithDummy, afterMergeHijack,
		map[string]string{"admin:custom:dummy": "admin:system:user"},
		map[string]string{"admin:custom:dummy:f1": "admin:system:user:query"},
	); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("merge rename hijack into existing resource allowed: %v", err)
	}
	afterDelHR := cloneRC()
	delete(afterDelHR.Resources, "admin:high-risk:all")
	if err := requireResourceCatalogPatchWithCaller(adminDev, before, afterDelHR, nil, nil); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("non-wildcard admin deleted wildcard resource: got %v", err)
	}
	beforeShared := cloneRC()
	beforeShared.Buttons["admin:system:developer:publish"] = localization.Feature{
		Btn:  []string{"admin:btn:system:developer:publish"},
		HTTP: []localization.HTTPPath{ {Method: "PATCH", Path: "/metadata"}},
		GRPC: []string{"/shared.v1.S/Call"},
	}
	beforeShared.Buttons["h5:system:developer:publish"] = localization.Feature{
		Btn:  []string{"h5:btn:system:developer:publish"},
		HTTP: []localization.HTTPPath{ {Method: "PATCH", Path: "/metadata"}},
		GRPC: []string{"/shared.v1.S/Call"},
	}
	afterShared := cloneRC()
	afterShared.Buttons = map[string]localization.Feature{
		"admin:system:user:query":        beforeShared.Buttons["admin:system:user:query"],
		"admin:system:developer:publish": beforeShared.Buttons["admin:system:developer:publish"],
		"h5:system:developer:publish":    beforeShared.Buttons["h5:system:developer:publish"],
		"h5:system:developer:extra": {
			Btn:  []string{"h5:btn:system:developer:extra"},
			HTTP: []localization.HTTPPath{ {Method: "PATCH", Path: "/metadata"}},
			GRPC: []string{"/shared.v1.S/Call"},
		},
	}
	if err := requireResourceCatalogPatchWithCaller(h5Wildcard, beforeShared, afterShared, nil, nil); err != nil {
		t.Fatalf("h5 wildcard denied shared route already in h5: %v", err)
	}

	// Database-backed RequireMetadataPublishAllowed flows.
	m, authenticator, store := newAuthTestModule(t)
	localizer := m.catalogSource.(*localization.Module)
	installAuthCatalog(t, localizer)
	installExtendedSecurityCatalog(t, localizer)
	ctx := authenticatedContext(t, authenticator, m.sessions)
	baseCat := m.catalogSource.Select(nil)
	const developerPublishConfig = `{"bindings":[{"resource_key":"admin:system:developer","operation":"update","feature_keys":["admin:system:developer:publish"]}]}`
	const adminWildcardConfig = `{"bindings":[{"resource_key":"admin:system:scope","operation":"*","feature_keys":[]}]}`

	// Replace seeded actions for clean group isolation in this test schema.
	dbtest.Exec(t, store, `DELETE FROM t_user_action_relation`)
	dbtest.Exec(t, store, `DELETE FROM t_role_action_relation`)
	dbtest.Exec(t, store, `DELETE FROM t_user_group_action_relation`)
	dbtest.Exec(t, store, `DELETE FROM t_action`)
	readID := upsertTestAction(t, store, "PUBA0001", "admin:read:system:user", "admin:system:user", userReadPermissionConfig)
	devID := upsertTestAction(t, store, "PUBA0002", "admin:update:system:developer", "admin:system:developer", developerPublishConfig)
	allID := upsertTestAction(t, store, "PUBA0003", "admin:all:system:all", "admin:system:high-risk", adminWildcardConfig)

	grantID := func(id int64) {
		clearUserPermissions(t, store, 3)
		dbtest.Exec(t, store, `INSERT INTO t_user_action_relation (user_id, action_id) VALUES (3, $1)`, id)
	}

	if err := m.RequireMetadataPublishAllowed(ctx, baseCat, baseCat, nil, nil, nil); err != nil {
		t.Fatalf("no-op metadata publish denied: %v", err)
	}

	grantID(devID)
	nextDefaultCat := baseCat
	nextDefaultCat.GroupDefaults = map[string]bool{"admin:system:developer": true}
	if err := m.RequireMetadataPublishAllowed(ctx, baseCat, nextDefaultCat, nil, nil, nil); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("reserved default group allowed: %v", err)
	}

	renamedDefaultCat := baseCat
	renamedDefaultCat.GroupDefaults = map[string]bool{"admin:custom:trap": true}
	if err := m.RequireMetadataPublishAllowed(ctx, baseCat, renamedDefaultCat, map[string]string{"admin:system:user": "admin:custom:trap"}, nil, nil); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("group_renames bypass into enabled default group allowed: %v", err)
	}

	nextUserDefaultCat := baseCat
	nextUserDefaultCat.GroupDefaults = map[string]bool{"admin:system:user": true}
	if err := m.RequireMetadataPublishAllowed(ctx, baseCat, nextUserDefaultCat, nil, nil, nil); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("unheld default group allowed: %v", err)
	}

	grantID(readID)
	if err := m.RequireMetadataPublishAllowed(ctx, baseCat, nextUserDefaultCat, nil, nil, nil); err != nil {
		t.Fatalf("dominated default group denied: %v", err)
	}

	rawBaseCat, err := json.Marshal(baseCat)
	if err != nil {
		t.Fatal(err)
	}
	var renamedAtomicCat localization.Catalog
	if err := json.Unmarshal(rawBaseCat, &renamedAtomicCat); err != nil {
		t.Fatal(err)
	}
	renamedRes := renamedAtomicCat.ResourceCatalog.Resources["admin:system:user"]
	readOp := renamedRes.Operations["read"]
	readOp.ButtonKeys = []string{"admin:system:member:query"}
	renamedRes.Operations["read"] = readOp
	renamedAtomicCat.ResourceCatalog.Resources["admin:system:member"] = renamedRes
	delete(renamedAtomicCat.ResourceCatalog.Resources, "admin:system:user")
	renamedAtomicCat.ResourceCatalog.Buttons["admin:system:member:query"] = renamedAtomicCat.ResourceCatalog.Buttons["admin:system:user:query"]
	delete(renamedAtomicCat.ResourceCatalog.Buttons, "admin:system:user:query")
	renamedAtomicCat.GroupDefaults = map[string]bool{"admin:system:user": true}
	if err := m.RequireMetadataPublishAllowed(
		ctx,
		baseCat,
		renamedAtomicCat,
		nil,
		map[string]string{"admin:system:user": "admin:system:member"},
		map[string]string{"admin:system:user:query": "admin:system:member:query"},
	); err != nil {
		t.Fatalf("atomic resource rename + group_defaults enable failed: %v", err)
	}

	nextRC := baseCat
	nextRC.ResourceCatalog = cloneRC()
	nextRC.ResourceCatalog.Buttons["h5:system:developer:publish"] = localization.Feature{
		Btn:  []string{"h5:btn:system:developer:publish"},
		HTTP: []localization.HTTPPath{ {Method: "GET", Path: "/user"}},
		GRPC: []string{},
	}
	grantID(allID)
	if err := m.RequireMetadataPublishAllowed(ctx, baseCat, nextRC, nil, nil, nil); err != nil {
		t.Fatalf("super resource catalog patch denied: %v", err)
	}
	grantID(devID)
	if err := m.RequireMetadataPublishAllowed(ctx, baseCat, nextRC, nil, nil, nil); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("non-super resource catalog patch adding wildcard resource allowed: %v", err)
	}
}
