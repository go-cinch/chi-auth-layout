package role

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
	actionmodule "{{ .Computed.module_name_final }}/internal/modules/action"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

const (
	testWordDashboard = "admin:read:dashboard:overview"
	testWordUserRead  = "admin:read:system:user"
	testWordUserAdd   = "admin:create:system:user"
	testWordRoleRead  = "admin:read:system:role"

	testGroupDashboard = "admin:dashboard:overview"
	testGroupUser      = "admin:system:user"
	testGroupRole      = "admin:system:role"
)

func newTestModule(t *testing.T) (*Module, *db.Store) {
	t.Helper()
	return newTestModuleWithStore(t, dbtest.Open(t))
}

func newTestModuleWithStore(t *testing.T, store *db.Store) (*Module, *db.Store) {
	t.Helper()
	limits, err := pagination.New(100, 100)
	if err != nil {
		t.Fatal(err)
	}
	return New(store, limits, actionmodule.New(store, limits, localization.New())), store
}

func clearRoles(t *testing.T, store *db.Store) {
	t.Helper()
	dbtest.Exec(t, store, `UPDATE t_user SET role_id = NULL; DELETE FROM t_role`)
}

func TestRoleExists(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	ctx := t.Context()

	created, err := m.Create(ctx, CreateRoleInput{Name: "Probe", Word: "probe_exists"})
	if err != nil {
		t.Fatal(err)
	}
	if exists, err := m.Exists(ctx, store.DB, created.ID); err != nil || !exists {
		t.Fatalf("exists(created) = %v, %v", exists, err)
	}
	if exists, err := m.Exists(ctx, store.DB, 999999); err != nil || exists {
		t.Fatalf("exists(missing) = %v, %v", exists, err)
	}

	rawModule, rawStore := newTestModuleWithStore(t, dbtest.OpenRaw(t))
	if _, err := rawModule.Exists(ctx, rawStore.DB, 1); err == nil {
		t.Fatal("expected database error")
	}
}

func TestRoleCRUD(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	ctx := t.Context()

	if _, err := m.Get(ctx, 0); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.Get(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, CreateRoleInput{}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	actionDashboard := dbtest.ActionCode(t, store, testWordDashboard)
	actionUserRead := dbtest.ActionCode(t, store, testWordUserRead)
	actionUserAdd := dbtest.ActionCode(t, store, testWordUserAdd)
	emptyBindings := []actionmodule.ResourceBinding{}
	if _, err := m.Create(ctx, CreateRoleInput{Name: "Both", Word: "both", ActionCodes: []string{actionDashboard}, ActionBindings: &emptyBindings}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, CreateRoleInput{Name: "Missing Action", Word: "missing_act", ActionCodes: []string{"MISSING1"}}); !errors.Is(err, ErrActionNotFound) {
		t.Fatalf("missing action on create: %v", err)
	}

	first, err := m.Create(ctx, CreateRoleInput{
		Name:        " Test Operator ",
		Word:        " test_operator ",
		ActionCodes: []string{actionUserRead, actionDashboard, actionUserRead},
	})
	if err != nil || first.Name != "Test Operator" || first.Word != "test_operator" || len(first.Actions) != 2 {
		t.Fatalf("create: %#v %v", first, err)
	}
	if !slices.Equal(first.ActionCodes, []string{actionDashboard, actionUserRead}) {
		t.Fatalf("action_codes = %v", first.ActionCodes)
	}

	// Duplicate word returns ErrConflict.
	if _, err := m.Create(ctx, CreateRoleInput{Name: "Dup", Word: "test_operator"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate create: %v", err)
	}

	loaded, err := m.Get(ctx, first.ID)
	if err != nil || loaded.ID != first.ID || len(loaded.Actions) != 2 {
		t.Fatalf("get: %#v %v", loaded, err)
	}

	// Update validation.
	if _, err := m.Update(ctx, first.ID, UpdateRoleInput{}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.Update(ctx, 0, UpdateRoleInput{}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	badName := "   "
	if _, err := m.Update(ctx, first.ID, UpdateRoleInput{Name: &badName}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	badWord := strings.Repeat("w", 51)
	if _, err := m.Update(ctx, first.ID, UpdateRoleInput{Word: &badWord}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	bothCodes := []string{actionDashboard}
	if _, err := m.Update(ctx, first.ID, UpdateRoleInput{ActionCodes: &bothCodes, ActionBindings: &emptyBindings}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}

	// Update name, word, and action codes.
	newName, newWord := "Updated Operator", "updated_operator"
	nextCodes := []string{actionUserAdd}
	updated, err := m.Update(ctx, first.ID, UpdateRoleInput{Name: &newName, Word: &newWord, ActionCodes: &nextCodes})
	if err != nil || updated.Name != newName || updated.Word != newWord || !slices.Equal(updated.ActionCodes, nextCodes) || len(updated.Actions) != 1 {
		t.Fatalf("update: %#v %v", updated, err)
	}

	// Clearing all action codes removes role-action relations.
	emptyCodes := []string{}
	cleared, err := m.Update(ctx, first.ID, UpdateRoleInput{ActionCodes: &emptyCodes})
	if err != nil || len(cleared.ActionCodes) != 0 || len(cleared.Actions) != 0 {
		t.Fatalf("clear actions: %#v %v", cleared, err)
	}

	missingCodes := []string{"MISSING1"}
	if _, err := m.Update(ctx, first.ID, UpdateRoleInput{ActionCodes: &missingCodes}); !errors.Is(err, ErrActionNotFound) {
		t.Fatalf("update missing action: %v", err)
	}
	if _, err := m.Update(ctx, 999999, UpdateRoleInput{Name: &newName}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing role: %v", err)
	}

	// Duplicate word on update returns ErrConflict.
	second, err := m.Create(ctx, CreateRoleInput{Name: "Second", Word: "test_second"})
	if err != nil {
		t.Fatal(err)
	}
	dupWord := second.Word
	if _, err := m.Update(ctx, first.ID, UpdateRoleInput{Word: &dupWord}); !errors.Is(err, ErrConflict) {
		t.Fatalf("update conflict: %v", err)
	}

	// Delete detaches assigned users and removes deduplicated role ids.
	dbtest.SeedParticipants(t, store)
	dbtest.Exec(t, store, `UPDATE t_user SET role_id = $1 WHERE id = 2`, first.ID)
	if err := m.Delete(ctx, -1); !errors.Is(err, ErrIDs) {
		t.Fatal(err)
	}
	if err := m.Delete(ctx); !errors.Is(err, ErrIDs) {
		t.Fatal(err)
	}
	if err := m.Delete(ctx, first.ID, second.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	var assignedRole *int64
	if err := store.DB.QueryRow(ctx, `SELECT role_id FROM t_user WHERE id = 2`).Scan(&assignedRole); err != nil || assignedRole != nil {
		t.Fatalf("user role_id not detached: %v %v", assignedRole, err)
	}
	if err := m.Delete(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing delete: %v", err)
	}
}

func TestRoleListFiltersAndLookups(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	ctx := t.Context()
	clearRoles(t, store)

	actionDashboard := dbtest.ActionCode(t, store, testWordDashboard)
	actionUserRead := dbtest.ActionCode(t, store, testWordUserRead)
	actionUserAdd := dbtest.ActionCode(t, store, testWordUserAdd)
	actionRoleRead := dbtest.ActionCode(t, store, testWordRoleRead)
	rEmpty, err := m.Create(ctx, CreateRoleInput{Name: "Empty 100%_!", Word: "empty_role"})
	if err != nil {
		t.Fatal(err)
	}
	rReader, err := m.Create(ctx, CreateRoleInput{
		Name:        "Reader",
		Word:        "reader",
		ActionCodes: []string{actionDashboard, actionUserRead},
	})
	if err != nil {
		t.Fatal(err)
	}
	rEditor, err := m.Create(ctx, CreateRoleInput{
		Name:        "Editor",
		Word:        "editor",
		ActionCodes: []string{actionDashboard, actionUserRead, actionRoleRead},
	})
	if err != nil {
		t.Fatal(err)
	}

	size := int32(10)
	// Full list batches actions and handles empty actions cleanly.
	all, err := m.List(ctx, ListRolesInput{PageSize: &size})
	if err != nil || all.Total != 3 || len(all.Items) != 3 {
		t.Fatalf("list all: %#v %v", all, err)
	}
	if all.Items[0].ID != rEditor.ID || len(all.Items[0].Actions) != 3 ||
		all.Items[1].ID != rReader.ID || len(all.Items[1].Actions) != 2 ||
		all.Items[2].ID != rEmpty.ID || all.Items[2].Actions == nil || len(all.Items[2].Actions) != 0 {
		t.Fatalf("list ordering/actions: %#v", all.Items)
	}

	// Keyword LIKE escaping matches special chars.
	escaped, err := m.List(ctx, ListRolesInput{Q: "100%_!", PageSize: &size})
	if err != nil || escaped.Total != 1 || escaped.Items[0].ID != rEmpty.ID {
		t.Fatalf("escaped q: %#v %v", escaped, err)
	}

	// Single and multi-value Word and ActionCode filters.
	byWord, err := m.List(ctx, ListRolesInput{Word: "read", PageSize: &size})
	if err != nil || byWord.Total != 1 || byWord.Items[0].ID != rReader.ID {
		t.Fatalf("single word: %#v %v", byWord, err)
	}
	byMulti, err := m.List(ctx, ListRolesInput{
		Word:       "reader, editor, READER",
		ActionCode: actionRoleRead + "," + actionUserAdd,
		PageSize:   &size,
	})
	if err != nil || byMulti.Total != 1 || byMulti.Items[0].ID != rEditor.ID {
		t.Fatalf("multi word+action: %#v %v", byMulti, err)
	}
	bySingleAction, err := m.List(ctx, ListRolesInput{ActionCode: actionDashboard, PageSize: &size})
	if err != nil || bySingleAction.Total != 2 {
		t.Fatalf("single action: %#v %v", bySingleAction, err)
	}

	// GroupsAll matches roles containing ALL requested groups (with deduplication and complete action lists).
	assigned := true
	page1, pageSize1 := int32(1), int32(1)
	byGroups, err := m.List(ctx, ListRolesInput{
		Name:           "Editor",
		HasPermissions: &assigned,
		GroupsAll:      []string{testGroupDashboard, testGroupUser, testGroupRole, testGroupUser},
		Page:           &page1,
		PageSize:       &pageSize1,
	})
	if err != nil || byGroups.Total != 1 || len(byGroups.Items) != 1 || len(byGroups.Items[0].Actions) != 3 {
		t.Fatalf("groups_all: %#v %v", byGroups, err)
	}

	// Out-of-range page size, offset past end, and NUL rejection.
	zero := int32(0)
	emptyRange, err := m.List(ctx, ListRolesInput{PageSize: &zero})
	if err != nil || len(emptyRange.Items) != 0 {
		t.Fatalf("range: %#v %v", emptyRange, err)
	}
	farPage := int32(50)
	pastEnd, err := m.List(ctx, ListRolesInput{Page: &farPage, PageSize: &size})
	if err != nil || pastEnd.Total != 3 || len(pastEnd.Items) != 0 {
		t.Fatalf("past end: %#v %v", pastEnd, err)
	}
	for _, invalid := range []ListRolesInput{
		{Q: "a\x00b"}, {Name: "a\x00b"}, {Word: "a\x00b"}, {ActionCode: "a\x00b"},
	} {
		if _, err := m.List(ctx, invalid); !errors.Is(err, ErrInvalid) {
			t.Fatalf("NUL list %+v: %v", invalid, err)
		}
	}

	// LookupRecords and LookupSummaries.
	if items, err := m.LookupRecords(ctx, store.DB, nil); err != nil || len(items) != 0 {
		t.Fatalf("empty LookupRecords: %v %v", items, err)
	}
	records, err := m.LookupRecords(ctx, store.DB, []int64{rReader.ID, rEditor.ID, rReader.ID})
	if err != nil || len(records) != 2 || len(records[rEditor.ID].ActionCodes) != 3 {
		t.Fatalf("LookupRecords: %v %v", records, err)
	}
	if _, err := m.LookupRecords(ctx, store.DB, []int64{rReader.ID, 999999}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing LookupRecords: %v", err)
	}

	if summaries, err := m.LookupSummaries(ctx, store.DB, nil); err != nil || len(summaries) != 0 {
		t.Fatalf("empty LookupSummaries: %v %v", summaries, err)
	}
	summaries, err := m.LookupSummaries(ctx, store.DB, []int64{rReader.ID, rEditor.ID, rReader.ID})
	if err != nil || len(summaries) != 2 || summaries[rEditor.ID].Word != "editor" {
		t.Fatalf("LookupSummaries: %v %v", summaries, err)
	}
	if _, err := m.LookupSummaries(ctx, store.DB, []int64{rReader.ID, 999999}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing LookupSummaries: %v", err)
	}

	// Helpers and database error branches.
	if got := like("a%b"); got != "%a!%b%" {
		t.Fatal(got)
	}
	if !errors.Is(mapWriteError(&pgconn.PgError{Code: "23505"}), ErrConflict) {
		t.Fatal("unique not mapped")
	}
	if !errors.Is(mapWriteError(&pgconn.PgError{Code: "23503", ConstraintName: "fk_role_action_relation_action"}), ErrActionNotFound) {
		t.Fatal("fk not mapped")
	}

	rawModule, rawStore := newTestModuleWithStore(t, dbtest.OpenRaw(t))
	if _, err := rawModule.List(ctx, ListRolesInput{}); err == nil {
		t.Fatal("expected list error")
	}
	if _, err := rawModule.LookupRecords(ctx, rawStore.DB, []int64{1}); err == nil {
		t.Fatal("expected LookupRecords error")
	}
	if _, err := rawModule.LookupSummaries(ctx, rawStore.DB, []int64{1}); err == nil {
		t.Fatal("expected LookupSummaries error")
	}
}

type rolePermissionPolicy struct {
	grant      bool
	manageable map[int64]bool
}

func (p rolePermissionPolicy) RequirePermissionGrant(context.Context) error {
	if !p.grant {
		return authn.ErrPermissionGrantRequired
	}
	return nil
}

func (rolePermissionPolicy) LockPermissionMutation(context.Context) error { return nil }

func (p rolePermissionPolicy) RequirePermissionEndpoint(ctx context.Context, method, path string) error {
	return p.RequirePermissionGrant(ctx)
}

func (p rolePermissionPolicy) RequirePermissionOperation(ctx context.Context, resource, operation string) error {
	return p.RequirePermissionGrant(ctx)
}

func (p rolePermissionPolicy) RequireActionCodesAllowed(ctx context.Context, _ []string) error {
	return p.RequirePermissionGrant(ctx)
}

func (p rolePermissionPolicy) RequireRoleAllowed(ctx context.Context, _ int64) error {
	return p.RequirePermissionGrant(ctx)
}

func (p rolePermissionPolicy) RequireRolesAllowed(ctx context.Context, _ []int64) error {
	return p.RequirePermissionGrant(ctx)
}

func (p rolePermissionPolicy) RequireUserAllowed(ctx context.Context, _ int64) error {
	return p.RequirePermissionGrant(ctx)
}

func (p rolePermissionPolicy) RequireUsersAllowed(ctx context.Context, _ []int64) error {
	return p.RequirePermissionGrant(ctx)
}

func (p rolePermissionPolicy) RequireUserGroupAllowed(ctx context.Context, _ int64) error {
	return p.RequirePermissionGrant(ctx)
}

func (p rolePermissionPolicy) RequireUserGroupsAllowed(ctx context.Context, _ []int64) error {
	return p.RequirePermissionGrant(ctx)
}

func (p rolePermissionPolicy) ManageableUsers(context.Context, []int64) (map[int64]bool, error) {
	return nil, nil
}

func (p rolePermissionPolicy) ManageableRoles(_ context.Context, ids []int64) (map[int64]bool, error) {
	if p.manageable == nil {
		return nil, nil
	}
	out := make(map[int64]bool, len(ids))
	for _, id := range ids {
		out[id] = p.manageable[id]
	}
	return out, nil
}

func (p rolePermissionPolicy) ManageableUserGroups(context.Context, []int64) (map[int64]bool, error) {
	return nil, nil
}

func (p rolePermissionPolicy) ManageableActions(context.Context, []int64) (map[int64]bool, error) {
	return nil, nil
}

func authenticatedContext(t *testing.T) context.Context {
	t.Helper()
	mgr, err := authn.New("test", "01234567890123456789012345678901", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := mgr.Issue(authn.Identity{
		Methods:           authn.Methods{Primary: authn.Password},
		UserID:            1,
		Username:          "super",
		Code:              "SUPER001",
		SessionID:         "sess-1",
		CredentialVersion: 1,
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

func TestRoleGrantPolicyAndManageable(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	ctx := authenticatedContext(t)

	seed, err := m.Create(ctx, CreateRoleInput{Name: "Managed", Word: "managed_role"})
	if err != nil {
		t.Fatal(err)
	}

	m.SetPermissionAdministration(rolePermissionPolicy{grant: false, manageable: map[int64]bool{seed.ID: false}})
	codes := []string{dbtest.ActionCode(t, store, testWordDashboard)}
	if _, err := m.Create(ctx, CreateRoleInput{Name: "Denied", Word: "denied_role", ActionCodes: codes}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("create denied: %v", err)
	}
	if _, err := m.Update(ctx, seed.ID, UpdateRoleInput{ActionCodes: &codes}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("update denied: %v", err)
	}
	if err := m.Delete(ctx, seed.ID); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("delete denied: %v", err)
	}

	got, err := m.Get(ctx, seed.ID)
	if err != nil || got.Manageable == nil || *got.Manageable {
		t.Fatalf("manageable=false get: %#v %v", got, err)
	}

	m.SetPermissionAdministration(rolePermissionPolicy{grant: true, manageable: map[int64]bool{seed.ID: true}})
	got, err = m.Get(ctx, seed.ID)
	if err != nil || got.Manageable == nil || !*got.Manageable {
		t.Fatalf("manageable=true get: %#v %v", got, err)
	}
	if err := m.Delete(ctx, seed.ID); err != nil {
		t.Fatalf("delete allowed: %v", err)
	}
}
