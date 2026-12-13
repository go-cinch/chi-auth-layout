package action

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/i18n"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

func newTestModule(t *testing.T) (*Module, *db.Store) {
	t.Helper()
	store := dbtest.Open(t)
	return newModuleWithStore(t, store), store
}

func newRawTestModule(t *testing.T) *Module {
	t.Helper()
	return newModuleWithStore(t, dbtest.OpenRaw(t))
}

func newModuleWithStore(t *testing.T, store *db.Store) *Module {
	t.Helper()
	localizer := localization.New()
	installActionCatalog(t, localizer)
	installRegisteredGroups(t, localizer)
	limits, err := pagination.New(100, 100)
	if err != nil {
		t.Fatal(err)
	}
	module := New(store, limits, localizer)
	module.SetDefinitionCatalog(testDefinitionCatalog{localizer})
	return module
}

func installRegisteredGroups(t *testing.T, localizer *localization.Module) {
	t.Helper()
	catalog := localizer.Current()
	for tag, messages := range catalog.Messages {
		if messages.Frontend == nil {
			messages.Frontend = map[string]any{}
		}
		messages.Frontend["groups"] = map[string]any{"admin:demo:record": "Demo", "admin:system:user": "Users"}
		catalog.Messages[tag] = messages
	}
	raw, err := json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	if err := localizer.Install(raw); err != nil {
		t.Fatal(err)
	}
}

func clearActions(t *testing.T, store *db.Store) {
	t.Helper()
	dbtest.Exec(t, store, `DELETE FROM t_action`)
}

func insertActionRow(t *testing.T, store *db.Store, code, group, word, cfg string) int64 {
	t.Helper()
	var id int64
	if err := store.DB.QueryRow(t.Context(),
		`INSERT INTO t_action (code, action_group, word, config) VALUES ($1, $2, $3, $4::jsonb) RETURNING id`,
		code, group, word, cfg,
	).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

type nameLocalizationStub struct {
	written map[string]map[string]string
	deleted []string
	refresh int
}

func (s *nameLocalizationStub) WriteActionNames(_ context.Context, _, word string, names map[string]string) (bool, error) {
	if s.written == nil {
		s.written = map[string]map[string]string{}
	}
	s.written[word] = names
	return true, nil
}

func (s *nameLocalizationStub) DeleteActionNames(_ context.Context, words []string) (bool, error) {
	s.deleted = append(s.deleted, words...)
	return true, nil
}

func (s *nameLocalizationStub) RefreshActionNames(context.Context) { s.refresh++ }

func TestActionCRUD(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearActions(t, store)
	ctx := t.Context()

	if _, err := m.Get(ctx, 0); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.Get(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}

	for _, input := range []CreateActionInput{
		{},
		{Word: "demo.read"},
		{Word: "admin:all:system:all", Config: Config{Builtin: "all", UI: []UIBinding{}, Endpoints: []Endpoint{}}},
		{Word: "admin:read:demo:record", Config: Config{Bindings: &[]ResourceBinding{ {ResourceKey: "admin:demo:record", Operation: "read"}}, Endpoints: []Endpoint{ {Protocol: "http", Method: "GET", Path: "/user"}}}},
		{Word: "admin:read:demo:unreg", Group: "admin:unknown:group", Config: Config{Bindings: &[]ResourceBinding{ {ResourceKey: "admin:demo:record", Operation: "read"}}}},
	} {
		if _, err := m.Create(ctx, input); !errors.Is(err, ErrInvalid) {
			t.Fatalf("input %+v = %v, want ErrInvalid", input, err)
		}
	}

	namesStub := &nameLocalizationStub{}
	m.SetNameLocalization(namesStub)
	created, err := m.Create(ctx, CreateActionInput{
		Word:   " admin:read:demo:record ",
		Names:  map[string]string{"en-US": "Read Demo"},
		Config: Config{Bindings: &[]ResourceBinding{ {ResourceKey: "admin:demo:record", Operation: "read"}}},
	})
	if err != nil || created.ID <= 0 || len(created.Code) != 8 || created.Group != "admin:demo:record" || namesStub.refresh != 1 {
		t.Fatalf("create: %#v refresh=%d err=%v", created, namesStub.refresh, err)
	}

	got, err := m.Get(ctx, created.ID)
	if err != nil || got.ID != created.ID || got.Word != "admin:read:demo:record" {
		t.Fatalf("get: %#v %v", got, err)
	}

	// Duplicate word yields ErrConflict.
	if _, err := m.Create(ctx, CreateActionInput{
		Word:   "admin:read:demo:record",
		Config: Config{Bindings: &[]ResourceBinding{ {ResourceKey: "admin:system:user", Operation: "read"}}},
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate word = %v, want ErrConflict", err)
	}

	// Update validation and valid update.
	group := "admin:system:user"
	if _, err := m.Update(ctx, 0, UpdateActionInput{Group: &group}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.Update(ctx, created.ID, UpdateActionInput{}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	invalidWord := "demo.read"
	if _, err := m.Update(ctx, created.ID, UpdateActionInput{Word: &invalidWord}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.Update(ctx, 999999, UpdateActionInput{Group: &group}); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}

	renamedWord := "admin:read:demo:renamed"
	updated, err := m.Update(ctx, created.ID, UpdateActionInput{
		Group: &group,
		Word:  &renamedWord,
		Names: map[string]string{"en-US": "Read Renamed"},
	})
	if err != nil || updated.Group != group || updated.Word != renamedWord || namesStub.refresh != 2 {
		t.Fatalf("update: %#v refresh=%d err=%v", updated, namesStub.refresh, err)
	}

	// Delete validation, deduplication, name cleanup, and not found.
	if err := m.Delete(ctx); !errors.Is(err, ErrIDs) {
		t.Fatal(err)
	}
	second, err := m.Create(ctx, CreateActionInput{
		Word:   "admin:read:system:user",
		Group:  "admin:system:user",
		Config: Config{Bindings: &[]ResourceBinding{ {ResourceKey: "admin:system:user", Operation: "read", FeatureKeys: []string{"admin:system:user:query"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(ctx, created.ID, second.ID, created.ID); err != nil {
		t.Fatal(err)
	}
	if len(namesStub.deleted) != 2 || namesStub.refresh != 3 {
		t.Fatalf("delete names: deleted=%v refresh=%d", namesStub.deleted, namesStub.refresh)
	}
	if err := m.Delete(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestCreateAndUpdateRejectIdenticalPermissions(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearActions(t, store)
	ctx := t.Context()

	origBindings := []ResourceBinding{
		{ResourceKey: "admin:system:user", Operation: "read", FeatureKeys: []string{"admin:system:user:detail", "admin:system:user:query"}},
	}
	first, err := m.Create(ctx, CreateActionInput{
		Word:   "admin:read:demo:original",
		Group:  "admin:system:user",
		Config: Config{Bindings: &origBindings},
	})
	if err != nil {
		t.Fatal(err)
	}

	dupBindings := []ResourceBinding{
		{ResourceKey: "admin:system:user", Operation: "read", FeatureKeys: []string{"admin:system:user:query", "admin:system:user:detail"}},
	}
	if _, err := m.Create(ctx, CreateActionInput{
		Word:   "admin:read:demo:duplicate",
		Group:  "admin:system:user",
		Config: Config{Bindings: &dupBindings},
	}); !errors.Is(err, ErrPermissionConflict) {
		t.Fatalf("create duplicate = %v, want ErrPermissionConflict", err)
	}

	second, err := m.Create(ctx, CreateActionInput{
		Word:   "admin:read:demo:record",
		Group:  "admin:demo:record",
		Config: Config{Bindings: &[]ResourceBinding{ {ResourceKey: "admin:demo:record", Operation: "read"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Bindings: &dupBindings}
	if _, err := m.Update(ctx, second.ID, UpdateActionInput{Config: &cfg}); !errors.Is(err, ErrPermissionConflict) {
		t.Fatalf("update duplicate = %v, want ErrPermissionConflict", err)
	}
	// Updating the original action's own group keeps its own permissions valid.
	sameGroup := "admin:demo:record"
	if _, err := m.Update(ctx, first.ID, UpdateActionInput{Group: &sameGroup}); err != nil {
		t.Fatalf("update self = %v", err)
	}
}

func TestActionListAndLookup(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearActions(t, store)
	ctx := t.Context()

	insertActionRow(t, store, "AAAAAAAA", "admin:demo:record", "admin:read:demo:first", `{"bindings":[{"resource_key":"admin:demo:record","operation":"read","feature_keys":null}]}`)
	insertActionRow(t, store, "BBBBBBBB", "admin:system:user", "admin:read:system:second", `{"bindings":[{"resource_key":"admin:system:user","operation":"read","feature_keys":["admin:system:user:query"]}]}`)

	byGroup, err := m.List(ctx, ListActionsInput{Group: "demo"})
	if err != nil || byGroup.Total != 1 || len(byGroup.Items) != 1 || byGroup.Items[0].Code != "AAAAAAAA" {
		t.Fatalf("list by group: %#v %v", byGroup, err)
	}
	size := int32(10)
	byGroups, err := m.List(ctx, ListActionsInput{Group: "demo, system, demo", PageSize: &size})
	if err != nil || byGroups.Total != 2 {
		t.Fatalf("list by multi groups: %#v %v", byGroups, err)
	}
	byCodes, err := m.List(ctx, ListActionsInput{Code: " AAAAAAAA, BBBBBBBB,AAAAAAAA ", PageSize: &size})
	if err != nil || byCodes.Total != 2 || len(byCodes.Items) != 2 {
		t.Fatalf("list by codes: %#v %v", byCodes, err)
	}
	bySingleCode, err := m.List(ctx, ListActionsInput{Code: "BBBB"})
	if err != nil || bySingleCode.Total != 1 || bySingleCode.Items[0].Code != "BBBBBBBB" {
		t.Fatalf("list by single code: %#v %v", bySingleCode, err)
	}
	byExact, err := m.List(ctx, ListActionsInput{GroupsExact: []string{"admin:system:user"}, Scope: "admin"})
	if err != nil || byExact.Total != 1 || byExact.Items[0].Code != "BBBBBBBB" {
		t.Fatalf("list by exact group: %#v %v", byExact, err)
	}

	invalid := int32(0)
	outOfRange, err := m.List(ctx, ListActionsInput{Page: &invalid})
	if err != nil || len(outOfRange.Items) != 0 || outOfRange.Page != 0 {
		t.Fatalf("out of range: %#v %v", outOfRange, err)
	}
	if _, err := m.List(ctx, ListActionsInput{Q: "bad\x00q"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("NUL q: %v", err)
	}
	if _, err := m.List(ctx, ListActionsInput{GroupsExact: []string{"bad\x00g"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("NUL group: %v", err)
	}

	items, err := m.Lookup(ctx, store.DB, []string{"BBBBBBBB", "AAAAAAAA", "BBBBBBBB"})
	if err != nil || len(items) != 2 || items[0].Code != "BBBBBBBB" || items[1].Code != "AAAAAAAA" {
		t.Fatalf("lookup: %#v %v", items, err)
	}
	if empty, err := m.Lookup(ctx, store.DB, nil); err != nil || len(empty) != 0 {
		t.Fatalf("empty lookup: %#v %v", empty, err)
	}
	if _, err := m.ValidateCodes(ctx, store.DB, []string{"BBBBBBBB", "AAAAAAAA"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ValidateCodes(ctx, store.DB, []string{"MISSING1"}); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if got := NormalizeCodes(strings.Split(" A, B, A, ", ",")); len(got) != 2 || got[0] != "A" {
		t.Fatalf("codes: %#v", got)
	}
}

func TestActionErrorsAndHelpers(t *testing.T) {
	t.Parallel()
	if got := like("a%b_c!"); got != "%a!%b!_c!!%" {
		t.Fatal(got)
	}
	if _, err := normalizeIDs([]int64{0}); !errors.Is(err, ErrIDs) {
		t.Fatal(err)
	}
	if !errors.Is(mapWriteError(&pgconn.PgError{Code: "23505"}), ErrConflict) {
		t.Fatal("unique error not mapped")
	}
	if !errors.Is(mapWriteError(&pgconn.PgError{Code: "23514"}), ErrInvalid) {
		t.Fatal("check error not mapped")
	}
	original := errors.New("database")
	if !errors.Is(mapWriteError(original), original) {
		t.Fatal("unexpected error mapping")
	}
}

func installActionTestLabels(t *testing.T, localizer *localization.Module) {
	t.Helper()
	if err := localizer.Install([]byte(`{"schema_version":2,"default_locale":"en-US","locales":[{"tag":"en-US","name":"English","enabled":true},{"tag":"zh-CN","name":"中文","enabled":true}],"messages":{"en-US":{"frontend":{"actions":{"admin:read:demo:record":"View message","admin:update:demo:record":"Send message"},"groups":{"admin:demo:record":"Messages"}}},"zh-CN":{"frontend":{"actions":{"admin:read:demo:record":"查看消息"},"groups":{"admin:demo:record":"消息"}}}}}`)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(localizer.Reset)
}

func TestActionLocalizedNameAndSearch(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearActions(t, store)
	localizer := m.catalogSource.(*localization.Module)
	installActionTestLabels(t, localizer)

	id1 := insertActionRow(t, store, "ABCDEFGH", "admin:demo:record", "admin:read:demo:record", `{"bindings":[{"resource_key":"admin:demo:record","operation":"read","feature_keys":null}]}`)
	insertActionRow(t, store, "IJKLMNOP", "admin:demo:record", "admin:update:demo:record", `{"bindings":[{"resource_key":"admin:demo:record","operation":"read","feature_keys":null}]}`)

	ctx := i18n.WithLocale(t.Context(), "zh-CN")
	result, err := m.List(ctx, ListActionsInput{Q: "查看"})
	if err != nil || result.Total != 1 || len(result.Items) != 1 || result.Items[0].Name != "查看消息" {
		t.Fatalf("localized list=%+v err=%v", result, err)
	}
	got, err := m.Get(ctx, id1)
	if err != nil || got.Name != "查看消息" {
		t.Fatalf("localized detail=%+v err=%v", got, err)
	}
	values, err := m.Lookup(ctx, store.DB, []string{"ABCDEFGH"})
	if err != nil || len(values) != 1 || values[0].Name != "查看消息" {
		t.Fatalf("localized association=%+v err=%v", values, err)
	}
	summaries, err := m.LookupSummaries(ctx, store.DB, []string{"ABCDEFGH"})
	if err != nil || summaries["ABCDEFGH"].Name != "查看消息" {
		t.Fatalf("localized summary=%+v err=%v", summaries, err)
	}
	// Name-only projections load binding identities without mapping expansion.
	size := int32(10)
	enResult, err := m.List(i18n.WithLocale(ctx, "en-US"), ListActionsInput{Q: "message", PageSize: &size, Fields: report.Fields{"name"}})
	if err != nil || enResult.Total != 2 {
		t.Fatalf("localized sparse list=%+v err=%v", enResult, err)
	}
}

func TestLocalizedGroupAndNameFilters(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearActions(t, store)
	localizer := m.catalogSource.(*localization.Module)
	installActionTestLabels(t, localizer)
	insertActionRow(t, store, "ABCDEFGH", "admin:demo:record", "admin:read:demo:record", `{"bindings":[]}`)

	ctx := i18n.WithLocale(t.Context(), "zh-CN")
	res, err := m.List(ctx, ListActionsInput{Group: "消息"})
	if err != nil || res.Total != 1 {
		t.Fatalf("localized group filter: %+v %v", res, err)
	}
	byName, err := m.List(ctx, ListActionsInput{Name: "查看"})
	if err != nil || byName.Total != 1 {
		t.Fatalf("localized name filter: %+v %v", byName, err)
	}

	labels := localizer.Current().Labels("zh-CN", "actions")
	where, args := actionFilters(ListActionsInput{Name: "查看", GroupsExact: []string{"admin:demo:record"}}, labels, nil)
	if !strings.Contains(where, "AND NOT (word = ANY") || !strings.Contains(where, "OR word = ANY") || !strings.Contains(where, "scope = ANY(ARRAY(SELECT DISTINCT SPLIT_PART(g, ':', 1) FROM UNNEST($4::text[]) AS g)) AND action_group = ANY($4)") || len(args) != 4 {
		t.Fatalf("where=%s args=%v", where, args)
	}
	multiWhere, multiArgs := actionFilters(ListActionsInput{GroupsExact: []string{"admin:system:user", "admin:system:role", "h5:system:user"}}, nil, nil)
	if !strings.Contains(multiWhere, "scope = ANY(ARRAY(SELECT DISTINCT SPLIT_PART(g, ':', 1) FROM UNNEST($1::text[]) AS g)) AND action_group = ANY($1)") || len(multiArgs) != 1 {
		t.Fatalf("multiWhere=%s args=%v", multiWhere, multiArgs)
	}
	scopedWhere, scopedArgs := actionFilters(ListActionsInput{Scope: "admin", GroupsExact: []string{"admin:demo:record"}}, nil, nil)
	if !strings.Contains(scopedWhere, "scope = $1") || strings.Contains(scopedWhere, "SPLIT_PART") || len(scopedArgs) != 2 {
		t.Fatalf("scopedWhere=%s args=%v", scopedWhere, scopedArgs)
	}
	// A locale with a missing translation inherits the default locale label.
	action := Action{Word: "admin:update:demo:record"}
	action.localizeName(localizer.Current(), "zh-CN")
	if action.Name != "Send message" {
		t.Fatal(action.Name)
	}
	if got := matchingLabelWords(map[string]string{"word": "Literal 100%_!"}, "100%_!"); len(got) != 1 {
		t.Fatal(got)
	}
}

type actionPolicy struct {
	allowed    bool
	manageable map[int64]bool
}

type delegatedActionPolicy struct{ publish bool }

func (delegatedActionPolicy) RequireAllPermissions(context.Context) error {
	return authn.ErrPermissionAdministrationRequired
}

func (p delegatedActionPolicy) RequireCatalogAdministration(context.Context) error {
	if p.publish {
		return nil
	}
	return authn.ErrPermissionAdministrationRequired
}

func (p delegatedActionPolicy) RequireActionDeleteAllowed(context.Context, []int64, localization.Catalog) error {
	if p.publish {
		return nil
	}
	return authn.ErrPermissionAdministrationRequired
}

func (delegatedActionPolicy) RequirePermissionEndpoint(context.Context, string, string) error {
	return nil
}

func (delegatedActionPolicy) RequirePermissionOperation(context.Context, string, string) error {
	return nil
}

func (p actionPolicy) RequireAllPermissions(context.Context) error {
	if !p.allowed {
		return authn.ErrPermissionAdministrationRequired
	}
	return nil
}

func (p actionPolicy) RequireActionDeleteAllowed(context.Context, []int64, localization.Catalog) error {
	if !p.allowed {
		return authn.ErrPermissionAdministrationRequired
	}
	return nil
}

func (p actionPolicy) RequirePermissionEndpoint(ctx context.Context, _, _ string) error {
	return p.RequireAllPermissions(ctx)
}

func (p actionPolicy) RequirePermissionOperation(ctx context.Context, _, _ string) error {
	return p.RequireAllPermissions(ctx)
}

func (p actionPolicy) ManageableUsers(context.Context, []int64) (map[int64]bool, error) {
	return nil, nil
}

func (p actionPolicy) ManageableRoles(context.Context, []int64) (map[int64]bool, error) {
	return nil, nil
}

func (p actionPolicy) ManageableUserGroups(context.Context, []int64) (map[int64]bool, error) {
	return nil, nil
}

func (p actionPolicy) ManageableActions(_ context.Context, ids []int64) (map[int64]bool, error) {
	if p.manageable == nil {
		return nil, nil
	}
	result := make(map[int64]bool, len(ids))
	for _, id := range ids {
		result[id] = p.manageable[id]
	}
	return result, nil
}

func authenticatedContext(t *testing.T) context.Context {
	t.Helper()
	mgr, err := authn.New("test", "0123456789abcdef0123456789abcdef", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := mgr.Issue(authn.Identity{
		UserID:            1,
		Username:          "super",
		Code:              "SUPER001",
		CredentialVersion: 1,
		Methods:           authn.Methods{Primary: authn.Password},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := mgr.AuthenticateBearer(t.Context(), "Bearer "+token)
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestDelegatedDeletionRespectsDeletePolicy(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name            string
		publish, denied bool
	}{
		{"denied by delete policy", false, true},
		{"allowed by delete policy", true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			m, store := newTestModule(t)
			clearActions(t, store)
			id := insertActionRow(t, store, "DELACT01", "admin:demo:record", "admin:read:demo:del", `{"bindings":[]}`)
			m.SetPermissionAdministration(delegatedActionPolicy{publish: test.publish})
			err := m.Delete(t.Context(), id)
			if test.denied && !errors.Is(err, authn.ErrPermissionAdministrationRequired) || !test.denied && err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestGrantManagerCannotEditReservedDefinitions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, code, word, config string
	}{
		{"wildcard", "WILD0001", "admin:all:system:all", `{"bindings":[{"resource_key":"admin:high-risk:all","operation":"*","feature_keys":[]}],"permission_scope":"*"}`},
		{"default", "DEFT0001", "admin:default:system:general", `{"builtin":"default","resource_keys":[]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, store := newTestModule(t)
			clearActions(t, store)
			id := insertActionRow(t, store, tc.code, "admin:system:general", tc.word, tc.config)
			m.SetPermissionAdministration(delegatedActionPolicy{})
			if _, err := m.Update(t.Context(), id, UpdateActionInput{Word: &tc.word}); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
				t.Fatal(err)
			}
		})
	}
}

func TestActionDefinitionPolicyAndManageable(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearActions(t, store)
	ctx := t.Context()

	id := insertActionRow(t, store, "POLACT01", "admin:demo:record", "admin:read:demo:pol", `{"bindings":[{"resource_key":"admin:demo:record","operation":"read","feature_keys":null}]}`)

	m.SetPermissionAdministration(actionPolicy{})
	for _, operation := range []func() error{
		func() error {
			_, err := m.Create(ctx, CreateActionInput{Word: "admin:read:demo:record", Config: Config{Bindings: &[]ResourceBinding{ {ResourceKey: "admin:demo:record", Operation: "read"}}}})
			return err
		},
		func() error {
			group := "admin:demo:record"
			_, err := m.Update(ctx, id, UpdateActionInput{Group: &group})
			return err
		},
		func() error { return m.Delete(ctx, id) },
	} {
		if err := operation(); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
			t.Fatal(err)
		}
	}

	// Manageable enrichment on Get, GetSelected, and List.
	authCtx := authenticatedContext(t)
	m.SetPermissionAdministration(actionPolicy{allowed: true, manageable: map[int64]bool{id: true}})
	got, err := m.Get(authCtx, id)
	if err != nil || got.Manageable == nil || !*got.Manageable {
		t.Fatalf("get manageable: %#v %v", got, err)
	}
	sel, err := m.GetSelected(authCtx, id, report.Fields{"manageable"})
	if err != nil || sel.Manageable == nil || !*sel.Manageable {
		t.Fatalf("get selected manageable: %#v %v", sel, err)
	}
	listed, err := m.List(authCtx, ListActionsInput{Fields: report.Fields{"manageable"}})
	if err != nil || len(listed.Items) != 1 || listed.Items[0].Manageable == nil || !*listed.Items[0].Manageable {
		t.Fatalf("list manageable: %#v %v", listed, err)
	}

	if err := m.Delete(ctx, id); err != nil {
		t.Fatal(err)
	}
}

type testDefinitionCatalog struct{ source *localization.Module }

func (s testDefinitionCatalog) ActionCatalog(context.Context) (localization.Catalog, error) {
	return s.source.Current(), nil
}
