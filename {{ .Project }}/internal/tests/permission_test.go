package tests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/config"
	"{{ .Computed.module_name_final }}/internal/common/idempotency"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/common/server"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
	"{{ .Computed.module_name_final }}/internal/modules/action"
	"{{ .Computed.module_name_final }}/internal/modules/auth"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
	"{{ .Computed.module_name_final }}/internal/modules/metadata"
	"{{ .Computed.module_name_final }}/internal/modules/role"
	"{{ .Computed.module_name_final }}/internal/modules/user"
)

// CHI_AUTH_TEST_DSN must point to an isolated PostgreSQL test database.
func migrationDatabase(t *testing.T) *db.Store {
	t.Helper()
	return dbtest.Open(t)
}

func permissionDatabase(t *testing.T) *db.Store {
	t.Helper()
	store := dbtest.Open(t)
	dbtest.SeedParticipants(t, store)
	dbtest.Exec(t, store, `UPDATE t_user SET status=2, lock_expired_at=4102444800000, last_logged_in_at=1788220800000 WHERE id=3`)
	return store
}

func TestDefaultPermissionHTTP(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	localizer := testLocalization(t, store)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := store.DB.Exec(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// Defaults are assigned at account creation; authorization never adds them back.
	exec(`UPDATE t_user SET role_id=NULL WHERE id=2`)
	exec(`DELETE FROM t_user_action_relation WHERE user_id=2`)
	exec(`UPDATE t_user_security SET login_count=1 WHERE user_id=2`)
	identity := authn.Identity{Methods: authn.Methods{Primary: authn.Password}}
	if err := store.DB.QueryRow(t.Context(), `SELECT u.id, u.username, u.code, s.credential_version FROM t_user AS u JOIN t_user_security AS s ON s.user_id=u.id WHERE u.id=2`).Scan(
		&identity.UserID, &identity.Username, &identity.Code, &identity.CredentialVersion,
	); err != nil {
		t.Fatal(err)
	}
	memorySessions := auth.NewMemorySessionStore()
	t.Cleanup(func() { _ = memorySessions.Close() })
	sessions, err := auth.NewSessions(memorySessions, auth.SessionConfig{
		Issuer:           "test",
		Key:              "session-test-signing-key-0123456789abcdef",
		SessionLifetime:  time.Hour,
		RememberLifetime: 24 * time.Hour,
		RetryWindow:      10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	manager, err := authn.New("test", strings.Repeat("x", 32), time.Hour, auth.NewIdentityValidator(store, sessions))
	if err != nil {
		t.Fatal(err)
	}
	session, err := sessions.Issue(t.Context(), identity, false)
	if err != nil {
		t.Fatal(err)
	}
	identity.SessionID = session.SessionID
	token, _, err := manager.Issue(identity)
	if err != nil {
		t.Fatal(err)
	}
	m := auth.New(store, manager, nil, sessions, nil, nil, nil, localizer, nil, &auth.Verification{})
	cfg := &config.Config{}
	cfg.Auth.Authorization.Enabled = true
	handler, err := server.NewRouter(cfg, manager, nil, m)
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path string, want int) {
		t.Helper()
		// Malformed JSON reaches the handler only after authentication and authorization.
		r := httptest.NewRequest(method, path, strings.NewReader("{"))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, want, w.Body.String())
		}
	}
	var defaultCode string
	if err := store.DB.QueryRow(t.Context(), `SELECT code FROM t_action WHERE config->>'builtin'='default' AND scope='admin'`).Scan(&defaultCode); err != nil {
		t.Fatal(err)
	}
	for _, restricted := range []bool{false, true} {
		count := 1
		if restricted {
			count = 0
		}
		exec(`UPDATE t_user_security SET login_count=$1 WHERE user_id=2`, count)
		for _, granted := range []bool{true, false} {
			exec(`DELETE FROM t_user_action_relation WHERE user_id=2`)
			if granted {
				exec(`INSERT INTO t_user_action_relation (user_id, action_id) SELECT 2, id FROM t_action WHERE code=$1`, defaultCode)
			}
			want := 403
			if granted {
				want = 400
			}
			request("POST", "/challenge", want)
			request("PATCH", "/reset/pwd", want)
			captchaWant := want
			if restricted {
				captchaWant = 403
			}
			request("POST", "/captcha/verify", captchaWant)
		}
	}
	// Even all permissions cannot lift the first-login restriction, including via the gateway.
	exec(`DELETE FROM t_user_action_relation WHERE user_id=2`)
	exec(`INSERT INTO t_user_action_relation (user_id, action_id) SELECT 2, id FROM t_action WHERE scope='admin' AND config->>'permission_scope'='*'`)
	request("GET", "/info", 403)
	for _, target := range []struct {
		method, path string
		want         int
	}{
		{"PATCH", "/reset/pwd", 200},
		{"POST", "/challenge", 200},
		{"GET", "/info", 403},
		{"POST", "/captcha/verify", 403},
	} {
		r := httptest.NewRequest("GET", "/permission", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("X-Original-Method", target.method)
		r.Header.Set("X-Permission-URI", target.path)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != target.want {
			t.Fatalf("gateway %s %s: got %d, want %d: %s", target.method, target.path, w.Code, target.want, w.Body.String())
		}
	}
}

func TestPermissionSQL(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	localizer := testLocalization(t, store)
	ctx := t.Context()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := store.DB.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	var lockedAt int64
	var loggedAt int64
	if err := store.DB.QueryRow(ctx, `SELECT lock_expired_at, last_logged_in_at FROM t_user WHERE id=3`).Scan(&lockedAt, &loggedAt); err != nil {
		t.Fatal(err)
	}
	if lockedAt != 4102444800000 || loggedAt != time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("timestamp migration: %d %v", lockedAt, loggedAt)
	}
	makeConfig := func(method, path, resource, operation string) action.Config {
		return registerPermissionFixture(t, localizer, "admin:test:"+resource, operation, "/"+resource, []localization.HTTPPath{
			{Method: method, Path: path},
		})
	}
	defaultConfig := makeConfig("GET", "/default", "common", "read")
	defaultConfig.Builtin = "default"
	defaultConfig.Bindings = nil
	defaultConfig.ResourceKeys = &[]string{"admin:test:common"}
	defaultConfig.FeatureKeys = []string{"admin:test:common:access"}
	exec(`UPDATE t_action SET config=$1 WHERE config->>'builtin'='default' AND scope='admin'`, storedActionConfigJSON(t, defaultConfig))

	for _, item := range []struct{ code, word, method, path, resource string }{
		{"DIRECT01", "admin:read:test:direct", "GET", "/direct", "direct"},
		{"ROLE0001", "admin:update:test:role", "PATCH", "/role-target", "role"},
		{"GROUP001", "admin:delete:test:group", "DELETE", "/group-target", "group"},
	} {
		exec(`INSERT INTO t_action (action_group,code,word,config) VALUES($1,$2,$3,$4)`, action.GroupForWord(item.word), item.code, item.word, storedActionConfigJSON(t, makeConfig(item.method, item.path, item.resource, strings.Split(item.word, ":")[1])))
	}
	exec(`INSERT INTO t_role(id,name,word) VALUES(101,'Test','test')`)
	exec(`INSERT INTO t_role_action_relation(role_id,action_id) SELECT 101, id FROM t_action WHERE code='ROLE0001'`)
	exec(`INSERT INTO t_user(id,username,code,status,role_id) VALUES(101,'tester','TEST0001',1,101)`)
	exec(`INSERT INTO t_user_security(user_id,password_hash) VALUES(101,'unused')`)
	// This fixture deliberately receives the baseline grant and overlapping role grant as explicit assignments.
	exec(`INSERT INTO t_user_action_relation(user_id,action_id) SELECT 101, id FROM t_action WHERE code IN ('DIRECT01','ROLE0001') OR (config->>'builtin'='default' AND scope='admin')`)
	exec(`INSERT INTO t_user_group(id,name,word) VALUES(101,'Test','test')`)
	exec(`INSERT INTO t_user_group_action_relation(user_group_id,action_id) SELECT 101, id FROM t_action WHERE code IN ('GROUP001','DIRECT01')`)
	exec(`INSERT INTO t_user_user_group_relation(user_id,user_group_id) VALUES(101,101)`)
	manager, err := authn.New("test", strings.Repeat("x", 32), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := manager.Issue(authn.Identity{Methods: authn.Methods{Primary: authn.Password}, CredentialVersion: 1, UserID: 101, Username: "tester", Code: "TEST0001"})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest("GET", "/info", nil).WithContext(ctx)
	request.Header.Set("Authorization", "Bearer "+token)
	request, err = manager.AuthenticateRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	ctx = request.Context()
	m := auth.New(store, manager, nil, nil, nil, nil, nil, localizer, nil, &auth.Verification{})
	info, err := m.InfoSelected(ctx, "admin", nil)
	if err != nil {
		t.Fatal(err)
	}
	if info.Scope != "admin" || len(info.Permission.Words) != 4 || len(info.Permission.Menus) != 4 {
		t.Fatalf("aggregated permission: %#v", info.Permission)
	}
	encoded, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{`"resources"`, `"endpoints"`, `GET|`, `/role-target`} {
		if strings.Contains(string(encoded), private) {
			t.Fatalf("private transport mapping leaked: %s", encoded)
		}
	}
	check := func(method, path string, want bool) {
		t.Helper()
		_, allowed, err := m.CheckPermission(ctx, auth.PermissionTarget{Method: method, Path: path})
		if err != nil || allowed != want {
			t.Fatalf("%s %s = %v, %v", method, path, allowed, err)
		}
	}
	check("GET", "/default", true)
	check("GET", "/direct", true)
	check("PATCH", "/role-target", true)
	check("DELETE", "/group-target", true)
	check("DELETE", "/direct", false)
	exec(`DELETE FROM t_user_user_group_relation WHERE user_id=101`)
	check("DELETE", "/group-target", false)
	check("GET", "/direct", true)
	exec(`DELETE FROM t_user_action_relation WHERE user_id=101`)
	exec(`UPDATE t_user SET role_id=NULL WHERE id=101`)
	check("GET", "/direct", false)
	check("PATCH", "/role-target", false)
	check("GET", "/default", false)
	exec(`INSERT INTO t_user_action_relation(user_id,action_id) SELECT 101, id FROM t_action WHERE config->>'builtin'='default' AND scope='admin'`)
	check("GET", "/default", true)
	exec(`DELETE FROM t_action WHERE config->>'builtin'='default' AND scope='admin'`)
	check("GET", "/default", false)
	info, err = m.InfoSelected(ctx, "admin", nil)
	if err != nil || len(info.Permission.Words) != 0 || info.Permission.Words == nil || len(info.Permission.Menus) != 0 || info.Permission.Menus == nil {
		t.Fatalf("empty permissions: %#v, %v", info, err)
	}
	limits, _ := pagination.New(100, 100)
	actions := action.New(store, limits, localizer)
	roles := role.New(store, limits, actions)
	users := user.New(store, limits, nil, nil, actions, roles)
	value, err := users.Get(ctx, 3)
	if err != nil || value.LastLoggedInAt == nil || value.Metadata["lock_expired_at"] != float64(4102444800000) {
		t.Fatalf("migrated user: %#v %v", value, err)
	}
	rollback := fmt.Errorf("rollback test")
	err = store.Tx(ctx, func(txCtx context.Context) error {
		_, err := store.SQL(txCtx).Exec(txCtx, `INSERT INTO t_user_action_relation (user_id, action_id) SELECT 101, id FROM t_action WHERE code='DIRECT01'`)
		if err != nil {
			return err
		}
		value, err := users.Get(txCtx, 101)
		if err != nil {
			return err
		}
		if len(value.Actions) != 1 {
			return fmt.Errorf("injected action lookup lost transaction context")
		}
		return rollback
	})
	if err != rollback {
		t.Fatal(err)
	}
	check("GET", "/direct", false)
}

func TestPermissionScopeAndOperationSQL(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	localizer := testLocalization(t, store)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := store.DB.Exec(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	miniConfig := registerPermissionFixture(t, localizer, "mini:content:private", "read", "/private", []localization.HTTPPath{
		{Method: "GET", Path: "/mini/private"}, {Method: "GET", Path: "/user"},
	})
	exec(`INSERT INTO t_action(action_group,code,word,config) VALUES ('mini:content:private','MINI0001','mini:read:content:private',$1)`, storedActionConfigJSON(t, miniConfig))
	exec(`UPDATE t_user SET role_id=NULL WHERE id=2`)
	exec(`DELETE FROM t_user_action_relation WHERE user_id=2`)
	exec(`INSERT INTO t_user_action_relation (user_id, action_id) SELECT 2, id FROM t_action WHERE config->>'permission_scope'='*' AND scope='admin'`)
	identity := authn.Identity{Methods: authn.Methods{Primary: authn.Password}}
	if err := store.DB.QueryRow(t.Context(), `SELECT u.id,u.username,u.code,s.credential_version FROM t_user AS u JOIN t_user_security AS s ON s.user_id=u.id WHERE u.id=2`).Scan(&identity.UserID, &identity.Username, &identity.Code, &identity.CredentialVersion); err != nil {
		t.Fatal(err)
	}
	manager, err := authn.New("test", strings.Repeat("s", 32), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := manager.Issue(identity)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest("GET", "/info", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	request, err = manager.AuthenticateRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	ctx := request.Context()
	m := auth.New(store, manager, nil, nil, nil, nil, nil, localizer, nil, &auth.Verification{})
	check := func(method, path string, want bool) {
		t.Helper()
		_, allowed, err := m.CheckPermission(ctx, auth.PermissionTarget{Method: method, Path: path})
		if err != nil || allowed != want {
			t.Fatalf("%s %s: allowed=%v err=%v", method, path, allowed, err)
		}
	}
	check("GET", "/user", true)
	check("DELETE", "/user/42", true)
	check("GET", "/mini/private", false)
	mini, err := m.InfoSelected(ctx, "mini", nil)
	if err != nil || len(mini.Permission.Words) != 0 || len(mini.Permission.Menus) != 0 {
		t.Fatalf("admin all leaked into mini: %+v %v", mini, err)
	}
	exec(`INSERT INTO t_user_action_relation (user_id, action_id) SELECT 2, id FROM t_action WHERE code='MINI0001'`)
	check("GET", "/mini/private", false)
	if _, allowed, err := m.CheckPermission(authn.WithPermissionScope(ctx, "mini"), auth.PermissionTarget{Method: "GET", Path: "/mini/private"}); err != nil || !allowed {
		t.Fatalf("mini explicit grant: %v %v", allowed, err)
	}
	admin, err := m.InfoSelected(ctx, "admin", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range admin.Permission.Words {
		if !strings.HasPrefix(word, "admin:") {
			t.Fatalf("cross-scope word %s", word)
		}
	}
	mini, err = m.InfoSelected(ctx, "mini", nil)
	if err != nil || len(mini.Permission.Menus) != 1 || mini.Permission.Menus[0].MenuKey != "mini:menu:content:private" {
		t.Fatalf("mini projection: %+v %v", mini, err)
	}
	// Assignment changes take effect on every request, including an already issued session.
	exec(`DELETE FROM t_user_action_relation WHERE user_id=2`)
	exec(`INSERT INTO t_user_action_relation (user_id, action_id) SELECT 2, id FROM t_action WHERE word='admin:read:system:user'`)
	check("GET", "/user", true)
	check("POST", "/user", false)
	check("PATCH", "/user/42", false)
	check("DELETE", "/user/42", false)
	check("GET", "/mini/private", false)
	exec(`DELETE FROM t_user_action_relation WHERE user_id=2`)
	exec(`INSERT INTO t_user_action_relation (user_id, action_id) SELECT 2, id FROM t_action WHERE word='admin:read:audit:login'`)
	check("GET", "/audit/login", true)
	check("GET", "/audit/login/export", true)
	exec(`UPDATE t_action SET config=JSONB_SET(config,'{bindings,0,feature_keys}',(config #> '{bindings,0,feature_keys}') - 'admin:audit:login:export-report') WHERE word='admin:read:audit:login'`)
	check("GET", "/audit/login/export", false)
	// A shared endpoint is evaluated within the selected scope, never a union.
	exec(`DELETE FROM t_user_action_relation WHERE user_id=2`)
	exec(`INSERT INTO t_user_action_relation (user_id, action_id) SELECT 2, id FROM t_action WHERE code='MINI0001'`)
	check("GET", "/user", false)
	if _, allowed, err := m.CheckPermission(authn.WithPermissionScope(ctx, "mini"), auth.PermissionTarget{Method: "GET", Path: "/user"}); err != nil || !allowed {
		t.Fatalf("shared mini endpoint: %v %v", allowed, err)
	}
	limits, _ := pagination.New(100, 100)
	actions := action.New(store, limits, localizer)
	roles := role.New(store, limits, actions)
	users := user.New(store, limits, nil, nil, actions, roles)
	cfg := &config.Config{}
	cfg.Auth.Authorization.Enabled = true
	cfg.Idempotency.TTL = time.Minute
	handler, err := server.NewRouter(cfg, manager, idempotency.NewMemoryStore(), m, users)
	if err != nil {
		t.Fatal(err)
	}
	httpCheck := func(path string, scopes []string, want int) {
		t.Helper()
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		for _, scope := range scopes {
			r.Header.Add(authn.PermissionScopeHeader, scope)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("HTTP %s scope=%v: %d want %d: %s", path, scopes, w.Code, want, w.Body.String())
		}
	}
	httpCheck("/user", nil, 403)
	httpCheck("/user", []string{"admin"}, 403)
	httpCheck("/user", []string{"mini"}, 200)
	httpCheck("/user", []string{""}, 400)
	httpCheck("/user", []string{"admin", "mini"}, 400)
	httpCheck("/info?scope=admin", []string{"mini"}, 400)
	httpCheck("/info", []string{"admin"}, 200)
	exec(`INSERT INTO t_user_action_relation (user_id, action_id) SELECT 2, id FROM t_action WHERE config->>'builtin'='default' AND scope='admin'`)
	httpCheck("/info", []string{"admin"}, 200)
	httpCheck("/info?scope=mini", []string{"admin"}, 400)
	// The actual server registers static-route precedence for both direct requests and gateway checks.
	detailConfig := registerPermissionFixture(t, localizer, "admin:system:detail", "read", "/user/detail", []localization.HTTPPath{
		{Method: "GET", Path: "/user/{id}"},
	})
	exec(`INSERT INTO t_action(action_group,code,word,config) VALUES('admin:system:detail','DETAIL01','admin:read:system:detail',$1)`, storedActionConfigJSON(t, detailConfig))
	exec(`DELETE FROM t_user_action_relation WHERE user_id=2`)
	exec(`INSERT INTO t_user_action_relation (user_id, action_id) SELECT 2, id FROM t_action WHERE code='DETAIL01'`)
	httpCheck("/user/2", nil, 200)
	httpCheck("/user/summary", nil, 403)
	gateway := httptest.NewRequest("GET", "/permission", nil)
	gateway.Header.Set("Authorization", "Bearer "+token)
	gateway.Header.Set("X-Original-Method", "GET")
	gateway.Header.Set("X-Permission-URI", "/user/summary")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, gateway)
	if response.Code != 403 {
		t.Fatalf("static gateway boundary: %d %s", response.Code, response.Body.String())
	}

}

func TestFinalizedSeedBindingsPostgres(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	localizer := testLocalization(t, store)
	t.Cleanup(localizer.Reset)
	catalog := localizer.Current()
	for locale, messages := range catalog.Messages {
		if len(messages.Backend) == 0 || len(messages.Frontend) == 0 {
			t.Fatalf("%s missing backend or frontend messages", locale)
		}
	}
	rows, err := store.DB.Query(t.Context(), `SELECT word, action_group, config FROM t_action ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	counts := make(map[string]int)
	for rows.Next() {
		var word, group string
		var rawConfig []byte
		if err := rows.Scan(&word, &group, &rawConfig); err != nil {
			t.Fatal(err)
		}
		parts := strings.Split(word, ":")
		groupParts := strings.Split(group, ":")
		if groupParts[0] != parts[0] {
			t.Errorf("seed group crosses scopes: %s %s", word, group)
		}
		if !catalog.GroupKeys()[group] {
			t.Errorf("unregistered seed group %s", group)
		}
		var config action.Config
		if err := json.Unmarshal(rawConfig, &config); err != nil {
			t.Fatal(err)
		}
		if err := config.Validate(word); err != nil {
			t.Fatalf("invalid seed %s: %v", word, err)
		}
		if config.UI != nil || config.Endpoints != nil {
			t.Errorf("seed %s persisted derived projections", word)
		}
		if _, err := action.ResolveConfig(localizer.Current(), word, config); err != nil {
			t.Fatalf("resolve seed %s: %v", word, err)
		}
		counts[parts[0]]++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(counts, map[string]int{"admin": 35, "h5": 35, "mini": 1, "app": 1}) {
		t.Fatalf("unexpected scoped seed action counts: %v", counts)
	}
	feature := catalog.ResourceCatalog.Buttons["admin:system:developer:publish"]
	found := false
	for _, endpoint := range feature.HTTP {
		found = found || endpoint.Method == "PATCH" && endpoint.Path == "/metadata"
	}
	if !found {
		t.Fatal("developer publish does not map to catalog publication")
	}
}

func registerPermissionFixture(t *testing.T, localizer *localization.Module, key, operation, entryPath string, endpoints []localization.HTTPPath) action.Config {
	t.Helper()
	catalog := localizer.Current()
	menu := strings.Replace(key, ":", ":menu:", 1)
	button := strings.Replace(key, ":", ":btn:", 1) + ":query"
	feature := key + ":access"
	catalog.ResourceCatalog.Resources[key] = localization.Resource{Kind: "resource", Entries: map[string]localization.ResourceEntry{menu: {Path: entryPath}}, Operations: map[string]localization.ResourceOperation{operation: {EntryKeys: []string{menu}, ButtonKeys: []string{feature}}}}
	catalog.ResourceCatalog.Buttons[feature] = localization.Feature{Btn: []string{button}, HTTP: endpoints, GRPC: []string{}}
	raw, err := json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	if err := localizer.Install(raw); err != nil {
		t.Fatal(err)
	}
	resolved, err := action.ResolveConfig(localizer.Current(), strings.Replace(key, ":", ":"+operation+":", 1), action.Config{Bindings: &[]action.ResourceBinding{
		{ResourceKey: key, Operation: operation, FeatureKeys: []string{feature}},
	}, UI: []action.UIBinding{}, Endpoints: []action.Endpoint{}})
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func storedActionConfigJSON(t *testing.T, cfg action.Config) []byte {
	t.Helper()
	stored := struct {
		PermissionScope string                    `json:"permission_scope,omitempty"`
		Bindings        *[]action.ResourceBinding `json:"bindings,omitempty"`
		Builtin         string                    `json:"builtin,omitempty"`
		ResourceKeys    *[]string                 `json:"resource_keys,omitempty"`
		FeatureKeys     *[]string                 `json:"feature_keys,omitempty"`
	}{
		PermissionScope: cfg.PermissionScope,
		Bindings:        cfg.Bindings,
		Builtin:         cfg.Builtin,
		ResourceKeys:    cfg.ResourceKeys,
	}
	if cfg.Builtin == "default" && cfg.FeatureKeys != nil {
		features := cfg.FeatureKeys
		stored.FeatureKeys = &features
	}
	encoded, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func TestDefaultRoleProfilesPostgres(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	localizer := testLocalization(t, store)
	manager, err := authn.New("role-profile-test", strings.Repeat("r", 32), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	policy := auth.New(store, manager, nil, nil, nil, nil, nil, localizer, nil, &auth.Verification{})
	limits, _ := pagination.New(100, 100)
	metaModule, err := metadata.New(store, localizer)
	if err != nil {
		t.Fatal(err)
	}
	metaModule.SetPermissionAdministration(policy)
	if err := metaModule.LoadLocalization(t.Context()); err != nil {
		t.Fatal(err)
	}
	actions := action.New(store, limits, localizer)
	actions.SetPermissionAdministration(policy)
	actions.SetDefinitionCatalog(metaModule)
	metaModule.SetResourcePermissions(actions)
	metaModule.SetPermissionGroups(actions)
	for index, test := range []struct {
		word                  string
		all, developer, users bool
		codes                 int
	}{
		{"super", true, true, true, 1},
{{ if not .Computed.only_super_final }}
		{"admin", false, false, true, 29},
		{"developer", false, true, true, 34},
		{"operator", false, false, false, 2},
{{ end }}
	} {
		t.Run(test.word, func(t *testing.T) {
			var roleID int64
			var assigned int
			if err := store.DB.QueryRow(t.Context(), `SELECT r.id, (
			    SELECT COUNT(*) FROM t_role_action_relation ra
			    JOIN t_action a ON a.id = ra.action_id
			    WHERE ra.role_id = r.id AND a.scope = 'admin'
			) FROM t_role r WHERE r.word=$1`, test.word).Scan(&roleID, &assigned); err != nil {
				t.Fatal(err)
			}
			if assigned != test.codes {
				t.Fatalf("%s admin code count = %d, want %d", test.word, assigned, test.codes)
			}
			var seededRoleID int64
			if err := store.DB.QueryRow(t.Context(), `SELECT role_id FROM t_user WHERE username=$1`, test.word).Scan(&seededRoleID); err != nil {
				t.Fatal(err)
			}
			if seededRoleID != roleID {
				t.Fatalf("%s seed role = %d, want %d", test.word, seededRoleID, roleID)
			}
			userID := int64(101 + index)
			code := fmt.Sprintf("ROLE%04d", index)
			if _, err := store.DB.Exec(t.Context(), `INSERT INTO t_user(id,role_id,username,code,status) VALUES($1,$2,$3,$4,1)`, userID, roleID, "role_profile_"+test.word, code); err != nil {
				t.Fatal(err)
			}
			if _, err := store.DB.Exec(t.Context(), `INSERT INTO t_user_security(user_id,password_hash,login_count) VALUES($1,'unused',1)`, userID); err != nil {
				t.Fatal(err)
			}
			identity := authn.Identity{Methods: authn.Methods{Primary: authn.Password}, UserID: userID, Username: "role_profile_" + test.word, Code: code, CredentialVersion: 1}
			token, _, err := manager.Issue(identity)
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest("GET", "/info", nil)
			request.Header.Set("Authorization", "Bearer "+token)
			request, err = manager.AuthenticateRequest(request)
			if err != nil {
				t.Fatal(err)
			}
			ctx := request.Context()
			info, err := policy.InfoSelected(ctx, "admin", nil)
			if err != nil {
				t.Fatal(err)
			}
			paths := map[string]bool{}
			for _, menu := range info.Permission.Menus {
				paths[menu.MenuPath] = true
			}
			if paths["/system/developer"] != test.developer || paths["/system/dictionary"] != test.developer || paths["/system/user"] != test.users {
				t.Fatalf("%s pages = %v", test.word, paths)
			}
			if !paths["/dashboard/workspace"] {
				t.Fatalf("%s lost workspace", test.word)
			}
			all := info.Permission.PermissionScope == "*"
			if all != test.all {
				t.Fatalf("%s all=%v", test.word, all)
			}
			h5Context := authn.WithPermissionScope(ctx, "h5")
			mobile, err := policy.InfoSelected(h5Context, "h5", nil)
			if err != nil || mobile.Scope != "h5" {
				t.Fatalf("%s H5 info: %v", test.word, err)
			}
			h5Paths := map[string]bool{}
			for _, menu := range mobile.Permission.Menus {
				if !strings.HasPrefix(menu.MenuKey, "h5:menu:") {
					t.Fatalf("non-H5 grant in H5 navigation: %s", menu.MenuKey)
				}
				h5Paths[menu.MenuPath] = true
			}
			if h5Paths["/system/developer"] != test.developer || h5Paths["/system/user"] != test.users || !h5Paths["/dashboard/workspace"] || (mobile.Permission.PermissionScope == "*") != test.all {
				t.Fatalf("%s H5 role projection = %v, all = %s", test.word, h5Paths, mobile.Permission.PermissionScope)
			}
			if err := policy.RequireCatalogAdministration(ctx); (err == nil) != test.developer {
				t.Fatalf("%s catalog authority: %v", test.word, err)
			}
			if !test.all && test.users && !test.developer {
				var allActionID int64
				if err := store.DB.QueryRow(t.Context(), `SELECT id FROM t_action WHERE word = 'admin:all:system:all'`).Scan(&allActionID); err != nil {
					t.Fatal(err)
				}
				if err := actions.Delete(ctx, allActionID); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
					t.Fatalf("%s modified all capability: %v", test.word, err)
				}
			}
			if !test.all && test.users {
				var configRaw []byte
				if err := store.DB.QueryRow(t.Context(), `SELECT config FROM t_action WHERE id=2`).Scan(&configRaw); err != nil {
					t.Fatal(err)
				}
				var defaultConfig action.Config
				if err := json.Unmarshal(configRaw, &defaultConfig); err != nil {
					t.Fatal(err)
				}
				_, err := actions.Update(ctx, 2, action.UpdateActionInput{Config: &defaultConfig})
				if (err == nil) != test.developer {
					t.Fatalf("%s default-definition authority: %v", test.word, err)
				}
			}
			if test.word == "admin" || test.word == "developer" {
				snapshot, err := metaModule.Get(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				var patch json.RawMessage
				if test.word == "admin" {
					patch = json.RawMessage(`{"frontend":{"groups":{"admin:system:general":"Administrator group edit"}}}`)
				} else {
					patch = json.RawMessage(`{"frontend":{"resources":{"admin:system:developer":"Developer catalog edit"}}}`)
				}
				_, err = metaModule.Publish(ctx, metadata.PublishInput{
					ExpectedRevisions: &snapshot.Revisions,
					MessagesPatch:     map[string]json.RawMessage{"en-US": patch},
				})
				if test.developer && err != nil {
					t.Fatal(err)
				}
				if !test.developer && !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
					t.Fatalf("unexpected catalog publication result: %v", err)
				}
			}
		})
	}
}

func TestDefaultUserCodesFromSystemMetadata(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	localizer := testLocalization(t, store)
	limits, _ := pagination.New(100, 100)
	actions := action.New(store, limits, localizer)
	metaModule, err := metadata.New(store, localizer)
	if err != nil {
		t.Fatal(err)
	}
	if err := metaModule.LoadLocalization(t.Context()); err != nil {
		t.Fatal(err)
	}

	var adminDefaultCode, h5DefaultCode, overviewCode string
	if err := store.DB.QueryRow(t.Context(), `SELECT code FROM t_action WHERE action_group = 'admin:system:default' ORDER BY id LIMIT 1`).Scan(&adminDefaultCode); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow(t.Context(), `SELECT code FROM t_action WHERE action_group = 'h5:system:default' ORDER BY id LIMIT 1`).Scan(&h5DefaultCode); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow(t.Context(), `SELECT code FROM t_action WHERE action_group = 'admin:dashboard:overview' ORDER BY id LIMIT 1`).Scan(&overviewCode); err != nil {
		t.Fatal(err)
	}

	resolveDefaults := func(selected ...string) []string {
		t.Helper()
		var got []string
		if err := store.Tx(t.Context(), func(ctx context.Context) error {
			var err error
			got, err = actions.DefaultUserCodes(ctx, selected)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return got
	}

	initial := resolveDefaults(adminDefaultCode)
	hasCode := func(codes []string, target string) bool {
		for _, code := range codes {
			if code == target {
				return true
			}
		}
		return false
	}
	if !hasCode(initial, adminDefaultCode) || hasCode(initial, h5DefaultCode) || hasCode(initial, overviewCode) {
		t.Fatalf("unexpected seeded default codes: %v (admin=%s h5=%s overview=%s)", initial, adminDefaultCode, h5DefaultCode, overviewCode)
	}

	snapshot, err := metaModule.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	scopesWithH5 := append([]localization.Scope(nil), snapshot.Value.Scopes...)
	for i := range scopesWithH5 {
		if scopesWithH5[i].Key == "h5" {
			scopesWithH5[i].Enabled = true
		}
	}
	snapshot, err = metaModule.Publish(t.Context(), metadata.PublishInput{
		ExpectedRevisions: &snapshot.Revisions,
		Scopes:            &scopesWithH5,
	})
	if err != nil {
		t.Fatal(err)
	}

	withH5Enabled := resolveDefaults()
	if !hasCode(withH5Enabled, adminDefaultCode) || !hasCode(withH5Enabled, h5DefaultCode) || hasCode(withH5Enabled, overviewCode) {
		t.Fatalf("unexpected default codes after enabling h5: %v (admin=%s h5=%s overview=%s)", withH5Enabled, adminDefaultCode, h5DefaultCode, overviewCode)
	}

	tr := true
	if _, err := metaModule.Publish(t.Context(), metadata.PublishInput{
		ExpectedRevisions: &snapshot.Revisions,
		GroupDefaultsPatch: map[string]*bool{
			"h5:system:default":        nil,
			"admin:dashboard:overview": &tr,
		},
	}); err != nil {
		t.Fatal(err)
	}

	updated := resolveDefaults()
	if !hasCode(updated, adminDefaultCode) || hasCode(updated, h5DefaultCode) || !hasCode(updated, overviewCode) {
		t.Fatalf("unexpected updated default codes: %v (admin=%s h5=%s overview=%s)", updated, adminDefaultCode, h5DefaultCode, overviewCode)
	}
}

const testDictionaryCacheTTL = 10 * time.Minute

func testLocalization(t *testing.T, store *db.Store) *localization.Module {
	t.Helper()
	localizer := localization.New(auth.AuthHTTPPaths(""))
	metaModule, err := metadata.New(store, localizer)
	if err != nil {
		t.Fatal(err)
	}
	if err := metaModule.LoadLocalization(t.Context()); err != nil {
		t.Fatal(err)
	}
	return localizer
}
