package usergroup

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
	actionmodule "{{ .Computed.module_name_final }}/internal/modules/action"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
	rolemodule "{{ .Computed.module_name_final }}/internal/modules/role"
	usermodule "{{ .Computed.module_name_final }}/internal/modules/user"
)

func newTestModule(t *testing.T) (*Module, *db.Store) {
	t.Helper()
	store := dbtest.Open(t)
	dbtest.SeedParticipants(t, store)
	return newModuleWithStore(t, store), store
}

func newRawTestModule(t *testing.T) *Module {
	t.Helper()
	return newModuleWithStore(t, dbtest.OpenRaw(t))
}

func newModuleWithStore(t *testing.T, store *db.Store) *Module {
	t.Helper()
	limits, err := pagination.New(100, 100)
	if err != nil {
		t.Fatal(err)
	}
	actions := actionmodule.New(store, limits, localization.New())
	roles := rolemodule.New(store, limits, actions)
	users := usermodule.New(store, limits, nil, nil, actions, roles)
	return New(store, limits, actions, users)
}

func clearGroups(t *testing.T, store *db.Store) {
	t.Helper()
	dbtest.Exec(t, store, `DELETE FROM t_user_group`)
}

const (
	testWordAdminDefault = "admin:default:system:default"
	testWordH5Default    = "h5:default:system:default"
)

func TestUserGroupCRUD(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearGroups(t, store)
	ctx := t.Context()
	adminDefault := dbtest.ActionCode(t, store, testWordAdminDefault)

	if _, err := m.Get(ctx, 0); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.Get(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}

	if _, err := m.Create(ctx, CreateUserGroupInput{}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, CreateUserGroupInput{
		Name:           "ConflictInput",
		Word:           "conflict-input",
		ActionCodes:    []string{adminDefault},
		ActionBindings: &[]actionmodule.ResourceBinding{},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, CreateUserGroupInput{Name: "BadFields", Word: "bad-fields"}, "unknown"); err == nil {
		t.Fatal("expected invalid field error")
	}

	created, err := m.Create(ctx, CreateUserGroupInput{Name: " Auditors ", Word: " auditor "})
	if err != nil || created.ID <= 0 || created.Name != "Auditors" || created.Word != "auditor" || created.MemberCount == nil || *created.MemberCount != 0 || created.MemberPreview == nil || created.Users != nil {
		t.Fatalf("create: %#v %v", created, err)
	}

	got, err := m.Get(ctx, created.ID)
	if err != nil || got.Name != "Auditors" || got.Word != "auditor" || got.MemberCount == nil || *got.MemberCount != 0 || got.MemberPreview == nil || got.Users != nil {
		t.Fatalf("get: %#v %v", got, err)
	}

	if _, err := m.Create(ctx, CreateUserGroupInput{Name: "Duplicate", Word: "auditor"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate create = %v, want ErrConflict", err)
	}
	if _, err := m.Create(ctx, CreateUserGroupInput{Name: "BadAction", Word: "bad-action", ActionCodes: []string{"NOEXIST1"}}); !errors.Is(err, ErrActionNotFound) {
		t.Fatalf("missing action create = %v, want ErrActionNotFound", err)
	}
	if _, err := m.Create(ctx, CreateUserGroupInput{Name: "BadUser", Word: "bad-user", UserIDs: []int64{999999}}); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("missing user create = %v, want ErrUserNotFound", err)
	}
	if _, err := m.Create(ctx, CreateUserGroupInput{Name: "NegUser", Word: "neg-user", UserIDs: []int64{-1}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("negative user create = %v, want ErrInvalid", err)
	}

	name := "Updated"
	word := "auditor-v2"
	if _, err := m.Update(ctx, created.ID, UpdateUserGroupInput{}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	empty := " "
	if _, err := m.Update(ctx, created.ID, UpdateUserGroupInput{Name: &empty}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.Update(ctx, created.ID, UpdateUserGroupInput{Word: &empty}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.Update(ctx, created.ID, UpdateUserGroupInput{Name: &name}, "unknown"); err == nil {
		t.Fatal("expected invalid field error")
	}
	if _, err := m.Update(ctx, created.ID, UpdateUserGroupInput{
		ActionCodes:    &[]string{adminDefault},
		ActionBindings: &[]actionmodule.ResourceBinding{},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}

	updated, err := m.Update(ctx, created.ID, UpdateUserGroupInput{Name: &name, Word: &word})
	if err != nil || updated.Name != "Updated" || updated.Word != "auditor-v2" {
		t.Fatalf("update: %#v %v", updated, err)
	}
	if _, err := m.Update(ctx, 999999, UpdateUserGroupInput{Name: &name}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing group update = %v, want ErrNotFound", err)
	}

	missingUsers := []int64{999999}
	if _, err := m.Update(ctx, created.ID, UpdateUserGroupInput{AddUserIDs: &missingUsers}); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("missing user update = %v, want ErrUserNotFound", err)
	}
	missingActions := []string{"NOEXIST1"}
	if _, err := m.Update(ctx, created.ID, UpdateUserGroupInput{ActionCodes: &missingActions}); !errors.Is(err, ErrActionNotFound) {
		t.Fatalf("missing action update = %v, want ErrActionNotFound", err)
	}

	second, err := m.Create(ctx, CreateUserGroupInput{Name: "Second", Word: "second"})
	if err != nil {
		t.Fatal(err)
	}
	dupWord := "second"
	if _, err := m.Update(ctx, created.ID, UpdateUserGroupInput{Word: &dupWord}); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflict word update = %v, want ErrConflict", err)
	}

	if err := m.Delete(ctx); !errors.Is(err, ErrIDs) {
		t.Fatal(err)
	}
	if err := m.Delete(ctx, 0); !errors.Is(err, ErrIDs) {
		t.Fatal(err)
	}
	if err := m.Delete(ctx, created.ID, second.ID, created.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Get(ctx, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted group still exists: %v", err)
	}
	if err := m.Delete(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestUserGroupAssociationsAndList(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearGroups(t, store)
	ctx := t.Context()

	adminDefault := dbtest.ActionCode(t, store, testWordAdminDefault)
	h5Default := dbtest.ActionCode(t, store, testWordH5Default)
	emptyGroup, err := m.Create(ctx, CreateUserGroupInput{Name: "Empty", Word: "empty"})
	if err != nil {
		t.Fatal(err)
	}
	readers, err := m.Create(ctx, CreateUserGroupInput{
		Name:        "Readers",
		Word:        "readers",
		ActionCodes: []string{adminDefault},
		UserIDs:     []int64{2},
	})
	if err != nil {
		t.Fatal(err)
	}
	editors, err := m.Create(ctx, CreateUserGroupInput{
		Name:        "Editors",
		Word:        "editors",
		ActionCodes: []string{h5Default, adminDefault},
		UserIDs:     []int64{2, 3},
	}, "id", "created_at", "updated_at", "name", "word", "action_codes", "actions", "users")
	if err != nil || len(editors.Actions) != 2 || len(editors.Users) != 2 || editors.Users[0].ID != 2 || editors.Users[1].ID != 3 {
		t.Fatalf("create associations: %#v %v", editors, err)
	}

	// List batches actions and users across pages.
	size := int32(10)
	list, err := m.List(ctx, ListUserGroupsInput{
		PageSize: &size,
		Fields:   report.Fields{"id", "created_at", "updated_at", "name", "word", "action_codes", "actions", "users"},
	})
	if err != nil || list.Total != 3 || len(list.Items) != 3 {
		t.Fatalf("list: %#v %v", list, err)
	}
	if list.Items[0].ID != editors.ID || len(list.Items[0].Actions) != 2 || len(list.Items[0].Users) != 2 {
		t.Fatalf("editors: %#v", list.Items[0])
	}
	if list.Items[1].ID != readers.ID || len(list.Items[1].Actions) != 1 || len(list.Items[1].Users) != 1 || list.Items[1].Users[0].ID != 2 {
		t.Fatalf("readers: %#v", list.Items[1])
	}
	if list.Items[2].ID != emptyGroup.ID || len(list.Items[2].Actions) != 0 || len(list.Items[2].Users) != 0 {
		t.Fatalf("empty: %#v", list.Items[2])
	}

	// Filter by name, single/multi word, single/multi action code, and out-of-range page.
	byName, err := m.List(ctx, ListUserGroupsInput{Name: "edit"})
	if err != nil || byName.Total != 1 || byName.Items[0].ID != editors.ID {
		t.Fatalf("byName: %#v %v", byName, err)
	}
	byWord, err := m.List(ctx, ListUserGroupsInput{Word: "read"})
	if err != nil || byWord.Total != 1 || byWord.Items[0].ID != readers.ID {
		t.Fatalf("byWord: %#v %v", byWord, err)
	}
	byMulti, err := m.List(ctx, ListUserGroupsInput{Word: "readers,editors,readers", ActionCode: adminDefault + "," + h5Default})
	if err != nil || byMulti.Total != 2 {
		t.Fatalf("byMulti: %#v %v", byMulti, err)
	}
	bySingleAction, err := m.List(ctx, ListUserGroupsInput{ActionCode: h5Default})
	if err != nil || bySingleAction.Total != 1 || bySingleAction.Items[0].ID != editors.ID {
		t.Fatalf("bySingleAction: %#v %v", bySingleAction, err)
	}
	invalidPage := int32(0)
	outOfRange, err := m.List(ctx, ListUserGroupsInput{Page: &invalidPage})
	if err != nil || len(outOfRange.Items) != 0 {
		t.Fatalf("range: %#v %v", outOfRange, err)
	}
	highPage := int32(50)
	beyondTotal, err := m.List(ctx, ListUserGroupsInput{Page: &highPage})
	if err != nil || beyondTotal.Total != 3 || len(beyondTotal.Items) != 0 {
		t.Fatalf("beyond total: %#v %v", beyondTotal, err)
	}
	if _, err := m.List(ctx, ListUserGroupsInput{Name: "bad\x00name"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("NUL filter: %v", err)
	}

	// Replace and clear actions and remove members.
	newCodes := []string{h5Default}
	replaced, err := m.Update(ctx, editors.ID, UpdateUserGroupInput{ActionCodes: &newCodes})
	if err != nil || len(replaced.ActionCodes) != 1 || replaced.ActionCodes[0] != h5Default {
		t.Fatalf("replace actions: %#v %v", replaced, err)
	}
	emptyCodes := []string{}
	removeUsers := []int64{2, 3}
	cleared, err := m.Update(ctx, editors.ID, UpdateUserGroupInput{ActionCodes: &emptyCodes, RemoveUserIDs: &removeUsers})
	if err != nil || *cleared.MemberCount != 0 || len(cleared.ActionCodes) != 0 {
		t.Fatalf("clear associations: %#v %v", cleared, err)
	}

	// Helpers.
	if got := like("a_b"); got != "%a!_b%" {
		t.Fatal(got)
	}
	if !errors.Is(mapWriteError(&pgconn.PgError{Code: "23505"}), ErrConflict) {
		t.Fatal("unique not mapped")
	}
	if !errors.Is(mapWriteError(&pgconn.PgError{Code: "23503", ConstraintName: "fk_user_group_action_relation_action"}), ErrActionNotFound) {
		t.Fatal("fk not mapped")
	}

	// Database errors propagate without partial results.
	rawModule := newRawTestModule(t)
	if _, err := rawModule.List(ctx, ListUserGroupsInput{}); err == nil {
		t.Fatal("expected list error on empty schema")
	}
}

type groupPermissionPolicy struct {
	grant      bool
	deniedUser int64
	manageable map[int64]bool
}

func (p groupPermissionPolicy) RequirePermissionGrant(context.Context) error {
	if !p.grant {
		return authn.ErrPermissionGrantRequired
	}
	return nil
}

func (groupPermissionPolicy) LockPermissionMutation(context.Context) error { return nil }

func (p groupPermissionPolicy) RequirePermissionEndpoint(ctx context.Context, _, _ string) error {
	return p.RequirePermissionGrant(ctx)
}

func (p groupPermissionPolicy) RequirePermissionOperation(ctx context.Context, _, _ string) error {
	return p.RequirePermissionGrant(ctx)
}

func (p groupPermissionPolicy) RequireUserGroupEditControl(ctx context.Context, _ string) error {
	return p.RequirePermissionGrant(ctx)
}

func (p groupPermissionPolicy) RequireActionCodesAllowed(ctx context.Context, _ []string) error {
	return p.RequirePermissionGrant(ctx)
}

func (p groupPermissionPolicy) RequireRoleAllowed(ctx context.Context, _ int64) error {
	return p.RequirePermissionGrant(ctx)
}

func (p groupPermissionPolicy) RequireRolesAllowed(ctx context.Context, _ []int64) error {
	return p.RequirePermissionGrant(ctx)
}

func (p groupPermissionPolicy) RequireUserAllowed(ctx context.Context, _ int64) error {
	return p.RequirePermissionGrant(ctx)
}

func (p groupPermissionPolicy) RequireUsersAllowed(ctx context.Context, ids []int64) error {
	if err := p.RequirePermissionGrant(ctx); err != nil {
		return err
	}
	if p.deniedUser > 0 {
		for _, id := range ids {
			if id == p.deniedUser {
				return authn.ErrPermissionGrantRequired
			}
		}
	}
	return nil
}

func (p groupPermissionPolicy) RequireUserGroupAllowed(ctx context.Context, _ int64) error {
	return p.RequirePermissionGrant(ctx)
}

func (p groupPermissionPolicy) RequireUserGroupsAllowed(ctx context.Context, _ []int64) error {
	return p.RequirePermissionGrant(ctx)
}

func (p groupPermissionPolicy) ManageableUsers(context.Context, []int64) (map[int64]bool, error) {
	return nil, nil
}

func (p groupPermissionPolicy) ManageableRoles(context.Context, []int64) (map[int64]bool, error) {
	return nil, nil
}

func (p groupPermissionPolicy) ManageableActions(context.Context, []int64) (map[int64]bool, error) {
	return nil, nil
}

func (p groupPermissionPolicy) ManageableUserGroups(_ context.Context, ids []int64) (map[int64]bool, error) {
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

func TestGroupMemberDominationAndGrantPolicy(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	ctx := t.Context()

	group, err := m.Create(ctx, CreateUserGroupInput{Name: "PolicyGroup", Word: "policy-group"})
	if err != nil {
		t.Fatal(err)
	}

	// Non-dominated member is denied on create, add, and remove.
	m.SetPermissionAdministration(groupPermissionPolicy{grant: true, deniedUser: 1, manageable: map[int64]bool{group.ID: true}})
	if _, err := m.Create(ctx, CreateUserGroupInput{Name: "Ops", Word: "ops-dom", UserIDs: []int64{1}}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("create with non-dominated member = %v, want ErrPermissionGrantRequired", err)
	}
	superior := []int64{1}
	if _, err := m.Update(ctx, group.ID, UpdateUserGroupInput{AddUserIDs: &superior}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("add non-dominated member = %v, want ErrPermissionGrantRequired", err)
	}
	if _, err := m.Update(ctx, group.ID, UpdateUserGroupInput{RemoveUserIDs: &superior}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("remove non-dominated member = %v, want ErrPermissionGrantRequired", err)
	}

	// Manageable enrichment reflects policy map on Get and List.
	authCtx := authenticatedContext(t)
	got, err := m.Get(authCtx, group.ID, "id", "manageable")
	if err != nil || got.Manageable == nil || !*got.Manageable {
		t.Fatalf("get manageable: %#v %v", got, err)
	}
	listed, err := m.List(authCtx, ListUserGroupsInput{Word: "policy-group", Fields: report.Fields{"id", "manageable"}})
	if err != nil || len(listed.Items) != 1 || listed.Items[0].Manageable == nil || !*listed.Items[0].Manageable {
		t.Fatalf("list manageable: %#v %v", listed, err)
	}

	// Deny all operations when grant is false.
	m.SetPermissionAdministration(groupPermissionPolicy{})
	ids := []int64{2}
	codes := []string{dbtest.ActionCode(t, store, testWordAdminDefault)}
	for _, op := range []func() error{
		func() error {
			_, err := m.Create(ctx, CreateUserGroupInput{Name: "Denied", Word: "denied", UserIDs: ids})
			return err
		},
		func() error {
			_, err := m.Update(ctx, group.ID, UpdateUserGroupInput{ActionCodes: &codes})
			return err
		},
		func() error {
			_, err := m.Update(ctx, group.ID, UpdateUserGroupInput{AddUserIDs: &ids})
			return err
		},
		func() error {
			_, err := m.Update(ctx, group.ID, UpdateUserGroupInput{RemoveUserIDs: &ids})
			return err
		},
		func() error { return m.Delete(ctx, group.ID) },
	} {
		if err := op(); !errors.Is(err, authn.ErrPermissionGrantRequired) {
			t.Fatalf("denied op = %v, want ErrPermissionGrantRequired", err)
		}
	}

	// Allow delete once grant is true.
	m.SetPermissionAdministration(groupPermissionPolicy{grant: true})
	if err := m.Delete(ctx, group.ID); err != nil {
		t.Fatal(err)
	}
}
