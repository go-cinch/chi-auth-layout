package tests

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/modules/action"
	"{{ .Computed.module_name_final }}/internal/modules/auth"
	"{{ .Computed.module_name_final }}/internal/modules/metadata"
	"{{ .Computed.module_name_final }}/internal/modules/role"
	"{{ .Computed.module_name_final }}/internal/modules/user"
)

func TestPermissionAdministrationPostgres(t *testing.T) {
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
	allCode, grantCode, updateCode, readCode := code("admin:all:system:all"), code("admin:grant:system:permission-admin"), code("admin:update:system:user"), code("admin:read:system:user")
	developerCode := code("admin:update:system:developer")
	exec(`UPDATE t_action SET word='admin:read:renamed:root' WHERE code=$1`, allCode)
	exec(`UPDATE t_action SET word='admin:read:renamed:manager' WHERE code=$1`, grantCode)
	exec(`UPDATE t_user SET role_id=NULL,status=1,lock_expired_at=NULL,metadata='{}' WHERE id IN (2,3)`)
	exec(`DELETE FROM t_user_action_relation WHERE user_id IN (2,3)`)
	exec(`UPDATE t_user_security SET login_count=1 WHERE user_id IN (2,3)`)
	manager, err := authn.New("test", strings.Repeat("a", 32), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	identity := authn.Identity{Methods: authn.Methods{Primary: authn.Password}}
	if err := store.SQL(t.Context()).QueryRow(t.Context(), `SELECT u.id,u.username,u.code,s.credential_version FROM t_user AS u JOIN t_user_security AS s ON s.user_id=u.id WHERE u.id=2`).Scan(&identity.UserID, &identity.Username, &identity.Code, &identity.CredentialVersion); err != nil {
		t.Fatal(err)
	}
	token, _, err := manager.Issue(identity)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest("GET", "/info", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set(authn.PermissionScopeHeader, "admin")
	verified, err := manager.AuthenticateRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	ctx := verified.Context()
	policy := auth.New(store, manager, nil, nil, nil, nil, nil, localizer, nil, &auth.Verification{})
	limits, _ := pagination.New(100, 100)
	actions := action.New(store, limits, localizer)
	metaModule, err := metadata.New(store, localizer)
	if err != nil {
		t.Fatal(err)
	}
	actions.SetDefinitionCatalog(metaModule)
	actions.SetPermissionAdministration(policy)
	roles := role.New(store, limits, actions)
	roles.SetPermissionAdministration(policy)
	users := user.New(store, limits, nil, nil, actions, roles)
	users.SetPermissionAdministration(policy)
	assign := func(codes ...string) {
		exec(`DELETE FROM t_user_action_relation WHERE user_id=2`)
		if len(codes) > 0 {
			exec(`INSERT INTO t_user_action_relation (user_id, action_id) SELECT 2, id FROM t_action WHERE code = ANY($1) ORDER BY id`, codes)
		}
	}
	allowed := func(method, path string, want bool) {
		t.Helper()
		_, ok, err := policy.CheckPermission(ctx, auth.PermissionTarget{Method: method, Path: path})
		if err != nil || ok != want {
			t.Fatalf("%s %s: allowed=%v want=%v err=%v", method, path, ok, want, err)
		}
	}
	allowed("PATCH", "/user/3", false)
	assign(updateCode)
	allowed("PATCH", "/user/3", true)
	allowed("POST", "/user", false)
	allowed("PATCH", "/role/3", false)
	allowed("POST", "/action", false)
	selected := []string{readCode}
	if _, err := users.Update(ctx, 3, user.UpdateUserInput{ActionCodes: &selected}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("user update escalated unheld read permission: %v", err)
	}
	assign(updateCode, readCode)
	if _, err := users.Update(ctx, 3, user.UpdateUserInput{ActionCodes: &selected}); err != nil {
		t.Fatalf("selected user update could not update user assignments: %v", err)
	}
	exec(`INSERT INTO t_action(id,action_group,code,word,config) VALUES(9000,'admin:system:high-risk','PARTIAL1','admin:read:custom:partial','{"bindings":[{"resource_key":"admin:system:user","operation":"update","feature_keys":["admin:system:user:edit"]}]}')`)
	assign("PARTIAL1", readCode)
	if _, err := users.Update(ctx, 3, user.UpdateUserInput{ActionCodes: &selected}); err != nil {
		t.Fatalf("explicit user update could not assign: %v", err)
	}

	if _, err := roles.Create(ctx, role.CreateRoleInput{Name: "Denied", Word: "denied", ActionCodes: selected}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("user update granted role create: %v", err)
	}
	exec(`INSERT INTO t_action(id,action_group,code,word,config) VALUES(9001,'admin:system:user','FAKE0001','admin:grant:system:permission-admin','{"bindings":[]}'),(9002,'admin:system:user','FAKE0002','admin:all:system:all','{"bindings":[]}')`)
	assign("FAKE0001", "FAKE0002")
	allowed("PATCH", "/user/3", false)
	allowed("DELETE", "/unregistered/3", false)
	assign(grantCode)
	for _, path := range []string{"/user", "/role", "/action"} {
		allowed("POST", path, true)
	}
	allowed("POST", "/user-group", true)
	if err := policy.RequireAllPermissions(ctx); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("CRUD permission became wildcard: %v", err)
	}
	wildcard := action.Config{Bindings: &[]action.ResourceBinding{
		{ResourceKey: "admin:high-risk:all", Operation: "*", FeatureKeys: []string{}},
	}, UI: []action.UIBinding{}, Endpoints: []action.Endpoint{}}
	if _, err := actions.Create(ctx, action.CreateActionInput{Word: "admin:read:custom:escalation", Group: "admin:system:high-risk", Config: wildcard}); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("CRUD manager created wildcard: %v", err)
	}
	// The current developer action explicitly references all management resources
	// and catalog publishing, while remaining separate from a scope wildcard.
	exec(`UPDATE t_action SET word='admin:update:renamed:publisher' WHERE code=$1`, developerCode)
	assign(developerCode)
	for _, operation := range []string{"read", "create", "update", "delete"} {
		if err := policy.RequirePermissionOperation(ctx, "action", operation); err != nil {
			t.Fatalf("developer lacks action %s: %v", operation, err)
		}
		for _, resource := range []string{"user", "role"} {
			if err := policy.RequirePermissionOperation(ctx, resource, operation); err != nil {
				t.Fatalf("developer lost referenced %s %s: %v", resource, operation, err)
			}
		}
	}
	allowed("POST", "/action", true)
	allowed("POST", "/user", true)
	if err := policy.RequireAllPermissions(ctx); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("developer became a scope wildcard: %v", err)
	}
	var allID int64
	defaultCode := code("admin:default:system:default")
	for _, targetCode := range []string{allCode, grantCode, defaultCode} {
		var id int64
		var group string
		if err := store.SQL(ctx).QueryRow(ctx, `SELECT id,action_group FROM t_action WHERE code=$1`, targetCode).Scan(&id, &group); err != nil {
			t.Fatal(err)
		}
		if targetCode == allCode {
			allID = id
			if _, err := actions.Update(ctx, id, action.UpdateActionInput{Group: &group}); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
				t.Fatalf("non-wildcard developer modified wildcard definition %d: %v", id, err)
			}
			continue
		}
		if targetCode == defaultCode {
			// Non-wildcard developer does not dominate admin:default:system:default grants.
			if _, err := actions.Update(ctx, id, action.UpdateActionInput{Group: &group}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
				t.Fatalf("non-wildcard developer modified unheld default definition %d: %v", id, err)
			}
			continue
		}
		if _, err := actions.Update(ctx, id, action.UpdateActionInput{Group: &group}); err != nil {
			t.Fatalf("developer cannot edit dominated definition %d: %v", id, err)
		}
	}
	if _, err := actions.Create(ctx, action.CreateActionInput{Word: "admin:read:custom:published", Group: "admin:system:high-risk", Config: wildcard}); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("non-wildcard developer created scope wildcard: %v", err)
	}
	exec(`INSERT INTO t_action(id,action_group,code,word,config) VALUES(9003,'admin:system:developer','FAKEDEV1','admin:update:system:developer','{"bindings":[]}')`)
	assign("FAKEDEV1")
	if err := policy.RequirePermissionOperation(ctx, "action", "update"); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("developer word bypassed resource bindings: %v", err)
	}
	assign(allCode)
	allowed("DELETE", "/unregistered/3", true)
	info, err := policy.InfoSelected(ctx, "admin", nil)
	if err != nil || info.Permission.PermissionScope != "*" {
		t.Fatalf("renamed wildcard identity lost scope: %v", err)
	}
	if err := policy.RequireAllPermissions(authn.WithPermissionScope(ctx, "mini")); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("wildcard leaked across scopes: %v", err)
	}
	if _, err := actions.Create(ctx, action.CreateActionInput{Word: "admin:read:custom:published", Group: "admin:system:high-risk", Config: wildcard}); !errors.Is(err, action.ErrPermissionConflict) {
		t.Fatalf("super created duplicate scope wildcard: %v", err)
	}
	assign(developerCode)
	if err := actions.Delete(ctx, allID); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
		t.Fatalf("non-wildcard developer deleted existing wildcard definition: %v", err)
	}
	// Super admin (admin wildcard holder) can delete and recreate a non-admin scope wildcard definition.
	assign(allCode)
	var h5AllID int64
	if err := store.SQL(ctx).QueryRow(ctx, `SELECT id FROM t_action WHERE word='h5:all:system:all'`).Scan(&h5AllID); err != nil {
		t.Fatal(err)
	}
	if err := actions.Delete(ctx, h5AllID); err != nil {
		t.Fatalf("super cannot delete existing wildcard definition: %v", err)
	}
	h5Wildcard := action.Config{Bindings: &[]action.ResourceBinding{ {ResourceKey: "h5:high-risk:all", Operation: "*", FeatureKeys: []string{}}}}
	created, err := actions.Create(ctx, action.CreateActionInput{Word: "h5:read:custom:published", Group: "h5:system:high-risk", Config: h5Wildcard})
	if err != nil {
		t.Fatalf("super cannot create wildcard definition: %v", err)
	}
	if err := actions.Delete(ctx, created.ID); err != nil {
		t.Fatalf("super cannot delete wildcard definition: %v", err)
	}
	assign("PARTIAL1", readCode)
	exec(`DELETE FROM t_user_action_relation WHERE user_id=3`)
	blocker, err := store.DB.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blocker.Rollback(context.Background()) }()
	if _, err := blocker.Exec(t.Context(), action.PermissionMutationLockSQL); err != nil {
		t.Fatal(err)
	}
	if _, err := blocker.Exec(t.Context(), `DELETE FROM t_user_action_relation WHERE user_id=2`); err != nil {
		t.Fatal(err)
	}
	queued, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := users.Update(queued, 3, user.UpdateUserInput{ActionCodes: &selected}); done <- err }()
	select {
	case err := <-done:
		t.Fatalf("mutation escaped permission lock: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if err := blocker.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("revoked permission reused: %v", err)
	}
	var assigned int64
	if err := store.SQL(t.Context()).QueryRow(t.Context(), `SELECT COUNT(*) FROM t_user_action_relation WHERE user_id=3`).Scan(&assigned); err != nil || assigned != 0 {
		t.Fatalf("denied assignment persisted: %d %v", assigned, err)
	}
}
