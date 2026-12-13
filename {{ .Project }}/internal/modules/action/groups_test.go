package action

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/i18n"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

func TestActionListGroups(t *testing.T) {
	t.Parallel()
	localizer := localization.New()
	m := &Module{catalogSource: localizer}
	ctx := t.Context()

	if _, err := m.ListGroups(ctx, strings.Repeat("x", 51)); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}

	result, err := m.ListGroups(ctx, "")
	if err != nil || result.Items == nil || len(result.Items) != 0 {
		t.Fatalf("empty catalog groups: %#v %v", result, err)
	}

	raw := `{"schema_version":2,"default_locale":"en-US","locales":[{"tag":"en-US","name":"English","enabled":true},{"tag":"zh-CN","name":"中文","enabled":true}],"group_order":["admin:system:user","admin:ghost:missing"],"messages":{"en-US":{"frontend":{"groups":{"admin:system:user":"User","admin:system:action":"Action","admin:order:refund":"Refund 100%_!"}}},"zh-CN":{"frontend":{"groups":{"admin:system:user":"用户"}}}}}`
	if err := localizer.Install([]byte(raw)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(localizer.Reset)

	spy := &detailCatalogSpy{CatalogSource: localizer}
	m.catalogSource = spy

	result, err = m.ListGroups(ctx, "")
	if err != nil || !reflect.DeepEqual(result.Items, []string{"admin:system:user", "admin:order:refund", "admin:system:action"}) {
		t.Fatalf("list groups: %#v %v", result, err)
	}
	if len(spy.selections) != 1 || !reflect.DeepEqual(spy.selections[0], []string{"frontend_messages", "group_order", "default_locale"}) {
		t.Fatalf("unexpected catalog selection: %#v", spy.selections)
	}

	result, err = m.ListGroups(ctx, " User ")
	if err != nil || !reflect.DeepEqual(result.Items, []string{"admin:system:user"}) {
		t.Fatalf("search groups by key: %#v %v", result, err)
	}

	result, err = m.ListGroups(ctx, "100%_!")
	if err != nil || !reflect.DeepEqual(result.Items, []string{"admin:order:refund"}) {
		t.Fatalf("search groups by literal characters: %#v %v", result, err)
	}

	manyGroups := make(map[string]string, 25)
	for i := 0; i < 25; i++ {
		manyGroups[fmt.Sprintf("admin:demo:g%02d", i)] = fmt.Sprintf("Group %02d", i)
	}
	manyRaw, err := json.Marshal(map[string]any{
		"schema_version": 2,
		"default_locale": "en-US",
		"locales":        []map[string]any{ {"tag": "en-US", "name": "English", "enabled": true}},
		"messages": map[string]any{
			"en-US": map[string]any{"frontend": map[string]any{"groups": manyGroups}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := localizer.Install(manyRaw); err != nil {
		t.Fatal(err)
	}
	result, err = m.ListGroups(ctx, "")
	if err != nil || len(result.Items) != maxActionGroupResults || result.Items[0] != "admin:demo:g00" || result.Items[19] != "admin:demo:g19" {
		t.Fatalf("capped groups: %#v %v", result, err)
	}

	m.catalogSource = nil
	if _, err := m.ListGroups(ctx, ""); err == nil {
		t.Fatal("expected unavailable catalog error")
	}
}

func TestActionListGroupsLocalizedSearch(t *testing.T) {
	t.Parallel()
	localizer := localization.New()
	installActionTestLabels(t, localizer)
	m := &Module{catalogSource: localizer}
	ctx := i18n.WithLocale(t.Context(), "zh-CN")
	groups, err := m.ListGroups(ctx, "消息")
	if err != nil || !reflect.DeepEqual(groups.Items, []string{"admin:demo:record"}) {
		t.Fatalf("groups=%+v err=%v", groups, err)
	}
	groups, err = m.ListGroups(i18n.WithLocale(t.Context(), "en-US"), "messages")
	if err != nil || !reflect.DeepEqual(groups.Items, []string{"admin:demo:record"}) {
		t.Fatalf("english groups=%+v err=%v", groups, err)
	}
}

func TestPermissionGroupMovesPreserveActionWordsAndRejectOccupiedRemoval(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearActions(t, store)
	ctx := t.Context()

	id := insertActionRow(t, store, "MOVE0001", "admin:system:old", "admin:read:system:keepword", `{"bindings":[]}`)

	allowed, err := m.ReconcilePermissionGroups(ctx, map[string]string{"admin:system:old": "admin:system:new"}, []string{"admin:system:unused"})
	if err != nil || !allowed {
		t.Fatalf("move: %v %v", allowed, err)
	}
	var gotGroup, gotWord string
	if err := store.DB.QueryRow(ctx, `SELECT action_group, word FROM t_action WHERE id = $1`, id).Scan(&gotGroup, &gotWord); err != nil {
		t.Fatal(err)
	}
	if gotGroup != "admin:system:new" || gotWord != "admin:read:system:keepword" {
		t.Fatalf("moved row: group=%q word=%q", gotGroup, gotWord)
	}

	if allowed, err := m.ReconcilePermissionGroups(ctx, nil, []string{"admin:system:new"}); err != nil || allowed {
		t.Fatalf("occupied removal: %v %v", allowed, err)
	}
	if allowed, err := m.ReconcilePermissionGroups(ctx, nil, nil); err != nil || !allowed {
		t.Fatalf("no-op: %v %v", allowed, err)
	}
	if _, err := newRawTestModule(t).ReconcilePermissionGroups(ctx, map[string]string{"admin:system:old": "admin:system:new"}, nil); err == nil {
		t.Fatal("expected error on empty schema")
	}
}

type groupControlPolicyStub struct {
	actionPolicy
	deny error
}

func (p groupControlPolicyStub) RequireActionGroupControlInScopes(context.Context, string, []string) error {
	return p.deny
}

type groupStorageStub struct {
	err       error
	refreshed int
}

func (s *groupStorageStub) WriteActionGroup(context.Context, GroupChange) (bool, error) {
	return s.err == nil, s.err
}

func (s *groupStorageStub) WriteActionGroupOrder(context.Context, GroupOrder) (bool, error) {
	return s.err == nil, s.err
}

func (s *groupStorageStub) RefreshActionGroups(context.Context) { s.refreshed++ }

func TestGroupManagementMutationsAndHTTP(t *testing.T) {
	t.Parallel()
	m, _ := newTestModule(t)
	ctx := t.Context()

	// Validation errors before policy/storage.
	for _, change := range []GroupChange{
		{Operation: "create", Word: "bad"},
		{Operation: "create", Word: "admin:test:one"},
		{Operation: "update", Word: "admin:test:one", OriginalWord: "mini:test:one", ExpectedNames: map[string]string{}},
		{Operation: "delete", Word: "admin:test:one"},
		{Operation: "unknown", Word: "admin:test:one"},
	} {
		if err := m.UpdateGroup(ctx, change); !errors.Is(err, ErrInvalid) {
			t.Fatalf("change %+v = %v, want ErrInvalid", change, err)
		}
	}
	if err := m.ReorderGroups(ctx, GroupOrder{}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}

	// Missing policy returns ErrPermissionGrantRequired; missing storage returns error.
	validCreate := GroupChange{Operation: "create", Word: "admin:test:one", Names: map[string]string{"en-US": "One"}}
	if err := m.UpdateGroup(ctx, validCreate); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("missing policy = %v", err)
	}
	m.SetPermissionAdministration(groupControlPolicyStub{actionPolicy: actionPolicy{allowed: true}})
	if err := m.UpdateGroup(ctx, validCreate); err == nil {
		t.Fatal("expected unavailable storage error")
	}

	storage := &groupStorageStub{}
	m.SetGroupStorage(storage)
	handler := m.HTTP()

	// Successful create, update, delete, reorder via HTTP.
	for _, tc := range []struct {
		path, body string
		want       int
	}{
		{"/group", `{"operation":"create","word":"admin:test:one","names":{"en-US":"One"}}`, http.StatusOK},
		{"/group", `{"operation":"update","word":"admin:test:two","original_word":"admin:test:one","names":{"en-US":"Two"},"expected_names":{"en-US":"One"}}`, http.StatusOK},
		{"/group", `{"operation":"delete","word":"admin:test:two","expected_names":{"en-US":"Two"}}`, http.StatusOK},
		{"/group/order", `{"order":["admin:system:user"],"expected_order":["admin:system:user"]}`, http.StatusOK},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodPatch, tc.path, strings.NewReader(tc.body)))
		if w.Code != tc.want {
			t.Fatalf("PATCH %s %s: %d %s", tc.path, tc.body, w.Code, w.Body.String())
		}
	}
	if storage.refreshed != 4 {
		t.Fatalf("refreshed = %d, want 4", storage.refreshed)
	}

	// Error status mapping: 409 conflict, 400 not empty, 500 unexpected, 403 policy denied.
	for _, tc := range []struct {
		err  error
		want int
	}{
		{ErrGroupConflict, http.StatusConflict},
		{ErrGroupNotEmpty, http.StatusBadRequest},
		{errors.New("db err"), http.StatusInternalServerError},
	} {
		storage.err = tc.err
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodPatch, "/group", strings.NewReader(`{"operation":"create","word":"admin:test:one","names":{"en-US":"One"}}`)))
		if w.Code != tc.want {
			t.Fatalf("err %v: got %d want %d", tc.err, w.Code, tc.want)
		}
	}
	storage.err = nil
	m.SetPermissionAdministration(groupControlPolicyStub{deny: authn.ErrPermissionGrantRequired})
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodPatch, "/group/order", strings.NewReader(`{"order":[],"expected_order":[]}`)))
	if w.Code != http.StatusForbidden {
		t.Fatalf("denied reorder: %d", w.Code)
	}
}
