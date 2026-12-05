package role

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pashagolub/pgxmock/v5"
	"{{ .Computed.module_name_final }}/internal/modules/localization"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	actionmodule "{{ .Computed.module_name_final }}/internal/modules/action"
)

var roleTestTime = time.Date(2026, 9, 18, 3, 0, 0, 0, time.UTC).UnixMilli()

func newTestModule(t *testing.T) (*Module, pgxmock.PgxPoolIface) {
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
	store := &db.Store{DB: mock}
	return New(store, limits, actionmodule.New(store, limits, localization.New())), mock
}

func TestRoleExists(t *testing.T) {
	m, mock := newTestModule(t)
	for _, exists := range []bool{true, false} {
		mock.ExpectQuery("SELECT EXISTS").WithArgs(int64(42)).WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(exists))
		if got, err := m.Exists(t.Context(), m.store.DB, 42); err != nil || got != exists {
			t.Fatalf("exists = %v, %v", got, err)
		}
	}
	mock.ExpectQuery("SELECT EXISTS").WithArgs(int64(42)).WillReturnError(pgconn.ErrConnClosed)
	if _, err := m.Exists(t.Context(), m.store.DB, 42); !errors.Is(err, pgconn.ErrConnClosed) {
		t.Fatalf("database error = %v", err)
	}
}

func roleRows(id int64, name, word, codes string) *pgxmock.Rows {
	return pgxmock.NewRows([]string{"id", "created_at", "updated_at", "name", "word", "action"}).AddRow(id, roleTestTime, roleTestTime, name, word, codes)
}

func expectRoleGet(mock pgxmock.PgxPoolIface, id int64, name, word string) {
	mock.ExpectQuery("SELECT .* FROM t_role WHERE id").WithArgs(id).WillReturnRows(roleRows(id, name, word, ""))
}

func TestRoleCRUD(t *testing.T) {
	m, mock := newTestModule(t)
	ctx := context.Background()
	if _, err := m.Get(ctx, 0); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	mock.ExpectQuery("SELECT .* FROM t_role WHERE id").WithArgs(int64(99)).WillReturnError(pgx.ErrNoRows)
	if _, err := m.Get(ctx, 99); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	expectRoleGet(mock, 1, "Admin", "admin")
	value, err := m.Get(ctx, 1)
	if err != nil || value.Name != "Admin" || value.CreatedAt != roleTestTime {
		t.Fatalf("get: %#v %v", value, err)
	}

	if _, err := m.Create(ctx, CreateRoleInput{}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	mock.ExpectBegin()
	mock.ExpectQuery("INSERT INTO t_role").WithArgs(pgxmock.AnyArg(), pgxmock.AnyArg(), "Operator", "operator", "").WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(3))
	expectRoleGet(mock, 3, "Operator", "operator")
	mock.ExpectCommit()
	value, err = m.Create(ctx, CreateRoleInput{Name: " Operator ", Word: " operator "})
	if err != nil || value.ID != 3 {
		t.Fatalf("create: %#v %v", value, err)
	}

	name := "Updated"
	if _, err := m.Update(ctx, 1, UpdateRoleInput{}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE t_role SET name").WithArgs("Updated", pgxmock.AnyArg(), int64(1)).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	expectRoleGet(mock, 1, "Updated", "admin")
	mock.ExpectCommit()
	value, err = m.Update(ctx, 1, UpdateRoleInput{Name: &name})
	if err != nil || value.Name != "Updated" {
		t.Fatalf("update: %#v %v", value, err)
	}

	codes := []string{"MISSING1"}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM t_action WHERE code").WithArgs(codes).WillReturnRows(pgxmock.NewRows([]string{"id", "created_at", "updated_at", "code", "action_group", "word", "scope", "config"}))
	mock.ExpectRollback()
	if _, err := m.Update(ctx, 1, UpdateRoleInput{ActionCodes: &codes}); !errors.Is(err, ErrActionNotFound) {
		t.Fatal(err)
	}

	if err := m.Delete(ctx, -1); !errors.Is(err, ErrIDs) {
		t.Fatal(err)
	}
	mock.ExpectBegin()
	mock.ExpectExec("SELECT id FROM t_role .* FOR UPDATE").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	mock.ExpectExec("UPDATE t_user SET role_id = NULL, updated_at").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	mock.ExpectExec("DELETE FROM t_role").WithArgs([]int64{1, 2}).WillReturnResult(pgxmock.NewResult("EXEC", 2))
	mock.ExpectCommit()
	if err := m.Delete(ctx, 1, 2, 1); err != nil {
		t.Fatal(err)
	}
	mock.ExpectBegin()
	mock.ExpectExec("SELECT id FROM t_role .* FOR UPDATE").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	mock.ExpectExec("UPDATE t_user SET role_id = NULL, updated_at").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	mock.ExpectExec("DELETE FROM t_role").WithArgs([]int64{99}).WillReturnResult(pgxmock.NewResult("EXEC", 0))
	mock.ExpectRollback()
	if err := m.Delete(ctx, 99); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestRoleListAndHelpers(t *testing.T) {
	m, mock := newTestModule(t)
	ctx := context.Background()
	mock.ExpectQuery("SELECT COUNT.*FROM t_role WHERE").WithArgs("%adm%").WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(1))
	mock.ExpectQuery("SELECT .* FROM t_role WHERE").WithArgs("%adm%", int32(1), int64(0)).WillReturnRows(roleRows(1, "Admin", "admin", ""))
	result, err := m.List(ctx, ListRolesInput{Word: "adm"})
	if err != nil || result.Total != 1 || len(result.Items) != 1 {
		t.Fatalf("list: %#v %v", result, err)
	}
	words := []string{"%admin%", "%operator%"}
	actions := []string{"%ABCDEFGH%", "%IJKLMNOP%"}
	mock.ExpectQuery("SELECT COUNT.*FROM t_role WHERE.*unnest.*unnest").WithArgs(words, actions).WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(0))
	result, err = m.List(ctx, ListRolesInput{Word: "admin,operator", ActionCode: "ABCDEFGH,IJKLMNOP"})
	if err != nil || result.Total != 0 {
		t.Fatalf("list by words and actions: %#v %v", result, err)
	}
	invalid := int32(0)
	result, err = m.List(ctx, ListRolesInput{PageSize: &invalid})
	if err != nil || len(result.Items) != 0 {
		t.Fatalf("range: %#v %v", result, err)
	}
	if got := like("a%b"); got != "%a!%b%" {
		t.Fatal(got)
	}
	if _, err := normalizeIDs(nil); !errors.Is(err, ErrIDs) {
		t.Fatal(err)
	}
	if !errors.Is(mapWriteError(&pgconn.PgError{Code: "23505"}), ErrConflict) {
		t.Fatal("unique not mapped")
	}
}

func TestRoleActionCodesAndFailures(t *testing.T) {
	m, mock := newTestModule(t)
	ctx := context.Background()
	codes := []string{"ABCDEFGH"}
	actionRows := func() *pgxmock.Rows {
		return pgxmock.NewRows([]string{"id", "created_at", "updated_at", "code", "action_group", "word", "scope", "config"}).
			AddRow(1, roleTestTime, roleTestTime, "ABCDEFGH", "Demo", "demo.read", "admin", `{"ui":[],"endpoints":[]}`)
	}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM t_action WHERE code").WithArgs(codes).WillReturnRows(actionRows())
	mock.ExpectQuery("INSERT INTO t_role").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(3))
	mock.ExpectQuery("SELECT .* FROM t_role WHERE id").WithArgs(int64(3)).WillReturnRows(roleRows(3, "Operator", "operator", "ABCDEFGH"))
	mock.ExpectQuery("SELECT .* FROM t_action WHERE code").WithArgs(codes).WillReturnRows(actionRows())
	mock.ExpectCommit()
	value, err := m.Create(ctx, CreateRoleInput{Name: "Operator", Word: "operator", ActionCodes: codes})
	if err != nil || len(value.Actions) != 1 || value.ActionCodes[0] != "ABCDEFGH" {
		t.Fatalf("create with actions: %#v %v", value, err)
	}

	name := "missing"
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE t_role").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 0))
	mock.ExpectRollback()
	if _, err := m.Update(ctx, 99, UpdateRoleInput{Name: &name}); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	mock.ExpectQuery("SELECT COUNT.*FROM t_role").WithArgs(anySQLArgs{}).WillReturnError(errors.New("database"))
	if _, err := m.List(ctx, ListRolesInput{}); err == nil {
		t.Fatal("expected list error")
	}
}

func TestRoleListBatchesActions(t *testing.T) {
	m, mock := newTestModule(t)
	size := int32(3)
	mock.ExpectQuery("SELECT COUNT.*FROM t_role").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(3))
	mock.ExpectQuery("SELECT .* FROM t_role ORDER BY id DESC LIMIT").WithArgs(size, int64(0)).WillReturnRows(
		roleRows(3, "Editor", "editor", "WRITE,READ,MISSING").AddRow(2, roleTestTime, roleTestTime, "Reader", "reader", "READ").AddRow(1, roleTestTime, roleTestTime, "Empty", "empty", "")).RowsWillBeClosed()
	mock.ExpectQuery("SELECT .* FROM t_action WHERE code = ANY").WithArgs([]string{"WRITE", "READ", "MISSING"}).WillReturnRows(
		pgxmock.NewRows([]string{"id", "created_at", "updated_at", "code", "action_group", "word", "scope", "config"}).
			AddRow(1, roleTestTime, roleTestTime, "READ", "Demo", "read", "admin", `{"ui":[],"endpoints":[]}`).
			AddRow(2, roleTestTime, roleTestTime, "WRITE", "Demo", "write", "admin", `{"ui":[],"endpoints":[]}`))
	result, err := m.List(t.Context(), ListRolesInput{PageSize: &size})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 3 || len(result.Items[0].Actions) != 2 || result.Items[0].Actions[0].Code != "WRITE" || result.Items[0].Actions[1].Code != "READ" || len(result.Items[1].Actions) != 1 || result.Items[2].Actions == nil || len(result.Items[2].Actions) != 0 {
		t.Fatalf("list: %#v", result)
	}
}

func TestLookupRecords(t *testing.T) {
	m, mock := newTestModule(t)
	if items, err := m.LookupRecords(t.Context(), m.store.DB, nil); err != nil || len(items) != 0 {
		t.Fatalf("empty: %v %v", items, err)
	}
	mock.ExpectQuery("SELECT .* FROM t_role WHERE id = ANY").WithArgs([]int64{7, 8}).WillReturnRows(roleRows(8, "Reader", "reader", "READ").AddRow(7, roleTestTime, roleTestTime, "Editor", "editor", "WRITE,READ"))
	items, err := m.LookupRecords(t.Context(), m.store.DB, []int64{7, 8, 7})
	if err != nil || len(items) != 2 || len(items[7].ActionCodes) != 2 {
		t.Fatalf("batch: %v %v", items, err)
	}
	mock.ExpectQuery("SELECT .* FROM t_role WHERE id = ANY").WithArgs([]int64{99}).WillReturnRows(pgxmock.NewRows([]string{"id", "created_at", "updated_at", "name", "word", "action"}))
	if _, err := m.LookupRecords(t.Context(), m.store.DB, []int64{99}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing role: %v", err)
	}
	mock.ExpectQuery("SELECT .* FROM t_role WHERE id = ANY").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	if _, err := m.LookupRecords(t.Context(), m.store.DB, []int64{7}); !errors.Is(err, pgconn.ErrConnClosed) {
		t.Fatalf("database failure: %v", err)
	}
}

func TestRoleListRejectsActionFailure(t *testing.T) {
	m, mock := newTestModule(t)
	mock.ExpectQuery("SELECT COUNT.*FROM t_role").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(1))
	mock.ExpectQuery("SELECT .* FROM t_role ORDER BY").WithArgs(anySQLArgs{}).WillReturnRows(roleRows(1, "Reader", "reader", "READ"))
	mock.ExpectQuery("SELECT .* FROM t_action WHERE code = ANY").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	if result, err := m.List(t.Context(), ListRolesInput{}); result != nil || !errors.Is(err, pgconn.ErrConnClosed) {
		t.Fatalf("partial role: %#v %v", result, err)
	}
}

func TestRoleListExactGroupPreservesPageAssociations(t *testing.T) {
	m, mock := newTestModule(t)
	group, size, page, assigned := "Finance, 100%_'", int32(1), int32(2), true
	where := ` WHERE LOWER(name) LIKE LOWER($1) ESCAPE '!' AND (` + assignedPermissionsSQL + `) = $2 AND EXISTS (SELECT 1 FROM t_action a WHERE a.code = ANY(regexp_split_to_array(BTRIM(t_role.action), '\s*,\s*')) AND a.action_group = $3)`
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COUNT(*) FROM t_role"+where)).WithArgs(anySQLArgs{}).
		WithArgs("%Reader%", assigned, group).
		WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(2))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id, created_at, updated_at, name, word, action FROM t_role"+where+" ORDER BY id DESC LIMIT $4 OFFSET $5")).WithArgs(anySQLArgs{}).
		WithArgs("%Reader%", assigned, group, size, int64(1)).
		WillReturnRows(roleRows(1, "Reader", "reader", "READ,WRITE,READ")).RowsWillBeClosed()
	mock.ExpectQuery("SELECT .* FROM t_action WHERE code = ANY").WithArgs(anySQLArgs{}).
		WithArgs([]string{"READ", "WRITE"}).
		WillReturnRows(pgxmock.NewRows([]string{"id", "created_at", "updated_at", "code", "action_group", "word", "scope", "config"}).
			AddRow(1, roleTestTime, roleTestTime, "READ", group, "read", "admin", `{"ui":[],"endpoints":[]}`).
			AddRow(2, roleTestTime, roleTestTime, "WRITE", "Other", "write", "admin", `{"ui":[],"endpoints":[]}`))
	result, err := m.List(t.Context(), ListRolesInput{Name: "Reader", HasPermissions: &assigned, GroupExact: &group, Page: &page, PageSize: &size})
	if err != nil || result.Total != 2 || len(result.Items) != 1 || result.Page != page {
		t.Fatalf("group page: %#v %v", result, err)
	}
	if got := result.Items[0].Actions; len(got) != 2 || got[0].Code != "READ" || got[1].Code != "WRITE" {
		t.Fatalf("complete ordered associations: %#v", got)
	}
}

func TestRoleListAllGroupsPreservesPageAssociations(t *testing.T) {
	m, mock := newTestModule(t)
	group, size, page := "Finance, 100%_'", int32(1), int32(2)
	where := ` WHERE EXISTS (SELECT 1 FROM t_action a WHERE a.code = ANY(regexp_split_to_array(BTRIM(t_role.action), '\s*,\s*')) AND a.action_group = $1) AND EXISTS (SELECT 1 FROM t_action a WHERE a.code = ANY(regexp_split_to_array(BTRIM(t_role.action), '\s*,\s*')) AND a.action_group = $2) AND EXISTS (SELECT 1 FROM t_action a WHERE a.code = ANY(regexp_split_to_array(BTRIM(t_role.action), '\s*,\s*')) AND a.action_group = $3)`
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COUNT(*) FROM t_role"+where)).WithArgs(anySQLArgs{}).
		WithArgs(group, "Operations", "Audit").WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(2))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id, created_at, updated_at, name, word, action FROM t_role"+where+" ORDER BY id DESC LIMIT $4 OFFSET $5")).WithArgs(anySQLArgs{}).
		WithArgs(group, "Operations", "Audit", size, int64(1)).
		WillReturnRows(roleRows(1, "Reader", "reader", "READ,OPS,AUDIT,EXTRA,READ")).RowsWillBeClosed()
	mock.ExpectQuery("SELECT .* FROM t_action WHERE code = ANY").WithArgs(anySQLArgs{}).
		WithArgs([]string{"READ", "OPS", "AUDIT", "EXTRA"}).
		WillReturnRows(pgxmock.NewRows([]string{"id", "created_at", "updated_at", "code", "action_group", "word", "scope", "config"}).
			AddRow(1, roleTestTime, roleTestTime, "READ", group, "read", "admin", `{"ui":[],"endpoints":[]}`).
			AddRow(2, roleTestTime, roleTestTime, "OPS", "Operations", "ops", "admin", `{"ui":[],"endpoints":[]}`).
			AddRow(3, roleTestTime, roleTestTime, "AUDIT", "Audit", "audit", "admin", `{"ui":[],"endpoints":[]}`).
			AddRow(4, roleTestTime, roleTestTime, "EXTRA", "Other", "extra", "admin", `{"ui":[],"endpoints":[]}`))
	result, err := m.List(t.Context(), ListRolesInput{GroupExact: &group, GroupsAll: []string{group, "Operations", "Audit", "Operations"}, Page: &page, PageSize: &size})
	if err != nil || result.Total != 2 || len(result.Items) != 1 || result.Page != page {
		t.Fatalf("all-groups page: %#v %v", result, err)
	}
	if got := result.Items[0].Actions; len(got) != 4 || got[0].Code != "READ" || got[1].Code != "OPS" || got[2].Code != "AUDIT" || got[3].Code != "EXTRA" {
		t.Fatalf("complete ordered associations: %#v", got)
	}
}

type rolePermissionPolicy struct{ grant bool }

func (p rolePermissionPolicy) RequirePermissionGrant(context.Context) error {
	if !p.grant {
		return authn.ErrPermissionGrantRequired
	}
	return nil
}

func (rolePermissionPolicy) LockPermissionMutation(context.Context) error { return nil }

func TestRoleGrantPolicyAndEmptyDeletion(t *testing.T) {
	m, mock := newTestModule(t)
	m.SetPermissionAdministration(rolePermissionPolicy{})
	codes := []string{"ALL00001"}
	for _, operation := range []func() error{
		func() error {
			_, err := m.Create(t.Context(), CreateRoleInput{Name: "Role", Word: "role", ActionCodes: codes})
			return err
		},
		func() error { _, err := m.Update(t.Context(), 2, UpdateRoleInput{ActionCodes: &codes}); return err },
	} {
		mock.ExpectBegin()
		mock.ExpectRollback()
		if err := operation(); !errors.Is(err, authn.ErrPermissionGrantRequired) {
			t.Fatal(err)
		}
	}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT EXISTS.*FROM t_role").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"assigned"}).AddRow(true))
	mock.ExpectRollback()
	if err := m.Delete(t.Context(), 2); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatal(err)
	}
	for _, assigned := range []bool{false, true} {
		if assigned {
			m.SetPermissionAdministration(rolePermissionPolicy{grant: true})
		}
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT EXISTS.*FROM t_role").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"assigned"}).AddRow(assigned))
		mock.ExpectExec("SELECT id FROM t_role .* FOR UPDATE").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
		mock.ExpectExec("UPDATE t_user SET role_id = NULL, updated_at").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
		mock.ExpectExec("DELETE FROM t_role").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
		mock.ExpectCommit()
		if err := m.Delete(t.Context(), 2); err != nil {
			t.Fatal(err)
		}
	}
}

func (p rolePermissionPolicy) RequirePermissionEndpoint(ctx context.Context, method, path string) error {
	return p.RequirePermissionGrant(ctx)
}

func (p rolePermissionPolicy) RequirePermissionOperation(ctx context.Context, resource, operation string) error {
	return p.RequirePermissionGrant(ctx)
}

func TestDeleteReferenceFailuresRollBack(t *testing.T) {
	for _, stage := range []string{"lock", "detach", "delete", "commit"} {
		t.Run(stage, func(t *testing.T) {
			m, mock := newTestModule(t)
			failure := errors.New("injected failure")
			mock.ExpectBegin()
			steps := []string{"SELECT id FROM t_role .* FOR UPDATE", "UPDATE t_user SET role_id = NULL, updated_at", "DELETE FROM t_role"}
			for index, statement := range steps {
				query := mock.ExpectExec(statement).WithArgs(anySQLArgs{})
				if stage == []string{"lock", "detach", "delete"}[index] {
					query.WillReturnError(failure)
					break
				}
				query.WillReturnResult(pgxmock.NewResult("EXEC", 1))
			}
			if stage == "commit" {
				mock.ExpectCommit().WillReturnError(failure)
			} else {
				mock.ExpectRollback()
			}
			if err := m.Delete(t.Context(), 9); !errors.Is(err, failure) {
				t.Fatalf("error=%v", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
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
