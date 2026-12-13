package tests

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/modules/action"
	"{{ .Computed.module_name_final }}/internal/modules/auth"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
	"{{ .Computed.module_name_final }}/internal/modules/metadata"
	"{{ .Computed.module_name_final }}/internal/modules/role"
	"{{ .Computed.module_name_final }}/internal/modules/user"
	"{{ .Computed.module_name_final }}/internal/modules/usergroup"
)

func TestSecurityPrivilegeIsolationAndDominationPostgres(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	localizer := testLocalization(t, store)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := store.SQL(t.Context()).Exec(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	code := func(word string) string {
		t.Helper()
		var value string
		if err := store.SQL(t.Context()).QueryRow(t.Context(), `SELECT code FROM t_action WHERE word=$1`, word).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}

	adminAllCode := code("admin:all:system:all")
	h5AllCode := code("h5:all:system:all")
	miniAllCode := code("mini:all:system:all")
	appAllCode := code("app:all:system:all")
	userUpdateCode := code("admin:update:system:user")
	userDeleteCode := code("admin:delete:system:user")
	roleUpdateCode := code("admin:update:system:role")
	actionUpdateCode := code("admin:update:system:action")
	developerCode := code("admin:update:system:developer")

	exec(`UPDATE t_user SET role_id=NULL,status=1,lock_expired_at=NULL,metadata='{}' WHERE id IN (2,3)`)
	exec(`DELETE FROM t_user_action_relation WHERE user_id IN (2,3)`)
	exec(`UPDATE t_user_security SET login_count=1 WHERE user_id IN (2,3)`)

	manager, err := authn.New("test", strings.Repeat("a", 32), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	authCtx := func(userID int64, scope string) *http.Request {
		t.Helper()
		identity := authn.Identity{Methods: authn.Methods{Primary: authn.Password}}
		if err := store.SQL(t.Context()).QueryRow(t.Context(),
			`SELECT u.id,u.username,u.code,s.credential_version FROM t_user AS u JOIN t_user_security AS s ON s.user_id=u.id WHERE u.id=$1`,
			userID,
		).Scan(&identity.UserID, &identity.Username, &identity.Code, &identity.CredentialVersion); err != nil {
			t.Fatal(err)
		}
		token, _, err := manager.Issue(identity)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("GET", "/info", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set(authn.PermissionScopeHeader, scope)
		scoped, err := authn.ScopeRequest(req)
		if err != nil {
			t.Fatal(err)
		}
		verified, err := manager.AuthenticateRequest(scoped)
		if err != nil {
			t.Fatal(err)
		}
		return verified
	}
	assign := func(userID int64, codes ...string) {
		t.Helper()
		exec(`DELETE FROM t_user_action_relation WHERE user_id=$1`, userID)
		if len(codes) > 0 {
			exec(`INSERT INTO t_user_action_relation (user_id, action_id) SELECT $1, id FROM t_action WHERE code = ANY($2) ORDER BY id`, userID, codes)
		}
	}

	policy := auth.New(store, manager, nil, nil, nil, nil, nil, localizer, nil, &auth.Verification{})
	limits, _ := pagination.New(100, 100)
	actions := action.New(store, limits, localizer)
	metaModule, err := metadata.New(store, localizer)
	if err != nil {
		t.Fatal(err)
	}
	policy.SetCatalogRefresher(metaModule)
	metaModule.SetPermissionAdministration(policy)
	metaModule.SetResourcePermissions(actions)
	actions.SetDefinitionCatalog(metaModule)
	actions.SetPermissionAdministration(policy)
	roles := role.New(store, limits, actions)
	roles.SetPermissionAdministration(policy)
	users := user.New(store, limits, nil, nil, actions, roles)
	users.SetPermissionAdministration(policy)
	groups := usergroup.New(store, limits, actions, users)
	groups.SetPermissionAdministration(policy)

	// P0-1: User 2 with user:update/delete + role:update cannot touch super (user 1) or escalate privileges.
	assign(2, userUpdateCode, userDeleteCode, roleUpdateCode)
	ctx := authCtx(2, "admin").Context()

	if _, err := users.ResetPassword(ctx, 1, "NewPass123!"); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("subordinate admin reset super password: %v", err)
	}
	if _, err := users.Lock(ctx, 1, 0); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("subordinate admin locked super: %v", err)
	}
	if err := users.Delete(ctx, 1); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("subordinate admin deleted super: %v", err)
	}
	if err := policy.RequireUserAllowed(ctx, 1); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("subordinate admin allowed to administer super: %v", err)
	}
	escalateCodes := []string{adminAllCode}
	if _, err := users.Update(ctx, 3, user.UpdateUserInput{ActionCodes: &escalateCodes}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("subordinate admin granted super wildcard to user 3: %v", err)
	}
	if _, err := roles.Create(ctx, role.CreateRoleInput{Name: "Escalate", Word: "escalate", ActionCodes: escalateCodes}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("subordinate admin created role with super wildcard: %v", err)
	}

	// P0-2: Ordinary action:update user cannot inject developer:publish or unheld endpoints into an action.
	assign(2, actionUpdateCode)
	var ordinaryActionID int64
	if err := store.SQL(t.Context()).QueryRow(t.Context(), `SELECT id FROM t_action WHERE code=$1`, userUpdateCode).Scan(&ordinaryActionID); err != nil {
		t.Fatal(err)
	}
	poisonBindings := []action.ResourceBinding{
		{ResourceKey: "admin:system:developer", Operation: "update", FeatureKeys: []string{"admin:system:developer:publish"}},
	}
	poisonCfg := action.Config{Bindings: &poisonBindings}
	if _, err := actions.Update(ctx, ordinaryActionID, action.UpdateActionInput{Config: &poisonCfg}); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("ordinary action editor injected developer:publish: %v", err)
	}

	// Non-wildcard developer cannot escalate their own assigned developer action to permission_scope="*".
	assign(2, developerCode)
	var devActionID int64
	if err := store.SQL(t.Context()).QueryRow(t.Context(), `SELECT id FROM t_action WHERE code=$1`, developerCode).Scan(&devActionID); err != nil {
		t.Fatal(err)
	}
	wildcardBindings := []action.ResourceBinding{
		{ResourceKey: "admin:high-risk:all", Operation: "*", FeatureKeys: []string{}},
	}
	wildcardCfg := action.Config{Bindings: &wildcardBindings}
	if _, err := actions.Update(ctx, devActionID, action.UpdateActionInput{Config: &wildcardCfg}); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("non-wildcard developer escalated own action to wildcard: %v", err)
	}

	// Verify super is pre-seeded with *:all:system:all across all default scopes.
	var superWildcardCount int
	if err := store.SQL(t.Context()).QueryRow(t.Context(),
		`SELECT COUNT(*) FROM t_user AS u
		 JOIN t_role_action_relation AS ra ON ra.role_id = u.role_id
		 JOIN t_action AS a ON a.id = ra.action_id
		 WHERE u.id = 1 AND a.code = ANY($1)`,
		[]string{adminAllCode, h5AllCode, miniAllCode, appAllCode},
	).Scan(&superWildcardCount); err != nil {
		t.Fatal(err)
	}
	if superWildcardCount != 4 {
		t.Fatalf("super seeded wildcard actions = %d, want 4", superWildcardCount)
	}

	// P0-3: Non-admin wildcards (h5/mini/app *) cannot administer admin scope users,
	// actions, or metadata; whereas admin wildcard (*) acts as super across any scope.
	for _, tc := range []struct {
		scope string
		code  string
	}{
		{scope: "h5", code: h5AllCode},
		{scope: "mini", code: miniAllCode},
		{scope: "app", code: appAllCode},
	} {
		assign(2, tc.code)
		scopedCtx := authCtx(2, tc.scope).Context()
		if err := policy.RequireScopeCatalogAdministration(scopedCtx, []string{"admin"}); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
			t.Fatalf("%s wildcard passed admin scope catalog administration: %v", tc.scope, err)
		}
		if _, err := users.Lock(scopedCtx, 1, 0); !errors.Is(err, authn.ErrPermissionGrantRequired) {
			t.Fatalf("%s wildcard locked admin super user: %v", tc.scope, err)
		}
		if err := policy.RequireActionGroupControlInScopes(scopedCtx, "edit-group", []string{"admin"}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
			t.Fatalf("%s wildcard edited admin action group: %v", tc.scope, err)
		}
	}

	// User holding ONLY admin:all:system:all (without mini/app/partner wildcards)
	// is treated as super and can administer any scope, including toggling mini and
	// adding a brand-new scope.
	assign(2, adminAllCode)
	adminOnlySuperCtx := authCtx(2, "admin").Context()
	if err := policy.RequireScopeCatalogAdministration(adminOnlySuperCtx, []string{"admin", "h5", "mini", "app", "partner"}); err != nil {
		t.Fatalf("admin wildcard super denied cross-scope catalog administration: %v", err)
	}
	if err := policy.RequireActionGroupControlInScopes(adminOnlySuperCtx, "edit-group", []string{"mini", "partner"}); err != nil {
		t.Fatalf("admin wildcard super denied cross-scope action group control: %v", err)
	}
	if err := policy.RequireUserAllowed(adminOnlySuperCtx, 1); err != nil {
		t.Fatalf("admin wildcard super failed to dominate super across scopes: %v", err)
	}
	snapshot, err := metaModule.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	nextScopes := make([]localization.Scope, len(snapshot.Value.Scopes), len(snapshot.Value.Scopes)+1)
	copy(nextScopes, snapshot.Value.Scopes)
	for i := range nextScopes {
		if nextScopes[i].Key == "mini" {
			nextScopes[i].Enabled = true
		}
	}
	nextScopes = append(nextScopes, localization.Scope{Key: "partner", Enabled: true})
	revs := snapshot.Revisions
	if _, err := metaModule.Publish(adminOnlySuperCtx, metadata.PublishInput{
		ExpectedRevisions: &revs,
		Scopes:            &nextScopes,
	}); err != nil {
		t.Fatalf("admin wildcard super failed to enable mini and add partner scope: %v", err)
	}

	// P1-2: User group per-field control rejects edit/remove-members when caller only has add-members.
	exec(`INSERT INTO t_action(id,action_group,code,word,config) VALUES(9100,'admin:system:user-group','UGADD001','admin:update:custom:ug-add','{"bindings":[{"resource_key":"admin:system:user-group","operation":"update","feature_keys":["admin:system:user-group:add-members"]}]}')`)
	assign(2, "UGADD001")
	adminCtx := authCtx(2, "admin").Context()
	superCtx := authCtx(1, "admin").Context()
	createdGroup, err := groups.Create(superCtx, usergroup.CreateUserGroupInput{Name: "Ops", Word: "ops_test"})
	if err != nil {
		t.Fatal(err)
	}
	renamed := "Hijacked"
	if _, err := groups.Update(adminCtx, createdGroup.ID, usergroup.UpdateUserGroupInput{Name: &renamed}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("add-members-only caller renamed user group: %v", err)
	}
	memberIDs := []int64{3}
	if _, err := groups.Update(adminCtx, createdGroup.ID, usergroup.UpdateUserGroupInput{RemoveUserIDs: &memberIDs}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("add-members-only caller removed user group member: %v", err)
	}
	if _, err := groups.Update(adminCtx, createdGroup.ID, usergroup.UpdateUserGroupInput{AddUserIDs: &memberIDs}); err != nil {
		t.Fatalf("add-members caller could not add subordinate member: %v", err)
	}

	// P1-2b: User group membership mutations must enforce target user domination.
	ugCreateCode := code("admin:create:system:user-group")
	ugUpdateCode := code("admin:update:system:user-group")
	assign(2, ugCreateCode, ugUpdateCode)
	ugAdminCtx := authCtx(2, "admin").Context()
	superMember := []int64{1}
	if _, err := groups.Create(ugAdminCtx, usergroup.CreateUserGroupInput{Name: "EscGroup", Word: "esc_group_member", UserIDs: superMember}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("subordinate admin created group containing super: %v", err)
	}
	if _, err := groups.Update(ugAdminCtx, createdGroup.ID, usergroup.UpdateUserGroupInput{AddUserIDs: &superMember}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("subordinate admin added super to dominated group: %v", err)
	}
	if _, err := groups.Update(superCtx, createdGroup.ID, usergroup.UpdateUserGroupInput{AddUserIDs: &superMember}); err != nil {
		t.Fatalf("super failed to join group for removal test: %v", err)
	}
	if _, err := groups.Update(ugAdminCtx, createdGroup.ID, usergroup.UpdateUserGroupInput{RemoveUserIDs: &superMember}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("subordinate admin removed super from dominated group: %v", err)
	}
	var superStillMember bool
	if err := store.SQL(t.Context()).QueryRow(t.Context(), `SELECT EXISTS(SELECT 1 FROM t_user_user_group_relation WHERE user_group_id=$1 AND user_id=1)`, createdGroup.ID).Scan(&superStillMember); err != nil {
		t.Fatal(err)
	}
	if !superStillMember {
		t.Fatal("super membership was removed by subordinate admin")
	}
	selfAndSub := []int64{2, 3}
	if _, err := groups.Update(ugAdminCtx, createdGroup.ID, usergroup.UpdateUserGroupInput{AddUserIDs: &selfAndSub}); err != nil {
		t.Fatalf("subordinate admin could not add self and subordinate to dominated group: %v", err)
	}
	if _, err := groups.Update(ugAdminCtx, createdGroup.ID, usergroup.UpdateUserGroupInput{RemoveUserIDs: &selfAndSub}); err != nil {
		t.Fatalf("subordinate admin could not remove self and subordinate from dominated group: %v", err)
	}
	if _, err := groups.Update(superCtx, createdGroup.ID, usergroup.UpdateUserGroupInput{RemoveUserIDs: &superMember}); err != nil {
		t.Fatalf("super failed to clean up group membership: %v", err)
	}

	// P1-1: Menu-only / page-only (feature_keys: []) grants are enforced by domination.
	adminWorkspaceCode := code("admin:read:dashboard:workspace")
	h5WorkspaceCode := code("h5:read:dashboard:workspace")
	assign(2, userUpdateCode)
	assign(3)
	menuSubCtx := authCtx(2, "admin").Context()
	if _, err := users.Update(menuSubCtx, 3, user.UpdateUserInput{ActionCodes: &[]string{adminWorkspaceCode}}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("subordinate admin granted unheld menu-only workspace action: %v", err)
	}
	if _, err := users.Update(menuSubCtx, 3, user.UpdateUserInput{ActionCodes: &[]string{h5WorkspaceCode}}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("subordinate admin granted unheld cross-scope menu-only workspace action: %v", err)
	}
	pageOnlyBindings := []action.ResourceBinding{
		{ResourceKey: "admin:system:dictionary", Operation: "read", FeatureKeys: []string{}},
	}
	if _, err := users.Update(menuSubCtx, 3, user.UpdateUserInput{ActionBindings: &pageOnlyBindings}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("subordinate admin granted unheld page-only binding: %v", err)
	}
	assign(3, h5WorkspaceCode)
	if _, err := users.Lock(menuSubCtx, 3, 0); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("subordinate admin locked user holding unheld h5 menu-only action: %v", err)
	}
	assign(2, userUpdateCode, adminWorkspaceCode)
	assign(3)
	if _, err := users.Update(menuSubCtx, 3, user.UpdateUserInput{ActionCodes: &[]string{adminWorkspaceCode}}); err != nil {
		t.Fatalf("caller holding menu-only workspace action failed to grant it: %v", err)
	}
	assign(3)

	// P1-4: Locking a user atomically increments credential_version.
	var beforeVersion int64
	if err := store.SQL(t.Context()).QueryRow(t.Context(), `SELECT credential_version FROM t_user_security WHERE user_id=3`).Scan(&beforeVersion); err != nil {
		t.Fatal(err)
	}
	if _, err := users.Lock(superCtx, 3, 0); err != nil {
		t.Fatalf("super failed to lock user 3: %v", err)
	}
	var afterVersion int64
	if err := store.SQL(t.Context()).QueryRow(t.Context(), `SELECT credential_version FROM t_user_security WHERE user_id=3`).Scan(&afterVersion); err != nil {
		t.Fatal(err)
	}
	if afterVersion != beforeVersion+1 {
		t.Fatalf("credential_version after Lock = %d, want %d", afterVersion, beforeVersion+1)
	}

	// P1-3: A second node's metadata refresher detects core_revision changes without waiting for polling.
	node2Localizer := localization.New()
	node2Meta, err := metadata.New(store, node2Localizer)
	if err != nil {
		t.Fatal(err)
	}
	if err := node2Meta.RefreshLocalization(t.Context()); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE t_system_metadata SET revision = revision + 1 WHERE id = 1`)
	if err := node2Meta.RefreshCoreCatalogIfStale(t.Context()); err != nil {
		t.Fatalf("RefreshCoreCatalogIfStale failed: %v", err)
	}

	// Grantable catalog, batch manageability, and metadata scope_access reflect domination accurately.
	actionReadCode := code("admin:read:system:action")
	assign(2, actionReadCode, userUpdateCode)
	subCtx := authCtx(2, "admin").Context()
	catRes, err := actions.Catalog(subCtx, report.Fields{"scopes", "resource_catalog", "grantable"})
	if err != nil {
		t.Fatalf("subordinate Catalog with grantable failed: %v", err)
	}
	if catRes.Grantable == nil || catRes.Grantable.Super {
		t.Fatalf("expected non-super grantable catalog, got %+v", catRes.Grantable)
	}
	hasUserUpdate := false
	hasDictCreate := false
	for _, b := range catRes.Grantable.Bindings {
		if b.ResourceKey == "admin:system:user" && b.Operation == "update" {
			hasUserUpdate = true
		}
		if b.ResourceKey == "admin:system:dictionary" && b.Operation == "create" {
			hasDictCreate = true
		}
	}
	if !hasUserUpdate || hasDictCreate {
		t.Fatalf("unexpected grantable bindings: userUpdate=%v dictCreate=%v", hasUserUpdate, hasDictCreate)
	}
	superCat, err := actions.Catalog(superCtx, report.Fields{"grantable"})
	if err != nil || superCat.Grantable == nil || !superCat.Grantable.Super {
		t.Fatalf("expected super grantable catalog, got %+v err=%v", superCat, err)
	}
	pageSize := int32(20)
	userList, err := users.List(subCtx, user.ListUsersInput{PageSize: &pageSize, Fields: report.Fields{"id", "manageable"}})
	if err != nil {
		t.Fatalf("list users manageable: %v", err)
	}
	byUser := map[int64]bool{}
	for _, item := range userList.Items {
		if item.Manageable != nil {
			byUser[item.ID] = *item.Manageable
		}
	}
	if byUser[1] || !byUser[2] || !byUser[3] {
		t.Fatalf("unexpected user manageability map: %+v", byUser)
	}
	roleList, err := roles.List(subCtx, role.ListRolesInput{Fields: report.Fields{"id", "word", "manageable"}})
	if err != nil {
		t.Fatalf("list roles manageable: %v", err)
	}
	for _, item := range roleList.Items {
		if item.Word == "super" && (item.Manageable == nil || *item.Manageable) {
			t.Fatalf("super role marked manageable for subordinate: %+v", item)
		}
	}
	assign(2, developerCode)
	devSnap, err := metaModule.Get(authCtx(2, "admin").Context())
	if err != nil || devSnap.ScopeAccess == nil || devSnap.ScopeAccess.All || len(devSnap.ScopeAccess.Scopes) != 1 || devSnap.ScopeAccess.Scopes[0] != "admin" {
		t.Fatalf("unexpected developer scope_access: %+v err=%v", devSnap.ScopeAccess, err)
	}
	superSnap, err := metaModule.Get(superCtx)
	if err != nil || superSnap.ScopeAccess == nil || !superSnap.ScopeAccess.All {
		t.Fatalf("unexpected super scope_access: %+v err=%v", superSnap.ScopeAccess, err)
	}

	// Regression: Non-wildcard developer cannot escalate unassigned action to *, create *,
	// strip/delete super *, or escalate via PATCH /metadata resource_catalog_patch / group_defaults_patch.
	assign(2, developerCode, actionUpdateCode, code("admin:create:system:action"), code("admin:delete:system:action"))
	devCtx := authCtx(2, "admin").Context()
	if _, err := actions.Update(devCtx, ordinaryActionID, action.UpdateActionInput{Config: &wildcardCfg}); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("non-wildcard developer escalated unassigned action to wildcard: %v", err)
	}
	if _, err := actions.Create(devCtx, action.CreateActionInput{Word: "admin:all:custom:escalate", Group: "admin:system:high-risk", Config: wildcardCfg}); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("non-wildcard developer created wildcard action: %v", err)
	}
	if err := actions.Delete(devCtx, 1); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("non-wildcard developer deleted super wildcard action: %v", err)
	}
	emptyBindings := []action.ResourceBinding{}
	if _, err := actions.Update(devCtx, 1, action.UpdateActionInput{Config: &action.Config{Bindings: &emptyBindings}}); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("non-wildcard developer stripped super wildcard action: %v", err)
	}
	manageableActions, err := policy.ManageableActions(devCtx, []int64{1})
	if err != nil || manageableActions[1] {
		t.Fatalf("super wildcard action marked manageable for non-wildcard developer: %+v err=%v", manageableActions, err)
	}

	// Regression: group_defaults_patch must reject wildcard groups and unheld permission groups,
	// and DefaultUserCodes must never return wildcard actions even if present in DB.
	enableTrue := true
	devRevs := devSnap.Revisions
	if _, err := metaModule.Publish(devCtx, metadata.PublishInput{
		ExpectedRevisions:  &devRevs,
		GroupDefaultsPatch: map[string]*bool{"admin:system:high-risk": &enableTrue},
	}); !errors.Is(err, metadata.ErrInvalid) {
		t.Fatalf("non-wildcard developer enabled high-risk wildcard default group: %v", err)
	}
	if _, err := metaModule.Publish(superCtx, metadata.PublishInput{
		ExpectedRevisions:  &devRevs,
		GroupDefaultsPatch: map[string]*bool{"admin:system:high-risk": &enableTrue},
	}); !errors.Is(err, metadata.ErrInvalid) {
		t.Fatalf("super enabled high-risk wildcard default group: %v", err)
	}
	if _, err := metaModule.Publish(devCtx, metadata.PublishInput{
		ExpectedRevisions:  &devRevs,
		GroupDefaultsPatch: map[string]*bool{"admin:system:mail-template": &enableTrue},
	}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("non-wildcard developer enabled unheld mail-template default group: %v", err)
	}
	exec(`UPDATE t_system_metadata SET group_defaults = '{"admin:system:high-risk":true}'::jsonb WHERE id = 1`)
	defaultCodes, err := actions.DefaultUserCodes(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(defaultCodes, adminAllCode) {
		t.Fatalf("DefaultUserCodes returned wildcard adminAllCode: %v", defaultCodes)
	}
	exec(`UPDATE t_system_metadata SET group_defaults = '{}'::jsonb WHERE id = 1`)

	// Regression: Non-wildcard admin developer cannot add unheld endpoints to own feature
	// or strip permission_scope="*" from admin:high-risk:all.
	curSnap, err := metaModule.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	curRevs := curSnap.Revisions
	devFeat := curSnap.Value.ResourceCatalog.Buttons["admin:system:developer:publish"]
	devFeat.HTTP = append(slices.Clone(devFeat.HTTP), localization.HTTPPath{Method: "DELETE", Path: "/mail-template/{id}"})
	poisonDevFeatRaw, err := json.Marshal(devFeat)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := metaModule.Publish(devCtx, metadata.PublishInput{
		ExpectedRevisions: &curRevs,
		ResourceCatalogPatch: &metadata.ResourceCatalogPatch{
			Buttons: map[string]json.RawMessage{"admin:system:developer:publish": poisonDevFeatRaw},
		},
	}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("non-wildcard developer injected unheld endpoint into own feature: %v", err)
	}
	highRiskRes := curSnap.Value.ResourceCatalog.Resources["admin:high-risk:all"]
	highRiskRes.PermissionScope = ""
	stripWildcardResRaw, err := json.Marshal(highRiskRes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := metaModule.Publish(devCtx, metadata.PublishInput{
		ExpectedRevisions: &curRevs,
		ResourceCatalogPatch: &metadata.ResourceCatalogPatch{
			Resources: map[string]json.RawMessage{"admin:high-risk:all": stripWildcardResRaw},
		},
	}); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("non-wildcard developer stripped permission_scope=* from admin:high-risk:all: %v", err)
	}

	// Regression: Non-admin scope wildcard (mini *) cannot bind routes declared exclusively
	// by other scopes (admin/h5) — exact, concrete, or wildcard template — into mini via PATCH /metadata.
	assign(2, miniAllCode)
	miniCtx := authCtx(2, "mini").Context()
	miniResRaw := json.RawMessage(`{"kind":"resource","sort":0,"entries":{"mini:menu:custom:probe":{"path":"/mini/probe"}},"operations":{"read":{"entry_keys":["mini:menu:custom:probe"],"button_keys":["mini:custom:probe:steal"]}}}`)
	for _, stolen := range []localization.HTTPPath{
		{Method: "GET", Path: "/user"},
		{Method: "DELETE", Path: "/dictionary/{id}"},
		{Method: "GET", Path: "/{anything}"},
	} {
		stealFeatRaw, err := json.Marshal(localization.Feature{
			Btn:  []string{"mini:btn:custom:probe:steal"},
			HTTP: []localization.HTTPPath{stolen},
			GRPC: []string{},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := metaModule.Publish(miniCtx, metadata.PublishInput{
			ExpectedRevisions: &curRevs,
			ResourceCatalogPatch: &metadata.ResourceCatalogPatch{
				Resources: map[string]json.RawMessage{"mini:custom:probe": miniResRaw},
				Buttons:   map[string]json.RawMessage{"mini:custom:probe:steal": stealFeatRaw},
			},
		}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
			t.Fatalf("mini wildcard stole admin/h5 route %+v via metadata patch: %v", stolen, err)
		}
	}

	// Regression: Non-wildcard developer cannot add unheld non-wildcard permissions (mail-template)
	// to own or ordinary actions via PATCH /action/{id}.
	assign(2, developerCode)
	devOnlyCtx := authCtx(2, "admin").Context()
	mailTemplateBindings := []action.ResourceBinding{
		{ResourceKey: "admin:system:mail-template", Operation: "read", FeatureKeys: []string{"admin:system:mail-template:query"}},
	}
	if _, err := actions.Update(devOnlyCtx, devActionID, action.UpdateActionInput{Config: &action.Config{Bindings: &mailTemplateBindings}}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("non-wildcard developer added unheld mail-template binding to own action: %v", err)
	}
	if _, err := actions.Update(devOnlyCtx, ordinaryActionID, action.UpdateActionInput{Config: &action.Config{Bindings: &mailTemplateBindings}}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("non-wildcard developer added unheld mail-template binding to ordinary action: %v", err)
	}

	// Regression: GroupRenames cannot smuggle unheld mail-template actions into a newly enabled default group.
	trapRevs := curSnap.Revisions
	if _, err := metaModule.Publish(devOnlyCtx, metadata.PublishInput{
		ExpectedRevisions:  &trapRevs,
		MessagesPatch:      map[string]json.RawMessage{"en-US": json.RawMessage(`{"frontend":{"groups":{"admin:system:mail-template":null,"admin:custom:trap":"Trap"}}}`), "zh-CN": json.RawMessage(`{"frontend":{"groups":{"admin:system:mail-template":null,"admin:custom:trap":"Trap"}}}`)},
		GroupDefaultsPatch: map[string]*bool{"admin:custom:trap": &enableTrue},
		GroupRenames:       map[string]string{"admin:system:mail-template": "admin:custom:trap"},
	}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("non-wildcard developer smuggled mail-template into default group via GroupRenames: %v", err)
	}

	// Regression: Enabled default group cannot receive reserved actions (even by super)
	// or actions created by a non-catalog-admin action:create user.
	defaultSnap, err := metaModule.Publish(superCtx, metadata.PublishInput{
		ExpectedRevisions:  &trapRevs,
		GroupDefaultsPatch: map[string]*bool{"admin:system:user": &enableTrue},
	})
	if err != nil {
		t.Fatalf("super failed to enable admin:system:user default group: %v", err)
	}
	if _, err := actions.Create(superCtx, action.CreateActionInput{
		Word:   "admin:update:custom:defaultdev",
		Group:  "admin:system:user",
		Config: poisonCfg,
	}); !errors.Is(err, action.ErrInvalid) {
		t.Fatalf("super created reserved developer:publish action inside enabled default group: %v", err)
	}
	assign(2, code("admin:create:system:action"), code("admin:read:system:user"))
	noDevCtx := authCtx(2, "admin").Context()
	userReadBindings := []action.ResourceBinding{
		{ResourceKey: "admin:system:user", Operation: "read", FeatureKeys: []string{"admin:system:user:query"}},
	}
	if _, err := actions.Create(noDevCtx, action.CreateActionInput{
		Word:   "admin:read:custom:defaultinject",
		Group:  "admin:system:user",
		Config: action.Config{Bindings: &userReadBindings},
	}); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("ordinary action:create user injected action into enabled default group: %v", err)
	}
	disableFalse := false
	resetRevs := defaultSnap.Revisions
	if _, err := metaModule.Publish(superCtx, metadata.PublishInput{
		ExpectedRevisions:  &resetRevs,
		GroupDefaultsPatch: map[string]*bool{"admin:system:user": &disableFalse},
	}); err != nil {
		t.Fatalf("super failed to reset admin:system:user default group: %v", err)
	}
}
