package action

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pashagolub/pgxmock/v5"
	"{{ .Computed.module_name_final }}/internal/modules/localization"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/i18n"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/infra/db"
)

var actionTestTime = time.Date(2026, 9, 18, 3, 0, 0, 123000000, time.UTC).UnixMilli()

func newTestModule(t *testing.T) (*Module, pgxmock.PgxPoolIface) {
	localizer := localization.New()
	installActionCatalog(t, localizer)
	t.Helper()
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
		mock.Close()
	})
	limits, err := pagination.New(100, 100)
	if err != nil {
		t.Fatal(err)
	}
	module := New(&db.Store{DB: mock}, limits, localizer)
	module.SetDefinitionCatalog(testDefinitionCatalog{localizer})
	return module, mock
}

func actionRows(id int64, code, name string) *pgxmock.Rows {
	return actionRowsWithGroup(id, code, name, "Demo")
}

func actionRowsWithGroup(id int64, code, name, group string) *pgxmock.Rows {
	return pgxmock.NewRows([]string{"id", "created_at", "updated_at", "code", "action_group", "word", "scope", "config"}).AddRow(id, actionTestTime, actionTestTime, code, group, "admin:read:demo:record", "admin", `{"bindings":[{"resource_key":"admin:demo:record","operation":"read","feature_keys":null}],"feature_keys":null,"ui":[],"endpoints":[]}`)
}

func expectActionGet(mock pgxmock.PgxPoolIface, id int64, code, name string) {
	mock.ExpectQuery("SELECT .* FROM t_action WHERE id").WithArgs(id).WillReturnRows(actionRows(id, code, name))
}

func TestActionCRUD(t *testing.T) {
	localizer := localization.New()
	m, mock := newTestModule(t)
	localizer = m.catalogSource.(*localization.Module)
	ctx := context.Background()
	if _, err := m.Get(ctx, 0); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	mock.ExpectQuery("SELECT .* FROM t_action WHERE id").WithArgs(int64(99)).WillReturnError(pgx.ErrNoRows)
	if _, err := m.Get(ctx, 99); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	expectActionGet(mock, 1, "ABCDEFGH", "Demo")
	value, err := m.Get(ctx, 1)
	if err != nil || value.ID != 1 || value.CreatedAt != actionTestTime {
		t.Fatalf("get: %#v %v", value, err)
	}
	for _, input := range []CreateActionInput{
		{}, {Word: "demo.read"}, {Word: "admin:all:system:all", Config: Config{Builtin: "all", UI: []UIBinding{}, Endpoints: []Endpoint{}}}} {
		if _, err := m.Create(ctx, input); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(permissionMutationLockSQL)).WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	expectRegisteredActionCatalog(t, mock, localizer)
	mock.ExpectQuery("SELECT code, word, config").WithArgs([]string{"admin"}).
		WillReturnRows(pgxmock.NewRows([]string{"code", "word", "config"}))
	mock.ExpectQuery("SELECT nextval").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(24))
	for _, count := range []int64{0, 1} {
		mock.ExpectExec("INSERT INTO t_action").WithArgs(int64(24), pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg(), "admin:demo:record", "admin:read:demo:record", `{"bindings":[{"resource_key":"admin:demo:record","operation":"read","feature_keys":null}],"feature_keys":null,"ui":[],"endpoints":[]}`).WillReturnResult(pgxmock.NewResult("EXEC", count))
	}
	expectActionGet(mock, 24, "ABCDEFGH", "Demo")
	mock.ExpectCommit()
	value, err = m.Create(ctx, CreateActionInput{Word: " admin:read:demo:record ", Config: Config{ResourceKey: "admin:demo:record", Operation: "read", UI: []UIBinding{}, Endpoints: []Endpoint{}}})
	if err != nil || value.Code != "ABCDEFGH" {
		t.Fatalf("create: %#v %v", value, err)
	}
	group := "admin:demo:record"
	if _, err := m.Update(ctx, 0, UpdateActionInput{Group: &group}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.Update(ctx, 1, UpdateActionInput{}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	invalidWord := "demo.read"
	if _, err := m.Update(ctx, 1, UpdateActionInput{Word: &invalidWord}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	mock.ExpectBegin()
	expectActionGet(mock, 1, "ABCDEFGH", "Demo")
	expectRegisteredActionCatalog(t, mock, localizer)
	mock.ExpectExec("UPDATE t_action SET action_group").WithArgs(group, "admin:read:demo:record", `{"bindings":[{"resource_key":"admin:demo:record","operation":"read","feature_keys":null}],"feature_keys":null,"ui":[],"endpoints":[]}`, pgxmock.AnyArg(), int64(1)).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	expectActionGet(mock, 1, "ABCDEFGH", "Demo")
	mock.ExpectCommit()
	if _, err := m.Update(ctx, 1, UpdateActionInput{Group: &group}); err != nil {
		t.Fatal(err)
	}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM t_action WHERE id").WithArgs(int64(99)).WillReturnError(pgx.ErrNoRows)
	mock.ExpectRollback()
	if _, err := m.Update(ctx, 99, UpdateActionInput{Group: &group}); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if err := m.Delete(ctx); !errors.Is(err, ErrIDs) {
		t.Fatal(err)
	}
	mock.ExpectQuery(regexp.QuoteMeta(deleteAssignedActionsSQL)).WithArgs([]int64{1, 2}, pgxmock.AnyArg()).WillReturnRows(pgxmock.NewRows([]string{"count"}).AddRow(2))
	if err := m.Delete(ctx, 1, 2, 1); err != nil {
		t.Fatal(err)
	}
	mock.ExpectQuery(regexp.QuoteMeta(deleteAssignedActionsSQL)).WithArgs([]int64{99}, pgxmock.AnyArg()).WillReturnRows(pgxmock.NewRows([]string{"count"}).AddRow(0))
	if err := m.Delete(ctx, 99); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestCreateRejectsIdenticalPermissions(t *testing.T) {
	m, mock := newTestModule(t)
	ctx := t.Context()
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(permissionMutationLockSQL)).WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	expectRegisteredActionCatalog(t, mock, m.catalogSource.(*localization.Module))
	mock.ExpectQuery("SELECT code, word, config").WithArgs([]string{"admin"}).
		WillReturnRows(pgxmock.NewRows([]string{"code", "word", "config"}).AddRow(
			"ABCDEFGH",
			"admin:read:demo:original",
			`{"bindings":[{"resource_key":"admin:system:user","operation":"read","feature_keys":["admin:system:user:detail","admin:system:user:query"]}]}`,
		))
	mock.ExpectRollback()
	bindings := []ResourceBinding{
		{ResourceKey: "admin:system:user", Operation: "read", FeatureKeys: []string{"admin:system:user:query", "admin:system:user:detail"}},
	}
	_, err := m.Create(ctx, CreateActionInput{
		Word:   "admin:read:demo:duplicate",
		Group:  "admin:system:user",
		Config: Config{Bindings: &bindings, UI: []UIBinding{}, Endpoints: []Endpoint{}},
	})
	if !errors.Is(err, ErrPermissionConflict) {
		t.Fatalf("create duplicate: %v", err)
	}
}

func TestActionListAndLookup(t *testing.T) {
	m, mock := newTestModule(t)
	ctx := context.Background()
	mock.ExpectQuery("SELECT COUNT.*FROM t_action WHERE").WithArgs("%Demo%").WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(1))
	mock.ExpectQuery("SELECT .* FROM t_action WHERE").WithArgs("%Demo%", int32(1), int64(0)).WillReturnRows(actionRows(1, "ABCDEFGH", "Demo"))
	result, err := m.List(ctx, ListActionsInput{Group: "Demo"})
	if err != nil || result.Total != 1 || len(result.Items) != 1 {
		t.Fatalf("list: %#v %v", result, err)
	}
	groups := []string{"%Demo%", "%Admin%"}
	mock.ExpectQuery("SELECT COUNT.*FROM t_action WHERE.*unnest").WithArgs(groups).WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(0))
	result, err = m.List(ctx, ListActionsInput{Group: "Demo, Admin, demo"})
	if err != nil || result.Total != 0 {
		t.Fatalf("list by groups: %#v %v", result, err)
	}
	mock.ExpectQuery("SELECT word, config FROM t_action").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"word", "config"}))
	result, err = m.List(ctx, ListActionsInput{Resource: "GET|/user,POST|/role"})
	if err != nil || result.Total != 0 {
		t.Fatalf("list by resources: %#v %v", result, err)
	}
	mock.ExpectQuery("SELECT word, config FROM t_action").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"word", "config"}))
	result, err = m.List(ctx, ListActionsInput{Menu: "/system/user,/system/role", Button: "system.user.read,system.role.read"})
	if err != nil || result.Total != 0 {
		t.Fatalf("list by menus and buttons: %#v %v", result, err)
	}

	codes := []string{"ABCDEFGH", "IJKLMNOP"}
	mock.ExpectQuery("SELECT COUNT.*FROM t_action WHERE code = ANY").WithArgs(codes).WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(2))
	mock.ExpectQuery("SELECT .* FROM t_action WHERE code = ANY").WithArgs(codes, int32(1), int64(0)).WillReturnRows(
		actionRows(1, "ABCDEFGH", "A").AddRow(2, actionTestTime, actionTestTime, "IJKLMNOP", "Demo", "admin:read:demo:second", "admin", `{"bindings":[{"resource_key":"admin:demo:record","operation":"read","feature_keys":null}],"feature_keys":null,"ui":[],"endpoints":[]}`),
	)
	result, err = m.List(ctx, ListActionsInput{Code: " ABCDEFGH, IJKLMNOP,ABCDEFGH "})
	if err != nil || result.Total != 2 || len(result.Items) != 2 {
		t.Fatalf("list by codes: %#v %v", result, err)
	}

	invalid := int32(0)
	result, err = m.List(ctx, ListActionsInput{Page: &invalid})
	if err != nil || len(result.Items) != 0 || result.Page != 0 {
		t.Fatalf("out of range: %#v %v", result, err)
	}

	mock.ExpectQuery("SELECT .* FROM t_action WHERE code").WithArgs([]string{"BBBBBBBB", "AAAAAAAA"}).WillReturnRows(
		actionRows(1, "AAAAAAAA", "A").AddRow(2, actionTestTime, actionTestTime, "BBBBBBBB", "Demo", "admin:read:demo:second", "admin", `{"bindings":[{"resource_key":"admin:demo:record","operation":"read","feature_keys":null}],"feature_keys":null,"ui":[],"endpoints":[]}`),
	)
	items, err := m.Lookup(ctx, m.store.DB, []string{"BBBBBBBB", "AAAAAAAA", "BBBBBBBB"})
	if err != nil || len(items) != 2 || items[0].Code != "BBBBBBBB" {
		t.Fatalf("lookup: %#v %v", items, err)
	}
	mock.ExpectQuery("SELECT .* FROM t_action WHERE code").WithArgs([]string{"BBBBBBBB", "AAAAAAAA"}).WillReturnRows(
		actionRows(1, "AAAAAAAA", "A").AddRow(2, actionTestTime, actionTestTime, "BBBBBBBB", "Demo", "admin:read:demo:second", "admin", `{"bindings":[{"resource_key":"admin:demo:record","operation":"read","feature_keys":null}],"feature_keys":null,"ui":[],"endpoints":[]}`),
	)
	if _, err := m.ValidateCodes(ctx, m.store.DB, []string{"BBBBBBBB", "AAAAAAAA"}); err != nil {
		t.Fatal(err)
	}
	if got := m.SplitCodes(" A, B, A, "); len(got) != 2 || got[0] != "A" {
		t.Fatalf("codes: %#v", got)
	}
}

func TestActionErrorsAndHelpers(t *testing.T) {
	if got := like("a%b_c!"); got != "%a!%b!_c!!%" {
		t.Fatal(got)
	}
	if _, err := normalizeIDs([]int64{0}); !errors.Is(err, ErrIDs) {
		t.Fatal(err)
	}
	if !errors.Is(mapWriteError(&pgconn.PgError{Code: "23505"}), ErrConflict) {
		t.Fatal("unique error not mapped")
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
	localizer := localization.New()
	m, mock := newTestModule(t)
	localizer = m.catalogSource.(*localization.Module)
	installActionTestLabels(t, localizer)
	ctx := i18n.WithLocale(t.Context(), "zh-CN")
	expectedWords := []string{"admin:read:demo:record"}
	mock.ExpectQuery("SELECT word, config - 'ui' - 'endpoints' FROM t_action").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"word", "config"}).AddRow("admin:read:demo:record", `{}`).AddRow("admin:update:demo:record", `{}`))
	mock.ExpectQuery("SELECT COUNT.*word = ANY").WithArgs("%查看%", expectedWords).WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(1))
	mock.ExpectQuery("SELECT .* FROM t_action WHERE.*word = ANY").WithArgs("%查看%", expectedWords, int32(1), int64(0)).WillReturnRows(actionRows(1, "ABCDEFGH", "ignored"))
	result, err := m.List(ctx, ListActionsInput{Q: "查看"})
	if err != nil || len(result.Items) != 1 || result.Items[0].Name != "查看消息" {
		t.Fatalf("localized list=%+v err=%v", result, err)
	}
	expectActionGet(mock, 1, "ABCDEFGH", "ignored")
	got, err := m.Get(ctx, 1)
	if err != nil || got.Name != "查看消息" {
		t.Fatalf("localized detail=%+v err=%v", got, err)
	}
	mock.ExpectQuery("SELECT .* FROM t_action WHERE code").WithArgs([]string{"ABCDEFGH"}).WillReturnRows(actionRows(1, "ABCDEFGH", "ignored"))
	values, err := m.Lookup(ctx, m.store.DB, []string{"ABCDEFGH"})
	if err != nil || values[0].Name != "查看消息" {
		t.Fatalf("localized association=%+v err=%v", values, err)
	}
	mock.ExpectQuery("SELECT code, word, action_group, config - 'ui' - 'endpoints'").WithArgs([]string{"ABCDEFGH"}).WillReturnRows(pgxmock.NewRows([]string{"code", "word", "action_group", "config"}).AddRow("ABCDEFGH", "admin:read:demo:record", "admin:demo:record", `{}`))
	summaries, err := m.LookupSummaries(ctx, m.store.DB, []string{"ABCDEFGH"})
	if err != nil || summaries["ABCDEFGH"].Name != "查看消息" {
		t.Fatalf("localized summary=%+v err=%v", summaries, err)
	}
	// Name-only projections load binding identities without mapping expansion.
	mock.ExpectQuery("SELECT word, config - 'ui' - 'endpoints' FROM t_action").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"word", "config"}).AddRow("admin:read:demo:record", `{}`).AddRow("admin:update:demo:record", `{}`))
	mock.ExpectQuery("SELECT COUNT.*word = ANY").WithArgs("%message%", []string{"admin:read:demo:record", "admin:update:demo:record"}).WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(1))
	mock.ExpectQuery("SELECT word, config - 'ui' - 'endpoints' FROM t_action WHERE").WithArgs("%message%", []string{"admin:read:demo:record", "admin:update:demo:record"}, int32(1), int64(0)).WillReturnRows(pgxmock.NewRows([]string{"word", "config"}).AddRow("admin:read:demo:record", `{}`))
	result, err = m.List(i18n.WithLocale(ctx, "en-US"), ListActionsInput{Q: "message", Fields: report.Fields{"name"}})
	if err != nil || result.Items[0].Name != "View message" {
		t.Fatalf("localized sparse list=%+v err=%v", result, err)
	}
}

func TestLocalizedGroupAndNameFilters(t *testing.T) {
	localizer := localization.New()
	m, mock := newTestModule(t)
	localizer = m.catalogSource.(*localization.Module)
	installActionTestLabels(t, localizer)
	ctx := i18n.WithLocale(t.Context(), "zh-CN")
	mock.ExpectQuery("SELECT COUNT.*action_group = ANY").WithArgs("%消息%", []string{"admin:demo:record"}).WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(0))
	if _, err := m.List(ctx, ListActionsInput{Group: "消息"}); err != nil {
		t.Fatal(err)
	}
	labels := localizer.Current().Labels("zh-CN", "actions")
	where, args := actionFilters(ListActionsInput{Name: "查看", GroupExact: stringPointer("admin:demo:record")}, labels, nil)
	if !strings.Contains(where, "AND NOT (word = ANY") || !strings.Contains(where, "OR word = ANY") || !strings.Contains(where, "action_group = $4") || len(args) != 4 {
		t.Fatalf("where=%s args=%v", where, args)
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

func stringPointer(value string) *string { return &value }

type actionPolicy struct{ allowed bool }

type delegatedActionPolicy struct{ publish bool }

func (delegatedActionPolicy) RequireAllPermissions(context.Context) error {
	return authn.ErrPermissionAdministrationRequired
}

func (delegatedActionPolicy) RequirePermissionGrant(context.Context) error { return nil }

func (p delegatedActionPolicy) RequireCatalogAdministration(context.Context) error {
	if p.publish {
		return nil
	}
	return authn.ErrPermissionAdministrationRequired
}

func TestDelegatedDeletionProtectsAllAndDefaultDefinitions(t *testing.T) {
	for _, test := range []struct {
		name                           string
		all, defaults, publish, denied bool
	}{
		{"all requires publisher", true, false, false, true},
		{"publisher may delete all", true, false, true, false},
		{"default requires publisher", false, true, false, true},
		{"publisher may delete default", false, true, true, false},
		{"ordinary action permits grant manager", false, false, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			m, mock := newTestModule(t)
			m.SetPermissionAdministration(delegatedActionPolicy{publish: test.publish})
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT COALESCE").WithArgs([]int64{9}).WillReturnRows(pgxmock.NewRows([]string{"all", "defaults"}).AddRow(test.all, test.defaults))
			if test.denied {
				mock.ExpectRollback()
			} else {
				mock.ExpectQuery(regexp.QuoteMeta(deleteAssignedActionsSQL)).WithArgs([]int64{9}, pgxmock.AnyArg()).WillReturnRows(pgxmock.NewRows([]string{"count"}).AddRow(1))
				mock.ExpectCommit()
			}
			err := m.Delete(t.Context(), 9)
			if test.denied && !errors.Is(err, authn.ErrPermissionAdministrationRequired) || !test.denied && err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestGrantManagerCannotEditReservedDefinitions(t *testing.T) {
	for _, builtin := range []string{"all", "default"} {
		t.Run(builtin, func(t *testing.T) {
			m, mock := newTestModule(t)
			m.SetPermissionAdministration(delegatedActionPolicy{})
			word := "admin:" + builtin + ":system:general"
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT .* FROM t_action WHERE id").WithArgs(int64(9)).WillReturnRows(pgxmock.NewRows([]string{"id", "created_at", "updated_at", "code", "action_group", "word", "scope", "config"}).AddRow(9, actionTestTime, actionTestTime, "ABCDEFGH", "admin:system:general", word, "admin", `{"builtin":"`+builtin+`","ui":[],"endpoints":[]}`))
			mock.ExpectRollback()
			if _, err := m.Update(t.Context(), 9, UpdateActionInput{Word: &word}); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
				t.Fatal(err)
			}
		})
	}
}

func (p actionPolicy) RequireAllPermissions(context.Context) error {
	if !p.allowed {
		return authn.ErrPermissionAdministrationRequired
	}
	return nil
}

func TestActionDefinitionPolicyRollsBackBeforeWrites(t *testing.T) {
	m, mock := newTestModule(t)
	m.SetPermissionAdministration(actionPolicy{})
	for _, operation := range []func() error{
		func() error {
			_, err := m.Create(t.Context(), CreateActionInput{Word: "admin:read:demo:record", Config: Config{ResourceKey: "admin:demo:record", Operation: "read", UI: []UIBinding{}, Endpoints: []Endpoint{}}})
			return err
		},
		func() error {
			group := "admin:demo:record"
			_, err := m.Update(t.Context(), 2, UpdateActionInput{Group: &group})
			return err
		},
		func() error { return m.Delete(t.Context(), 2) },
	} {
		mock.ExpectBegin()
		mock.ExpectRollback()
		if err := operation(); !errors.Is(err, authn.ErrPermissionAdministrationRequired) {
			t.Fatal(err)
		}
	}
	m.SetPermissionAdministration(actionPolicy{allowed: true})
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(deleteAssignedActionsSQL)).WithArgs([]int64{2}, pgxmock.AnyArg()).WillReturnRows(pgxmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectCommit()
	if err := m.Delete(t.Context(), 2); err != nil {
		t.Fatal(err)
	}
}

func expectRegisteredActionCatalog(t *testing.T, mock pgxmock.PgxPoolIface, localizer *localization.Module) {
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

type testDefinitionCatalog struct{ source *localization.Module }

func (s testDefinitionCatalog) ActionCatalog(context.Context) (localization.Catalog, error) {
	return s.source.Current(), nil
}

func (delegatedActionPolicy) RequirePermissionEndpoint(ctx context.Context, method, path string) error {
	return delegatedActionPolicy{}.RequirePermissionGrant(ctx)
}

func (p actionPolicy) RequirePermissionEndpoint(ctx context.Context, method, path string) error {
	return p.RequireAllPermissions(ctx)
}

func (delegatedActionPolicy) RequirePermissionOperation(ctx context.Context, resource, operation string) error {
	return delegatedActionPolicy{}.RequirePermissionGrant(ctx)
}

func (p actionPolicy) RequirePermissionOperation(ctx context.Context, resource, operation string) error {
	return p.RequireAllPermissions(ctx)
}

type anySQLArgs struct{}

func (anySQLArgs) RewriteQuery(_ context.Context, _ *pgx.Conn, sql string, _ []any) (string, []any, error) {
	maxIndex := 0
	inQuote := false
	for index := 0; index < len(sql); index++ {
		if sql[index] == '\'' {
			inQuote = !inQuote
			continue
		}
		if inQuote || sql[index] != '$' {
			continue
		}
		value := 0
		digits := 0
		for index+1 < len(sql) && sql[index+1] >= '0' && sql[index+1] <= '9' {
			index++
			digits++
			value = value*10 + int(sql[index]-'0')
		}
		if digits > 0 && value > maxIndex {
			maxIndex = value
		}
	}
	args := make([]any, maxIndex)
	for index := range args {
		args[index] = pgxmock.AnyArg()
	}
	return sql, args, nil
}
