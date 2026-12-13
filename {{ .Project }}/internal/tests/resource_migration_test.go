package tests

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/config"
	"{{ .Computed.module_name_final }}/internal/common/idempotency"
	"{{ .Computed.module_name_final }}/internal/common/server"
	migrationdb "{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/modules/auth"

	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/modules/action"
	"{{ .Computed.module_name_final }}/internal/modules/dictionary"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
	"{{ .Computed.module_name_final }}/internal/modules/metadata"
)

type resourcePermissionWriter struct {
	actions *action.Module
	failure error
}

func (w resourcePermissionWriter) ReconcileResourcePermissions(ctx context.Context, before, after json.RawMessage, resources, features map[string]string) (bool, error) {
	valid, err := w.actions.ReconcileResourcePermissions(ctx, before, after, resources, features)
	if err != nil || !valid {
		return valid, err
	}
	return true, w.failure
}

func TestCatalogResourceMoveCommitsAndRollsBackAcrossModules(t *testing.T) {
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
	metaModule.SetPermissionGroups(actions)
	const oldKey = "admin:system:user"
	const newKey = "admin:people:person"
	snapshot, err := metaModule.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	replaceKey := func(raw []byte) json.RawMessage {
		return json.RawMessage(strings.ReplaceAll(strings.ReplaceAll(string(raw), oldKey+`"`, newKey+`"`), oldKey+":", newKey+":"))
	}
	rcPatch := &metadata.ResourceCatalogPatch{
		Resources: map[string]json.RawMessage{},
		Buttons:   map[string]json.RawMessage{},
	}
	for key, res := range snapshot.Value.ResourceCatalog.Resources {
		raw, _ := json.Marshal(res)
		replaced := replaceKey(raw)
		if key == oldKey {
			rcPatch.Resources[oldKey] = json.RawMessage("null")
			rcPatch.Resources[newKey] = replaced
		} else if string(replaced) != string(raw) {
			rcPatch.Resources[key] = replaced
		}
	}
	features := map[string]string{}
	for key, btn := range snapshot.Value.ResourceCatalog.Buttons {
		raw, _ := json.Marshal(btn)
		replaced := replaceKey(raw)
		if strings.HasPrefix(key, oldKey+":") {
			nextKey := strings.Replace(key, oldKey, newKey, 1)
			features[key] = nextKey
			rcPatch.Buttons[key] = json.RawMessage("null")
			rcPatch.Buttons[nextKey] = replaced
		} else if string(replaced) != string(raw) {
			rcPatch.Buttons[key] = replaced
		}
	}
	groupOrder := make([]string, len(snapshot.Value.GroupOrder))
	for i, g := range snapshot.Value.GroupOrder {
		if g == oldKey {
			groupOrder[i] = newKey
		} else {
			groupOrder[i] = g
		}
	}
	messagesPatch := map[string]json.RawMessage{}
	for tag := range snapshot.Value.Messages {
		messagesPatch[tag] = json.RawMessage(`{"frontend":{"groups":{"` + oldKey + `":null,"` + newKey + `":"People"},"resources":{"` + oldKey + `":null,"` + newKey + `":"Person"}}}`)
	}
	input := metadata.PublishInput{
		ExpectedRevisions:    &snapshot.Revisions,
		GroupOrder:           &groupOrder,
		ResourceCatalogPatch: rcPatch,
		MessagesPatch:        messagesPatch,
		ResourceRenames:      map[string]string{oldKey: newKey},
		FeatureRenames:       features,
		GroupRenames:         map[string]string{oldKey: newKey},
	}
	failure := errors.New("injected failure after action writes")
	metaModule.SetResourcePermissions(resourcePermissionWriter{actions: actions, failure: failure})
	if _, err := metaModule.Publish(t.Context(), input); !errors.Is(err, failure) {
		t.Fatalf("expected rollback: %v", err)
	}
	var key, group, code string
	read := func() {
		t.Helper()
		if err := store.SQL(t.Context()).QueryRow(t.Context(), `SELECT config->'bindings'->0->>'resource_key',action_group,code FROM t_action WHERE word='admin:read:system:user'`).Scan(&key, &group, &code); err != nil {
			t.Fatal(err)
		}
	}
	read()
	if key != oldKey || group != oldKey {
		t.Fatalf("action escaped rollback: %s %s", key, group)
	}
	afterRollback, err := metaModule.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if afterRollback.Revisions.Core != snapshot.Revisions.Core {
		t.Fatalf("metadata escaped rollback: revision=%d want=%d", afterRollback.Revisions.Core, snapshot.Revisions.Core)
	}
	stableCode := code
	metaModule.SetResourcePermissions(actions)
	if _, err := metaModule.Publish(t.Context(), input); err != nil {
		t.Fatal(err)
	}
	read()
	if key != newKey || group != newKey || code != stableCode {
		t.Fatalf("inconsistent resource move: %s %s %s", key, group, code)
	}
	if _, ok := localizer.Current().ResourceCatalog.Resources[newKey]; !ok {
		t.Fatal("committed catalog was not installed")
	}
}

func TestDeveloperPublishRefreshesFiltersAndStoredProjections(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	localizer := testLocalization(t, store)
	limits, _ := pagination.New(100, 100)
	actions := action.New(store, limits, localizer)
	dictionaries, err := dictionary.New(store, dictionary.NewMemoryValueCache(), testDictionaryCacheTTL, limits)
	if err != nil {
		t.Fatal(err)
	}
	metaModule, err := metadata.New(store, localizer)
	if err != nil {
		t.Fatal(err)
	}
	if err := metaModule.LoadLocalization(t.Context()); err != nil {
		t.Fatal(err)
	}
	actions.SetDefinitionCatalog(metaModule)
	metaModule.SetResourcePermissions(actions)
	manager, err := authn.New("publish-test", strings.Repeat("s", 32), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	policy := auth.New(store, manager, nil, nil, nil, nil, nil, localizer, nil, &auth.Verification{})
	actions.SetPermissionAdministration(policy)
	metaModule.SetPermissionAdministration(policy)
	identity := authn.Identity{Methods: authn.Methods{Primary: authn.Password}}
	if err := store.SQL(t.Context()).QueryRow(t.Context(), `SELECT u.id,u.username,u.code,s.credential_version FROM t_user AS u JOIN t_user_security AS s ON s.user_id=u.id WHERE u.id=1`).Scan(&identity.UserID, &identity.Username, &identity.Code, &identity.CredentialVersion); err != nil {
		t.Fatal(err)
	}
	token, _, err := manager.Issue(identity)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Auth.Authorization.Enabled = true
	cfg.Idempotency.TTL = time.Minute
	handler, err := server.NewRouter(cfg, manager, idempotency.NewMemoryStore(), policy, actions, dictionaries, metaModule)
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path string, body []byte, want int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(string(body)))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Accept-Language", "zh-CN")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	initialSnapshot, err := metaModule.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	c := localizer.Current()
	rcPatch := &metadata.ResourceCatalogPatch{
		Resources: map[string]json.RawMessage{},
		Buttons:   map[string]json.RawMessage{},
	}
	for key, feature := range c.ResourceCatalog.Buttons {
		changed := false
		for i, endpoint := range feature.HTTP {
			if endpoint.Path == "/user" || strings.HasPrefix(endpoint.Path, "/user/") {
				feature.HTTP[i].Path = strings.Replace(endpoint.Path, "/user", "/review-users", 1)
				changed = true
			}
		}
		for i, button := range feature.Btn {
			if button == "admin:btn:system:user:query" {
				feature.Btn[i] = "admin:btn:system:user:search"
				changed = true
			}
		}
		if changed {
			raw, _ := json.Marshal(feature)
			rcPatch.Buttons[key] = raw
		}
	}
	node := c.ResourceCatalog.Resources["admin:system:user"]
	entry := node.Entries["admin:menu:system:user"]
	entry.Path = "/people/users"
	node.Entries["admin:menu:system:user"] = entry
	nodeRaw, _ := json.Marshal(node)
	rcPatch.Resources["admin:system:user"] = nodeRaw
	body, _ := json.Marshal(metadata.PublishInput{
		ExpectedRevisions:    &initialSnapshot.Revisions,
		ResourceCatalogPatch: rcPatch,
	})
	var preferenceID, basePreferenceID int64
	var preferenceValue json.RawMessage
	if err := store.DB.QueryRow(t.Context(), `SELECT id, value FROM t_dictionary WHERE dictionary_key=$1`, dictionary.UIPreferenceDictionaryKey).Scan(&preferenceID, &preferenceValue); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow(t.Context(), `SELECT id FROM t_dictionary WHERE dictionary_key=$1`, dictionary.UIPreferencePCBaseKey).Scan(&basePreferenceID); err != nil {
		t.Fatal(err)
	}
	preferencePatch := `{"value":{"custom":{"report_title":"Edited report title"}}}`
	preferencePath := "/dictionary/" + strconv.FormatInt(preferenceID, 10)
	basePreferencePath := "/dictionary/" + strconv.FormatInt(basePreferenceID, 10)
	for _, attempt := range []struct{ method, target, body string }{
		{"PATCH", basePreferencePath, `{"enabled":false}`},
		{"DELETE", basePreferencePath, ""},
		{"PATCH", preferencePath, preferencePatch},
		{"PATCH", preferencePath, `{"enabled":false,"name":"blocked mixed update"}`},
		{"PATCH", preferencePath, `{"key":"RENAMED_UI_PREFERENCES"}`},
		{"DELETE", preferencePath, ""},
		{"DELETE", preferencePath + ",1", ""},
	} {
		raw := request(attempt.method, attempt.target, []byte(attempt.body), 400)
		var response server.ErrorResponse
		if err := json.Unmarshal(raw, &response); err != nil || response.Msg != "无法更改该内容" || response.ErrorCode != "DICTIONARY_CATALOG_PROTECTED" {
			t.Fatalf("%s %s: %s", attempt.method, attempt.target, raw)
		}
	}
	request("GET", "/dictionary/1", nil, 200)
	request("GET", "/metadata", nil, 200)
	request("PATCH", preferencePath, []byte(`{"description":"Updated description"}`), 200)
	var intact bool
	if err := store.DB.QueryRow(t.Context(), `SELECT enabled AND value=$2::jsonb AND name <> 'blocked mixed update' AND description='Updated description' FROM t_dictionary WHERE dictionary_key=$1`, dictionary.UIPreferenceDictionaryKey, string(preferenceValue)).Scan(&intact); err != nil || !intact {
		t.Fatalf("protected preference defaults: intact=%t err=%v", intact, err)
	}
	request("PATCH", "/metadata", []byte(`{"expected_revisions":{"core":1},"unknown":true}`), 400)
	request("PATCH", "/metadata", []byte(`{"expected_revisions":{"core":9999}}`), 409)
	metaModule.SetResourcePermissions(resourcePermissionWriter{actions: actions, failure: errors.New("rollback projection writes")})
	request("PATCH", "/metadata", body, 500)
	rollbackSnapshot, err := metaModule.Get(t.Context())
	if err != nil || rollbackSnapshot.Revisions.Core != initialSnapshot.Revisions.Core {
		t.Fatalf("failed publication escaped rollback: rev=%d want=%d err=%v", rollbackSnapshot.Revisions.Core, initialSnapshot.Revisions.Core, err)
	}
	metaModule.SetResourcePermissions(actions)
	request("PATCH", "/metadata", body, 200)
	var stored action.Config
	if err := store.SQL(t.Context()).QueryRow(t.Context(), `SELECT config FROM t_action WHERE id=4`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored.UI != nil || stored.Endpoints != nil {
		t.Fatalf("persisted derived projections: %+v", stored)
	}
	hasEndpoint := func(endpoints []action.Endpoint, path string) bool {
		for _, endpoint := range endpoints {
			if endpoint.Path == path {
				return true
			}
		}
		return false
	}
	// Wildcard action expands the refreshed catalog on read.
	raw := request("GET", "/action?f=id,config&word=admin:all:system:all", nil, 200)
	var all action.ListActionsResult
	if err := json.Unmarshal(raw, &all); err != nil || all.Total != 1 || !hasEndpoint(all.Items[0].Config.Endpoints, "/review-users") {
		t.Fatal(string(raw), err)
	}
	raw = request("GET", "/action?f=id,config&word=admin:read:system:user&groups_exact="+url.QueryEscape(`["admin:system:user"]`), nil, 200)
	var resolvedList action.ListActionsResult
	if err := json.Unmarshal(raw, &resolvedList); err != nil || resolvedList.Total != 1 || !hasEndpoint(resolvedList.Items[0].Config.Endpoints, "/review-users") || len(resolvedList.Items[0].Config.UI) == 0 || resolvedList.Items[0].Config.UI[0].MenuPath != "/people/users" {
		t.Fatal(string(raw), err)
	}
	// Exercise the same authenticated GET/PATCH used by the developer workbench.
	latestSnapshot, err := metaModule.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	hidden := false
	hrRaw, _ := json.Marshal(localization.Resource{Kind: "directory", Sort: 5, FrontendVisible: &hidden, PermissionGroup: "admin:system:high-risk"})
	allRaw, _ := json.Marshal(localization.Resource{Kind: "resource", Parent: "admin:high-risk", PermissionScope: "*"})
	unconfRaw, _ := json.Marshal(localization.Resource{Kind: "resource", Parent: "admin:high-risk"})
	body, _ = json.Marshal(metadata.PublishInput{
		ExpectedRevisions: &latestSnapshot.Revisions,
		ResourceCatalogPatch: &metadata.ResourceCatalogPatch{
			Resources: map[string]json.RawMessage{
				"admin:high-risk":              hrRaw,
				"admin:high-risk:all":          allRaw,
				"admin:high-risk:unconfigured": unconfRaw,
			},
		},
	})
	request("PATCH", "/metadata", body, 200)
}

func TestPublishEmptyResourcesKeepsAssociations(t *testing.T) {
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
	metaModule.SetResourcePermissions(actions)
	snapshot, err := metaModule.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	hidden := false
	hrRaw, _ := json.Marshal(localization.Resource{Kind: "directory", Sort: 5, FrontendVisible: &hidden, PermissionGroup: "admin:system:high-risk"})
	allRaw, _ := json.Marshal(localization.Resource{Kind: "resource", Parent: "admin:high-risk", PermissionScope: "*"})
	unconfRaw, _ := json.Marshal(localization.Resource{Kind: "resource", Parent: "admin:high-risk", Operations: map[string]localization.ResourceOperation{}})
	input := metadata.PublishInput{
		ExpectedRevisions: &snapshot.Revisions,
		ResourceCatalogPatch: &metadata.ResourceCatalogPatch{
			Resources: map[string]json.RawMessage{
				"admin:high-risk":              hrRaw,
				"admin:high-risk:all":          allRaw,
				"admin:high-risk:unconfigured": unconfRaw,
			},
		},
	}
	if _, err := metaModule.Publish(t.Context(), input); err != nil {
		t.Fatalf("publish empty resources: %v", err)
	}
	savedSnapshot, err := metaModule.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if savedSnapshot.Value.ResourceCatalog.Resources["admin:high-risk"].PermissionGroup != "admin:system:high-risk" || savedSnapshot.Value.ResourceCatalog.Resources["admin:high-risk:all"].PermissionScope != "*" {
		t.Fatal("saved associations were lost")
	}
	if len(savedSnapshot.Value.ResourceCatalog.Resources["admin:high-risk:all"].Operations) != 0 {
		t.Fatal("publication invented an operation")
	}
	if _, err := metaModule.Publish(t.Context(), input); !errors.Is(err, metadata.ErrVersionConflict) {
		t.Fatalf("stale version did not conflict: %v", err)
	}
}

func TestMetadataMonotonicRevisionOnScopeDeleteAndActionNameWrite(t *testing.T) {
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
	actions.SetDefinitionCatalog(metaModule)
	actions.SetNameLocalization(metaModule)
	metaModule.SetResourcePermissions(actions)
	metaModule.SetPermissionGroups(actions)

	initial, err := metaModule.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if initial.Revisions.Core != 1 {
		t.Fatalf("initial.Revisions.Core = %d, want 1", initial.Revisions.Core)
	}

	// Add a temporary unused scope, then remove it while updating a core field (group_defaults).
	withTemp := append(append([]localization.Scope{}, initial.Value.Scopes...), localization.Scope{Key: "temp", Enabled: false})
	initialRevs := initial.Revisions
	afterAdd, err := metaModule.Publish(t.Context(), metadata.PublishInput{
		ExpectedRevisions: &initialRevs,
		Scopes:            &withTemp,
	})
	if err != nil {
		t.Fatalf("publish adding temporary scope: %v", err)
	}
	remainingScopes := make([]localization.Scope, 0, len(afterAdd.Value.Scopes))
	for _, sc := range afterAdd.Value.Scopes {
		if sc.Key != "temp" {
			remainingScopes = append(remainingScopes, sc)
		}
	}
	tr := true
	addRevs := afterAdd.Revisions
	afterDelete, err := metaModule.Publish(t.Context(), metadata.PublishInput{
		ExpectedRevisions:  &addRevs,
		Scopes:             &remainingScopes,
		GroupDefaultsPatch: map[string]*bool{"admin:dashboard:overview": &tr},
	})
	if err != nil {
		t.Fatalf("publish deleting unused scope: %v", err)
	}
	if afterDelete.Revisions.Core != afterAdd.Revisions.Core+1 {
		t.Fatalf("core revision after scope delete + core update = %d, want %d", afterDelete.Revisions.Core, afterAdd.Revisions.Core+1)
	}
	if _, err := metaModule.Publish(t.Context(), metadata.PublishInput{
		ExpectedRevisions: &addRevs,
	}); !errors.Is(err, metadata.ErrVersionConflict) {
		t.Fatalf("stale expected_revisions was not rejected: %v", err)
	}

	// Scope-only toggle advances only that scope's revision and refreshes cleanly.
	toggledScopes := make([]localization.Scope, len(afterDelete.Value.Scopes))
	copy(toggledScopes, afterDelete.Value.Scopes)
	for i := range toggledScopes {
		if toggledScopes[i].Key == "mini" {
			toggledScopes[i].Enabled = !toggledScopes[i].Enabled
		}
	}
	deleteRevs := afterDelete.Revisions
	afterScopeOnly, err := metaModule.Publish(t.Context(), metadata.PublishInput{
		ExpectedRevisions: &deleteRevs,
		Scopes:            &toggledScopes,
	})
	if err != nil {
		t.Fatalf("publish scope-only toggle: %v", err)
	}
	if afterScopeOnly.Revisions.Scopes["mini"] != afterDelete.Revisions.Scopes["mini"]+1 {
		t.Fatalf("mini scope revision after toggle = %d, want %d", afterScopeOnly.Revisions.Scopes["mini"], afterDelete.Revisions.Scopes["mini"]+1)
	}
	if err := metaModule.RefreshLocalization(t.Context()); err != nil {
		t.Fatalf("RefreshLocalization fast path failed: %v", err)
	}

	// Updating an action's localized name via WriteActionNames advances that locale's revision.
	var actionID int64
	if err := store.DB.QueryRow(t.Context(), `SELECT id FROM t_action WHERE word = 'admin:read:system:user'`).Scan(&actionID); err != nil {
		t.Fatal(err)
	}
	updatedNames := map[string]string{"en-US": "Browse Users"}
	if _, err := actions.Update(t.Context(), actionID, action.UpdateActionInput{Names: updatedNames}); err != nil {
		t.Fatalf("action update names failed: %v", err)
	}
	afterActionName, err := metaModule.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if afterActionName.Revisions.Locales["en-US"] != afterScopeOnly.Revisions.Locales["en-US"]+1 {
		t.Fatalf("en-US locale revision after WriteActionNames = %d, want %d", afterActionName.Revisions.Locales["en-US"], afterScopeOnly.Revisions.Locales["en-US"]+1)
	}
}

func TestAuthSeedSelectionPostgres(t *testing.T) {
	t.Parallel()
	store := migrationDatabase(t)
	assertCounts := func(users, roles, groups, relations int) {
		t.Helper()
		var gotUsers, gotSecurities, gotRoles, gotGroups, gotRelations, statuses int
		err := store.DB.QueryRow(t.Context(), `SELECT
    (SELECT COUNT(*) FROM t_user), (SELECT COUNT(*) FROM t_user_security), (SELECT COUNT(*) FROM t_role),
    (SELECT COUNT(*) FROM t_user_group), (SELECT COUNT(*) FROM t_user_user_group_relation),
    (SELECT COUNT(*) FROM t_user_msg_status)`).Scan(&gotUsers, &gotSecurities, &gotRoles, &gotGroups, &gotRelations, &statuses)
		if err != nil || gotUsers != users || gotSecurities != users || gotRoles != roles || gotGroups != groups || gotRelations != relations || statuses != users {
			t.Fatalf("seed counts: users=%d securities=%d roles=%d groups=%d relations=%d statuses=%d err=%v", gotUsers, gotSecurities, gotRoles, gotGroups, gotRelations, statuses, err)
		}
	}
{{ if .Computed.only_super_final }}
	assertCounts(1, 1, 0, 0)
{{ else }}
	assertCounts(8, 5, 3, 3)
{{ end }}
	files, err := fs.Glob(migrationdb.SQLFiles, migrationdb.SQLRoot+"/*-05-auth-default-data.sql")
	if err != nil || len(files) != 1 {
		t.Fatal("auth seed migration lookup", files, err)
	}
	raw, err := migrationdb.SQLFiles.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	up, down, found := strings.Cut(string(raw), "-- +migrate Down")
	if !found {
		t.Fatal("auth seed migration missing Down")
	}
	// An unrelated sequence must not be reset by rolling back account seeds.
	if _, err := store.DB.Exec(t.Context(), `SELECT setval(pg_get_serial_sequence('t_msg', 'id'), 7, TRUE)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(t.Context(), down); err != nil {
		t.Fatal("roll back auth seeds", err)
	}
	assertCounts(0, 0, 0, 0)
	for _, table := range []string{"t_user", "t_role", "t_user_group", "t_msg"} {
		var lastValue int64
		var isCalled bool
		// Table names are fixed test constants.
		if err := store.DB.QueryRow(t.Context(), "SELECT last_value, is_called FROM "+table+"_id_seq").Scan(&lastValue, &isCalled); err != nil {
			t.Fatal(err)
		}
		wantValue, wantCalled := int64(1), false
		if table == "t_msg" {
			wantValue, wantCalled = 7, true
		}
		if lastValue != wantValue || isCalled != wantCalled {
			t.Fatalf("%s sequence after rollback = (%d, %t), want (%d, %t)", table, lastValue, isCalled, wantValue, wantCalled)
		}
	}
	if _, err := store.DB.Exec(t.Context(), up); err != nil {
		t.Fatal("restore auth seeds", err)
	}
{{ if .Computed.only_super_final }}
	assertCounts(1, 1, 0, 0)
{{ else }}
	assertCounts(8, 5, 3, 3)
{{ end }}
	for _, scope := range []string{"admin", "h5"} {
		var superHasAll bool
		if err := store.DB.QueryRow(t.Context(), `SELECT EXISTS (
    SELECT 1 FROM t_user u JOIN t_role r ON r.id = u.role_id
    JOIN t_role_action_relation ra ON ra.role_id = r.id
    JOIN t_action a ON a.id = ra.action_id
    WHERE u.username = 'super' AND r.word = 'super'
        AND a.scope = $1 AND a.config->>'permission_scope' = '*'
)`, scope).Scan(&superHasAll); err != nil || !superHasAll {
			t.Fatal("super lost its all permission for scope", scope, superHasAll, err)
		}
	}
	for _, test := range []struct {
		query string
		want  int
	}{
		{`INSERT INTO t_user (username, code) VALUES ('new-user', 'NEWUSER1') RETURNING id`, {{ if .Computed.only_super_final }}2{{ else }}9{{ end }}},
		{`INSERT INTO t_role (name, word) VALUES ('New role', 'new-role') RETURNING id`, {{ if .Computed.only_super_final }}2{{ else }}6{{ end }}},
		{`INSERT INTO t_user_group (name, word) VALUES ('New group', 'new-group') RETURNING id`, {{ if .Computed.only_super_final }}1{{ else }}4{{ end }}},
	} {
		var id int
		if err := store.DB.QueryRow(t.Context(), test.query).Scan(&id); err != nil || id != test.want {
			t.Fatalf("next seed id = %d, want %d: %v", id, test.want, err)
		}
	}
}

func TestResourcePermissionMigrationsAreReversible(t *testing.T) {
	t.Parallel()
	store := migrationDatabase(t)
	readCatalog := func() string {
		t.Helper()
		var value string
		if err := store.DB.QueryRow(t.Context(), `SELECT jsonb_build_object(
			'core', (SELECT jsonb_build_object('default_locale', default_locale, 'operations', operations, 'group_order', group_order, 'group_defaults', group_defaults, 'resource_catalog', resource_catalog) FROM t_system_metadata WHERE id = 1),
			'scopes', (SELECT jsonb_agg(jsonb_build_object('key', scope_key, 'enabled', enabled, 'sort', sort) ORDER BY sort, scope_key) FROM t_system_scope),
			'locales', (SELECT jsonb_agg(jsonb_build_object('tag', tag, 'name', name, 'enabled', enabled, 'sort', sort, 'messages', messages) ORDER BY sort, tag) FROM t_system_locale)
		)::text`).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	catalog := readCatalog()
	files, err := fs.Glob(migrationdb.SQLFiles, migrationdb.SQLRoot+"/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatal("migration lookup", err)
	}
	sqlPart := func(file string, down bool) string {
		t.Helper()
		raw, err := migrationdb.SQLFiles.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		up, undo, ok := strings.Cut(string(raw), "-- +migrate Down")
		if !ok {
			t.Fatal("missing Down", file)
		}
		if down {
			return undo
		}
		return up
	}
	if err := store.Tx(t.Context(), func(ctx context.Context) error {
		for i := len(files) - 1; i >= 0; i-- {
			if _, err := store.SQL(ctx).Exec(ctx, sqlPart(files[i], true)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("rollback auth migrations: %v", err)
	}
	var removed bool
	if err := store.SQL(t.Context()).QueryRow(t.Context(), `SELECT to_regclass('t_user') IS NULL AND to_regclass('t_user_security') IS NULL AND to_regclass('t_action') IS NULL AND to_regclass('t_dictionary') IS NULL`).Scan(&removed); err != nil || !removed {
		t.Fatalf("schema was not removed: %v", err)
	}
	if err := store.Tx(t.Context(), func(ctx context.Context) error {
		for _, file := range files {
			if _, err := store.SQL(ctx).Exec(ctx, sqlPart(file, false)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("reapply auth migrations: %v", err)
	}
	if readCatalog() != catalog {
		t.Fatal("reapplying the baseline changed the resource catalog")
	}
	var users, securities, actions int
	if err := store.SQL(t.Context()).QueryRow(t.Context(), `SELECT (SELECT COUNT(*) FROM t_user),(SELECT COUNT(*) FROM t_user_security),(SELECT COUNT(*) FROM t_action)`).Scan(&users, &securities, &actions); err != nil || users != {{ if .Computed.only_super_final }}1{{ else }}8{{ end }} || securities != users || actions != 72 {
		t.Fatalf("seed restoration: users=%d securities=%d actions=%d err=%v", users, securities, actions, err)
	}
}
