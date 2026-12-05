package user

import (
	"context"
	"errors"
	"strconv"
	"strings"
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
	rolemodule "{{ .Computed.module_name_final }}/internal/modules/role"
)

var userTestTime = time.Date(2026, 9, 18, 3, 0, 0, 0, time.UTC).UnixMilli()

type passwordFailureClearerStub struct {
	ids []int64
}

func (s *passwordFailureClearerStub) Clear(_ context.Context, userID int64) error {
	s.ids = append(s.ids, userID)
	return nil
}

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
	actions := actionmodule.New(store, limits, localization.New())
	return New(store, limits, nil, nil, actions, rolemodule.New(store, limits, actions)), mock
}

func userRows(id int64, username, code string) *pgxmock.Rows {
	return pgxmock.NewRows([]string{"id", "created_at", "updated_at", "role_id", "action", "username", "code", "last_logged_in_at", "status", "metadata", "wrong", "login_count"}).
		AddRow(id, userTestTime, userTestTime, nil, "", username, code, nil, StatusActive, []byte(`{}`), int64(0), int64(1))
}

func expectUserGet(mock pgxmock.PgxPoolIface, id int64, username, code string) {
	mock.ExpectQuery("SELECT .* FROM t_user WHERE id").WithArgs(id).WillReturnRows(userRows(id, username, code))
}

func TestUserCRUD(t *testing.T) {
	m, mock := newTestModule(t)
	ctx := context.Background()
	if _, err := m.Get(ctx, 0); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	mock.ExpectQuery("SELECT .* FROM t_user WHERE id").WithArgs(int64(99), pgxmock.AnyArg()).WillReturnError(pgx.ErrNoRows)
	if _, err := m.Get(ctx, 99); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	mock.ExpectQuery("SELECT .* FROM t_user WHERE id").WithArgs(int64(1), pgxmock.AnyArg()).WillReturnRows(userRows(1, "super", "89HEK28Y"))
	value, err := m.Get(ctx, 1)
	if err != nil || value.Username != "super" || value.CreatedAt != userTestTime {
		t.Fatalf("get: %#v %v", value, err)
	}
	mock.ExpectQuery("SELECT .* FROM t_user WHERE id").WithArgs(int64(2), pgxmock.AnyArg()).WillReturnRows(
		pgxmock.NewRows([]string{"id", "created_at", "updated_at", "role_id", "action", "username", "code", "last_logged_in_at", "status", "metadata", "wrong", "login_count"}).
			AddRow(2, userTestTime, userTestTime, nil, "", "broken", "00000002", nil, StatusActive, []byte(`{`), int64(0), int64(1)),
	)
	if _, err := m.Get(ctx, 2); err == nil {
		t.Fatal("invalid metadata was accepted")
	}

	if _, err := m.Create(ctx, CreateUserInput{}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, CreateUserInput{Username: "   ", Password: "secret1"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("blank username: %v", err)
	}
	mock.ExpectBegin()
	expectDefaultUserPermissions(mock)
	mock.ExpectQuery("SELECT nextval").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(6))
	mock.ExpectExec("INSERT INTO t_user").WithArgs(int64(6), nil, "", "operator", pgxmock.AnyArg(), pgxmock.AnyArg(), StatusActive, "{}").WillReturnResult(pgxmock.NewResult("EXEC", 0))
	mock.ExpectExec("INSERT INTO t_user").WithArgs(int64(6), nil, "", "operator", pgxmock.AnyArg(), pgxmock.AnyArg(), StatusActive, "{}").WillReturnResult(pgxmock.NewResult("EXEC", 1))
	expectUserGet(mock, 6, "operator", "ABCDEFGH")
	mock.ExpectCommit()
	value, err = m.Create(ctx, CreateUserInput{Username: " operator ", Password: "x"})
	if err != nil || value.ID != 6 || value.Code != "ABCDEFGH" {
		t.Fatalf("create: %#v %v", value, err)
	}

	username := "updated"
	if _, err := m.Update(ctx, 1, UpdateUserInput{}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Minute).UnixMilli()
	pastMetadata := map[string]any{"lock_expired_at": past}
	if _, err := m.Update(ctx, 1, UpdateUserInput{Metadata: &pastMetadata}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("past lock expiration: %v", err)
	}
	if _, err := m.Lock(ctx, 1, past); !errors.Is(err, ErrInvalid) {
		t.Fatalf("missing lock metadata: %v", err)
	}
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE t_user SET username").WithArgs("updated", pgxmock.AnyArg(), int64(1)).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	expectUserGet(mock, 1, "updated", "89HEK28Y")
	mock.ExpectCommit()
	value, err = m.Update(ctx, 1, UpdateUserInput{Username: &username})
	if err != nil || value.Username != "updated" {
		t.Fatalf("update: %#v %v", value, err)
	}

	clearer := &passwordFailureClearerStub{}
	m.passwordFailures = clearer
	metadata := map[string]any{"source": "admin"}
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE t_user SET metadata").WithArgs(`{"source":"admin"}`, userActionMetadataKeys, pgxmock.AnyArg(), int64(1)).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	expectUserGet(mock, 1, "updated", "89HEK28Y")
	mock.ExpectCommit()
	if _, err := m.Update(ctx, 1, UpdateUserInput{Metadata: &metadata}); err != nil || len(clearer.ids) != 0 {
		t.Fatalf("clear password failures: %#v, %v", clearer.ids, err)
	}

	roleID := int64(99)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT EXISTS").WithArgs(roleID).WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectRollback()
	if _, err := m.Update(ctx, 1, UpdateUserInput{RoleID: &roleID}); !errors.Is(err, ErrRoleNotFound) {
		t.Fatal(err)
	}

	if err := m.Delete(ctx, 0); !errors.Is(err, ErrIDs) {
		t.Fatal(err)
	}
	mock.ExpectBegin()
	mock.ExpectExec("SELECT id FROM t_user .* FOR UPDATE").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	mock.ExpectExec("UPDATE t_msg SET sender_id = NULL, updated_at").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	mock.ExpectExec("DELETE FROM t_user").WithArgs([]int64{1, 2}).WillReturnResult(pgxmock.NewResult("EXEC", 2))
	mock.ExpectCommit()
	if err := m.Delete(ctx, 1, 2, 1); err != nil {
		t.Fatal(err)
	}
	mock.ExpectBegin()
	mock.ExpectExec("SELECT id FROM t_user .* FOR UPDATE").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	mock.ExpectExec("UPDATE t_msg SET sender_id = NULL, updated_at").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	mock.ExpectExec("DELETE FROM t_user").WithArgs([]int64{99}).WillReturnResult(pgxmock.NewResult("EXEC", 0))
	mock.ExpectRollback()
	if err := m.Delete(ctx, 99); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestUserListAndRelations(t *testing.T) {
	m, mock := newTestModule(t)
	ctx := context.Background()
	mock.ExpectQuery("SELECT COUNT.*FROM t_user WHERE").WithArgs("%super%", pgxmock.AnyArg(), StatusActive).WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(1))
	mock.ExpectQuery("SELECT .* FROM t_user WHERE").WithArgs("%super%", pgxmock.AnyArg(), StatusActive, pgxmock.AnyArg(), int32(1), int64(0)).WillReturnRows(userRows(1, "super", "89HEK28Y"))
	status := StatusActive
	result, err := m.List(ctx, ListUsersInput{Username: "super", Statuses: []int16{status}})
	if err != nil || result.Total != 1 || len(result.Items) != 1 {
		t.Fatalf("list: %#v %v", result, err)
	}
	codes := []string{"%ABCDEFGH%", "%IJKLMNOP%"}
	statuses := []int16{StatusPending, StatusLocked}
	mock.ExpectQuery("SELECT COUNT.*FROM t_user WHERE.*unnest.*END.* = ANY").WithArgs(codes, pgxmock.AnyArg(), statuses).WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(0))
	result, err = m.List(ctx, ListUsersInput{Code: "ABCDEFGH,IJKLMNOP", Statuses: statuses})
	if err != nil || result.Total != 0 {
		t.Fatalf("list by codes and statuses: %#v %v", result, err)
	}
	invalid := int32(-1)
	result, err = m.List(ctx, ListUsersInput{Page: &invalid})
	if err != nil || len(result.Items) != 0 {
		t.Fatalf("range: %#v %v", result, err)
	}
	invalidStatus := int16(3)
	if _, err := m.List(ctx, ListUsersInput{Statuses: []int16{invalidStatus}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid status: %v", err)
	}

	mock.ExpectQuery("SELECT u.id").WithArgs(int64(1)).WillReturnRows(pgxmock.NewRows([]string{"id", "username", "code"}).AddRow(3, "readonly", "EXP78RGH"))
	summaries, err := m.SummariesByGroup(ctx, m.store.DB, 1)
	if err != nil || len(summaries) != 1 || summaries[0].Username != "readonly" {
		t.Fatalf("summaries: %#v %v", summaries, err)
	}
	mock.ExpectQuery("SELECT COUNT.*FROM t_user WHERE id").WithArgs([]int64{1, 2}).WillReturnRows(pgxmock.NewRows([]string{"count"}).AddRow(2))
	ids, err := m.ValidateIDs(ctx, m.store.DB, []int64{1, 2, 1})
	if err != nil || len(ids) != 2 {
		t.Fatalf("validate: %#v %v", ids, err)
	}
}

func TestUserHelpers(t *testing.T) {
	for _, username := range []string{"a", "用户名称一", "1user", "user name", " abcde ", "a" + strings.Repeat("b", 100)} {
		if !validUsername(username) {
			t.Fatalf("valid username %q was rejected", username)
		}
	}
	for _, username := range []string{"", "   ", "\t\n"} {
		if validUsername(username) {
			t.Fatalf("invalid username %q was accepted", username)
		}
	}
	if !validPassword("x") || !validPassword(strings.Repeat("x", 100)) || validPassword("   ") {
		t.Fatal("password validation")
	}
	zero := int64(0)
	if nullableRole(&zero) != nil {
		t.Fatal("zero role must clear role")
	}
	if _, err := normalizeReferenceIDs([]int64{-1}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if !errors.Is(mapWriteError(&pgconn.PgError{Code: "23505"}), ErrConflict) {
		t.Fatal("unique not mapped")
	}
	cyclic := map[string]any{}
	cyclic["self"] = cyclic
	if _, err := encodeMetadata(cyclic); err == nil {
		t.Fatal("cyclic metadata was accepted")
	}
	if _, err := encodeMetadata(map[string]any{"loginPolicy": map[string]any{"lock_expired_at": 0}}); err == nil {
		t.Fatal("camel-case metadata key was accepted")
	}
	if encoded, err := encodeMetadata(map[string]any{"login_policy": map[string]any{"lock_expired_at": 0}}); err != nil || encoded != `{"login_policy":{"lock_expired_at":0}}` {
		t.Fatalf("snake-case metadata: %s %v", encoded, err)
	}

}

func TestUserRelationsAndFullUpdate(t *testing.T) {
	m, mock := newTestModule(t)
	ctx := context.Background()
	roleID := int64(1)
	codes := []string{"ABCDEFGH"}
	actionRows := func() *pgxmock.Rows {
		return pgxmock.NewRows([]string{"id", "created_at", "updated_at", "code", "action_group", "word", "scope", "config"}).
			AddRow(1, userTestTime, userTestTime, "ABCDEFGH", "Demo", "demo.read", "admin", `{"ui":[],"endpoints":[]}`)
	}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT EXISTS").WithArgs(roleID).WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery("SELECT .* FROM t_action WHERE code").WithArgs(codes).WillReturnRows(actionRows())
	expectDefaultUserPermissions(mock)
	mock.ExpectQuery("SELECT nextval").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(7))
	mock.ExpectExec("INSERT INTO t_user").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	mock.ExpectQuery("SELECT .* FROM t_user WHERE id").WithArgs(int64(7)).WillReturnRows(
		pgxmock.NewRows([]string{"id", "created_at", "updated_at", "role_id", "action", "username", "code", "last_logged_in_at", "status", "metadata", "wrong", "login_count"}).
			AddRow(7, userTestTime, userTestTime, int64(1), "ABCDEFGH", "operator", "QWERTYUI", userTestTime, StatusLocked, []byte(`{"source":"admin","lock_expired_at":0}`), int64(2), int64(1)),
	)
	mock.ExpectQuery("SELECT .* FROM t_action WHERE code").WithArgs(codes).WillReturnRows(actionRows())
	mock.ExpectQuery("SELECT .* FROM t_role WHERE id").WithArgs(roleID).WillReturnRows(
		pgxmock.NewRows([]string{"id", "created_at", "updated_at", "name", "word", "action"}).AddRow(1, userTestTime, userTestTime, "Admin", "admin", ""),
	)
	mock.ExpectCommit()
	value, err := m.Create(ctx, CreateUserInput{Username: "operator", Password: "secret1", RoleID: &roleID, ActionCodes: codes})
	if err != nil || value.Role == nil || len(value.Actions) != 1 || value.LastLoggedInAt == nil || value.Status != StatusLocked || value.Metadata["source"] != "admin" {
		t.Fatalf("create relations: %#v %v", value, err)
	}

	metadata := map[string]any{"source": "staff"}
	zeroRole := int64(0)
	emptyCodes := []string{}
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE t_user SET role_id").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	expectUserGet(mock, 1, "super", "89HEK28Y")
	mock.ExpectCommit()
	value, err = m.Update(ctx, 1, UpdateUserInput{RoleID: &zeroRole, ActionCodes: &emptyCodes, Metadata: &metadata})
	if err != nil || value.Username != "super" {
		t.Fatalf("full update: %#v %v", value, err)
	}

	mock.ExpectQuery("SELECT COUNT.*FROM t_user WHERE id").WithArgs([]int64{99}).WillReturnRows(pgxmock.NewRows([]string{"count"}).AddRow(0))
	if _, err := m.ValidateIDs(ctx, m.store.DB, []int64{99}); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	negative := int64(-1)
	if err := m.validateRole(ctx, m.store.DB, &negative); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestUserListBatchesRelations(t *testing.T) {
	for _, size := range []int32{10, 50, 100} {
		t.Run(strconv.Itoa(int(size)), func(t *testing.T) {
			m, mock := newTestModule(t)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			mock.ExpectQuery("SELECT COUNT.*FROM t_user").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(size))
			rows := pgxmock.NewRows([]string{"id", "created_at", "updated_at", "role_id", "action", "username", "code", "last_logged_in_at", "status", "metadata", "wrong", "login_count"})
			for i := size; i > 0; i-- {
				rows.AddRow(i, userTestTime, userTestTime, int64(7), "WRITE,READ,MISSING", "tester", "USERCODE", userTestTime, StatusActive, []byte(`{"source":"admin"}`), 2, 5)
			}
			mock.ExpectQuery("SELECT .* FROM t_user ORDER BY id DESC LIMIT").WithArgs(pgxmock.AnyArg(), size, int64(0)).WillReturnRows(rows).RowsWillBeClosed()
			mock.ExpectQuery(`SELECT .* FROM t_role WHERE id = ANY`).WithArgs([]int64{7}).WillReturnRows(
				pgxmock.NewRows([]string{"id", "created_at", "updated_at", "name", "word", "action"}).AddRow(7, userTestTime, userTestTime, "Editor", "editor", "READ,DELETE,WRITE"))
			mock.ExpectQuery(`SELECT .* FROM t_action WHERE code = ANY`).WithArgs([]string{"WRITE", "READ", "MISSING", "DELETE"}).WillReturnRows(
				pgxmock.NewRows([]string{"id", "created_at", "updated_at", "code", "action_group", "word", "scope", "config"}).
					AddRow(1, userTestTime, userTestTime, "READ", "Demo", "read", "admin", `{"ui":[],"endpoints":[]}`).
					AddRow(3, userTestTime, userTestTime, "DELETE", "Demo", "delete", "admin", `{"ui":[],"endpoints":[]}`).
					AddRow(2, userTestTime, userTestTime, "WRITE", "Demo", "write", "admin", `{"ui":[],"endpoints":[]}`))
			result, err := m.List(ctx, ListUsersInput{PageSize: &size})
			if err != nil {
				t.Fatal(err)
			}
			if result.Total != int64(size) || len(result.Items) != int(size) {
				t.Fatalf("page: %#v", result)
			}
			for i, item := range result.Items {
				if item.ID != int64(size)-int64(i) || item.LoginCount != 5 || item.Wrong != 2 || item.LastLoggedInAt == nil || item.Metadata["source"] != "admin" {
					t.Fatalf("user: %#v", item)
				}
				if len(item.Actions) != 2 || item.Actions[0].Code != "WRITE" || item.Actions[1].Code != "READ" {
					t.Fatalf("actions: %#v", item.Actions)
				}
				if item.Role == nil || len(item.Role.Actions) != 3 || item.Role.Actions[0].Code != "READ" || item.Role.Actions[1].Code != "DELETE" || item.Role.Actions[2].Code != "WRITE" {
					t.Fatalf("role: %#v", item.Role)
				}
			}
		})
	}
}

func TestUserListRejectsPartialResults(t *testing.T) {
	for _, stage := range []string{"page", "scan", "iteration", "roles", "actions"} {
		t.Run(stage, func(t *testing.T) {
			m, mock := newTestModule(t)
			mock.ExpectQuery("SELECT COUNT.*FROM t_user").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(1))
			page := mock.ExpectQuery("SELECT .* FROM t_user ORDER BY").WithArgs(anySQLArgs{})
			rows := pgxmock.NewRows([]string{"id", "created_at", "updated_at", "role_id", "action", "username", "code", "last_logged_in_at", "status", "metadata", "wrong", "login_count"}).AddRow(1, userTestTime, userTestTime, int64(7), "READ", "tester", "USERCODE", nil, StatusActive, []byte(`{}`), 0, 1)
			switch stage {
			case "page":
				page.WillReturnError(pgconn.ErrConnClosed)
			case "scan":
				page.WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow("invalid"))
			case "iteration":
				page.WillReturnRows(rows.RowError(0, pgconn.ErrConnClosed))
			default:
				page.WillReturnRows(rows)
				roles := mock.ExpectQuery("SELECT .* FROM t_role WHERE id = ANY").WithArgs(anySQLArgs{})
				if stage == "roles" {
					roles.WillReturnError(pgconn.ErrConnClosed)
				} else {
					roles.WillReturnRows(pgxmock.NewRows([]string{"id", "created_at", "updated_at", "name", "word", "action"}).AddRow(7, userTestTime, userTestTime, "Reader", "reader", "READ"))
					mock.ExpectQuery("SELECT .* FROM t_action WHERE code = ANY").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
				}
			}
			result, err := m.List(t.Context(), ListUsersInput{})
			if err == nil || result != nil {
				t.Fatalf("partial result on %s failure: %#v %v", stage, result, err)
			}
		})
	}
}

func TestLastLoggedInTimeRanges(t *testing.T) {
	m, mock := newTestModule(t)
	from, to := int64(100), int64(200)
	for _, input := range []ListUsersInput{
		{LastLoggedInFrom: &from}, {LastLoggedInTo: &to}, {LastLoggedInFrom: &from, LastLoggedInTo: &to},
	} {
		expected := mock.ExpectQuery("SELECT COUNT.*last_logged_in_at > 0").WithArgs(anySQLArgs{})
		if input.LastLoggedInFrom != nil && input.LastLoggedInTo != nil {
			expected.WithArgs(from, to)
		} else if input.LastLoggedInFrom != nil {
			expected.WithArgs(from)
		} else {
			expected.WithArgs(to)
		}
		expected.WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(0))
		if value, err := m.List(t.Context(), input); err != nil || value.Total != 0 {
			t.Fatalf("single/paired bounds: %#v %v", value, err)
		}
	}
	for _, bounds := range [][2]int64{
		{-1, 1}, {1, -1}, {2, 1}, {1, 1}, {9007199254740992, 9007199254740993},
	} {
		if _, err := m.List(t.Context(), ListUsersInput{LastLoggedInFrom: &bounds[0], LastLoggedInTo: &bounds[1]}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted invalid last-login range %v: %v", bounds, err)
		}
	}
	// Count and page SQL share both timestamp predicates and the status filter.
	createdFrom, createdTo := int64(10), int64(20)
	size := int32(10)
	mock.ExpectQuery("SELECT COUNT.*created_at >=.*created_at <.*last_logged_in_at > 0.*last_logged_in_at >=.*last_logged_in_at <").WithArgs(anySQLArgs{}).
		WithArgs(pgxmock.AnyArg(), StatusActive, createdFrom, createdTo, from, to).
		WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(1))
	mock.ExpectQuery("SELECT id, created_at.*created_at >=.*created_at <.*last_logged_in_at > 0.*last_logged_in_at >=.*last_logged_in_at <.*ORDER BY id DESC").WithArgs(anySQLArgs{}).
		WithArgs(pgxmock.AnyArg(), StatusActive, createdFrom, createdTo, from, to, pgxmock.AnyArg(), size, int64(0)).
		WillReturnRows(pgxmock.NewRows([]string{"id", "created_at", "updated_at", "role_id", "action", "username", "code", "last_logged_in_at", "status", "metadata", "wrong", "login_count"}).AddRow(1, 15, 15, nil, "", "time-filter", "TIME0001", int64(150), StatusActive, []byte(`{}`), 0, 1))
	value, err := m.List(t.Context(), ListUsersInput{CreatedFrom: &createdFrom, CreatedTo: &createdTo, LastLoggedInFrom: &from, LastLoggedInTo: &to, Statuses: []int16{StatusActive}, PageSize: &size})
	if err != nil || value.Total != 1 || len(value.Items) != 1 || value.Items[0].LastLoggedInAt == nil || *value.Items[0].LastLoggedInAt != 150 {
		t.Fatalf("combined list: %#v %v", value, err)
	}
}

type userPermissionPolicy struct{}

func (userPermissionPolicy) RequireUserEditControl(context.Context, string) error {
	return authn.ErrPermissionGrantRequired
}

func (userPermissionPolicy) RequireAllPermissions(context.Context) error {
	return authn.ErrPermissionAdministrationRequired
}

func (userPermissionPolicy) RequirePermissionGrant(context.Context) error {
	return authn.ErrPermissionGrantRequired
}

func (userPermissionPolicy) LockPermissionMutation(context.Context) error { return nil }

func TestUserAssignmentAndCredentialPolicies(t *testing.T) {
	m, mock := newTestModule(t)
	m.SetPermissionAdministration(userPermissionPolicy{})
	roleID := int64(1)
	codes := []string{"ALL00001"}
	username, password := "renamed-user", "new-password"
	operations := []struct {
		run  func() error
		want error
	}{
		{func() error {
			_, err := m.Create(t.Context(), CreateUserInput{Username: "plain-user", Password: "password1", RoleID: &roleID})
			return err
		}, authn.ErrPermissionGrantRequired},
		{func() error { _, err := m.Update(t.Context(), 2, UpdateUserInput{ActionCodes: &codes}); return err }, authn.ErrPermissionGrantRequired},
		{func() error { _, err := m.Update(t.Context(), 2, UpdateUserInput{Username: &username}); return err }, authn.ErrPermissionGrantRequired},
		{func() error { _, err := m.ResetPassword(t.Context(), 2, password); return err }, authn.ErrPermissionGrantRequired},
	}
	for _, operation := range operations {
		mock.ExpectBegin()
		mock.ExpectRollback()
		if err := operation.run(); !errors.Is(err, operation.want) {
			t.Fatalf("error=%v want=%v", err, operation.want)
		}
	}
	mock.ExpectBegin()
	mock.ExpectExec("SELECT id FROM t_user .* FOR UPDATE").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	mock.ExpectExec("UPDATE t_msg SET sender_id = NULL, updated_at").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	mock.ExpectExec("DELETE FROM t_user").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	mock.ExpectCommit()
	if err := m.Delete(t.Context(), 2); err != nil {
		t.Fatal(err)
	}
}

func (userPermissionPolicy) RequirePermissionEndpoint(ctx context.Context, method, path string) error {
	return userPermissionPolicy{}.RequirePermissionGrant(ctx)
}

func (userPermissionPolicy) RequirePermissionOperation(ctx context.Context, resource, operation string) error {
	return userPermissionPolicy{}.RequirePermissionGrant(ctx)
}

func expectDefaultUserPermissions(mock pgxmock.PgxPoolIface) {
	mock.ExpectExec("SELECT pg_advisory_xact_lock").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	mock.ExpectQuery("SELECT a.code FROM t_action AS a").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"code"}))
}

func TestDeleteReferenceFailuresRollBack(t *testing.T) {
	for _, stage := range []string{"lock", "detach", "delete", "commit"} {
		t.Run(stage, func(t *testing.T) {
			m, mock := newTestModule(t)
			failure := errors.New("injected failure")
			mock.ExpectBegin()
			steps := []string{"SELECT id FROM t_user .* FOR UPDATE", "UPDATE t_msg SET sender_id = NULL, updated_at", "DELETE FROM t_user"}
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
