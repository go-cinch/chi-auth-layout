package user

import (
	"context"
	"errors"
	"strings"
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
)

type passwordFailureClearerStub struct {
	ids []int64
	err error
}

func (s *passwordFailureClearerStub) Clear(_ context.Context, userID int64) error {
	s.ids = append(s.ids, userID)
	return s.err
}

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
	return New(store, limits, nil, nil, actions, rolemodule.New(store, limits, actions))
}

const (
	testWordAdminDefault = "admin:default:system:default"
	testWordH5Default    = "h5:default:system:default"
)

func TestUserCRUD(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	ctx := t.Context()
	adminDefault := dbtest.ActionCode(t, store, testWordAdminDefault)
	h5Default := dbtest.ActionCode(t, store, testWordH5Default)

	if _, err := m.Get(ctx, 0); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.Get(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	super, err := m.Get(ctx, 1)
	if err != nil || super.Username != "super" || super.Role == nil || len(super.Actions) == 0 {
		t.Fatalf("get super: %#v %v", super, err)
	}

	// Input validation on create, update, review, list.
	if _, err := m.Create(ctx, CreateUserInput{}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, CreateUserInput{Username: "   ", Password: "secret1"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("blank username: %v", err)
	}
	tooLongUsername := strings.Repeat("a", 257)
	if _, err := m.Create(ctx, CreateUserInput{Username: tooLongUsername, Password: "secret1"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("over-length username create: %v", err)
	}
	if _, err := m.Create(ctx, CreateUserInput{Username: "bad\x00user", Password: "secret1"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("NUL username create: %v", err)
	}
	if _, err := m.Create(ctx, CreateUserInput{
		Username:       "both-inputs",
		Password:       "secret1",
		ActionCodes:    []string{adminDefault},
		ActionBindings: &[]actionmodule.ResourceBinding{},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	for _, reserved := range userActionMetadataKeys {
		if _, err := m.Create(ctx, CreateUserInput{Username: "operator_meta", Password: "secret1", Metadata: map[string]any{reserved: true}}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("reserved metadata key %q on create: %v", reserved, err)
		}
	}
	if _, err := m.Create(ctx, CreateUserInput{Username: "operator_nul", Password: "secret1", Metadata: map[string]any{"note": "a\x00b"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("NUL metadata value on create: %v", err)
	}
	if _, err := m.Review(ctx, 1, "reject", "bad\x00reason"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("NUL review reason: %v", err)
	}
	if _, err := m.List(ctx, ListUsersInput{Username: "a\x00b"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("NUL list username: %v", err)
	}
	if _, err := m.Update(ctx, 1, UpdateUserInput{Username: &tooLongUsername}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("over-length username update: %v", err)
	}

	missingRole := int64(999999)
	if _, err := m.Create(ctx, CreateUserInput{Username: "no_role_user", Password: "secret1", RoleID: &missingRole}); !errors.Is(err, ErrRoleNotFound) {
		t.Fatalf("missing role create: %v", err)
	}
	negativeRole := int64(-1)
	if _, err := m.Create(ctx, CreateUserInput{Username: "neg_role_user", Password: "secret1", RoleID: &negativeRole}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("negative role create: %v", err)
	}
	if _, err := m.Create(ctx, CreateUserInput{Username: "no_action_user", Password: "secret1", ActionCodes: []string{"NOEXIST1"}}); !errors.Is(err, ErrActionNotFound) {
		t.Fatalf("missing action create: %v", err)
	}

	// Create with role, action codes, and metadata.
	roleID := int64(1)
	created, err := m.Create(ctx, CreateUserInput{
		Username:    " Fresh_Op ",
		Password:    "secret1",
		RoleID:      &roleID,
		ActionCodes: []string{adminDefault},
		Metadata:    map[string]any{"source": "admin"},
	})
	if err != nil || created.ID <= 0 || created.Username != "fresh_op" || created.Code == "" || created.Role == nil || created.Role.ID != 1 || len(created.Actions) == 0 || created.Metadata["source"] != "admin" {
		t.Fatalf("create: %#v %v", created, err)
	}

	// Duplicate username yields ErrConflict.
	if _, err := m.Create(ctx, CreateUserInput{Username: "fresh_op", Password: "secret1"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate create = %v, want ErrConflict", err)
	}

	// Update validation and full mutation.
	if _, err := m.Update(ctx, created.ID, UpdateUserInput{}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.Update(ctx, created.ID, UpdateUserInput{
		ActionCodes:    &[]string{adminDefault},
		ActionBindings: &[]actionmodule.ResourceBinding{},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Minute).UnixMilli()
	pastMetadata := map[string]any{"lock_expired_at": past}
	if _, err := m.Update(ctx, created.ID, UpdateUserInput{Metadata: &pastMetadata}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("reserved metadata update: %v", err)
	}
	if _, err := m.Update(ctx, created.ID, UpdateUserInput{RoleID: &missingRole}); !errors.Is(err, ErrRoleNotFound) {
		t.Fatalf("missing role update: %v", err)
	}
	if _, err := m.Update(ctx, created.ID, UpdateUserInput{ActionCodes: &[]string{"NOEXIST1"}}); !errors.Is(err, ErrActionNotFound) {
		t.Fatalf("missing action update: %v", err)
	}

	newName := " Updated_Op "
	if _, err := m.Update(ctx, 999999, UpdateUserInput{Username: &newName}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing user update: %v", err)
	}
	dupName := "super"
	if _, err := m.Update(ctx, created.ID, UpdateUserInput{Username: &dupName}); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflict username update: %v", err)
	}

	clearer := &passwordFailureClearerStub{}
	m.passwordFailures = clearer
	metadata := map[string]any{"source": "staff"}
	zeroRole := int64(0)
	replacedCodes := []string{h5Default}
	updated, err := m.Update(ctx, created.ID, UpdateUserInput{
		Username:    &newName,
		RoleID:      &zeroRole,
		ActionCodes: &replacedCodes,
		Metadata:    &metadata,
	})
	if err != nil || updated.Username != "updated_op" || updated.RoleID != nil || updated.Role != nil || len(updated.ActionCodes) != 1 || updated.ActionCodes[0] != h5Default || updated.Metadata["source"] != "staff" || len(clearer.ids) != 0 {
		t.Fatalf("full update: %#v clearer=%v err=%v", updated, clearer.ids, err)
	}

	emptyCodes := []string{}
	cleared, err := m.Update(ctx, created.ID, UpdateUserInput{ActionCodes: &emptyCodes})
	if err != nil || len(cleared.ActionCodes) != 0 {
		t.Fatalf("clear actions: %#v %v", cleared, err)
	}

	// Delete validation, deduplication, message detachment, and not-found.
	if err := m.Delete(ctx); !errors.Is(err, ErrIDs) {
		t.Fatal(err)
	}
	if err := m.Delete(ctx, 0); !errors.Is(err, ErrIDs) {
		t.Fatal(err)
	}
	second, err := m.Create(ctx, CreateUserInput{Username: "second_del", Password: "secret1"})
	if err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, store, `INSERT INTO t_msg (sender_id, type, scope, title, content) VALUES ($1, 1, 2, 'hello', 'body')`, created.ID)
	if err := m.Delete(ctx, created.ID, second.ID, created.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Get(ctx, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted user still exists: %v", err)
	}
	var detachedSender *int64
	if err := store.DB.QueryRow(ctx, `SELECT sender_id FROM t_msg WHERE title = 'hello'`).Scan(&detachedSender); err != nil || detachedSender != nil {
		t.Fatalf("sender_id not detached: %v %v", detachedSender, err)
	}
	if err := m.Delete(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestUserAccountActions(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	ctx := t.Context()

	user, err := m.Create(ctx, CreateUserInput{Username: "account_ops", Password: "secret1"})
	if err != nil {
		t.Fatal(err)
	}

	// Lock validation and lifecycle.
	if _, err := m.Lock(ctx, 0, 0); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.Lock(ctx, user.ID, -1); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Minute).UnixMilli()
	if _, err := m.Lock(ctx, user.ID, past); !errors.Is(err, ErrInvalid) {
		t.Fatalf("past lock expiration: %v", err)
	}
	if _, err := m.Lock(ctx, 999999, 0); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}

	future := time.Now().Add(time.Hour).UnixMilli()
	locked, err := m.Lock(ctx, user.ID, future)
	if err != nil || locked.Status != StatusLocked || locked.Metadata["lock_expired_at"] == nil {
		t.Fatalf("lock: %#v %v", locked, err)
	}
	// Locking an already-locked user fails with ErrInvalid.
	if _, err := m.Lock(ctx, user.ID, 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("double lock: %v", err)
	}

	// Unlock locked user, then fail unlocking an active user.
	unlocked, err := m.Unlock(ctx, user.ID)
	if err != nil || unlocked.Status != StatusActive || unlocked.Metadata["lock_expired_at"] != nil {
		t.Fatalf("unlock: %#v %v", unlocked, err)
	}
	if _, err := m.Unlock(ctx, user.ID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unlock active: %v", err)
	}
	if _, err := m.Unlock(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}

	// Pending account review: reject then approve.
	dbtest.Exec(t, store, `UPDATE t_user SET status = 0 WHERE id = $1`, user.ID)
	for _, tc := range []struct{ decision, reason string }{
		{"invalid", ""}, {"approve", "no reason allowed"}, {"reject", ""}, {"reject", "   "},
	} {
		if _, err := m.Review(ctx, user.ID, tc.decision, tc.reason); !errors.Is(err, ErrInvalid) {
			t.Fatalf("review %+v: %v", tc, err)
		}
	}
	rejected, err := m.Review(ctx, user.ID, "reject", "incomplete docs")
	if err != nil || rejected.Status != StatusPending || rejected.Metadata["reject_register_reason"] != "incomplete docs" {
		t.Fatalf("reject: %#v %v", rejected, err)
	}
	approved, err := m.Review(ctx, user.ID, "approve", "")
	if err != nil || approved.Status != StatusActive || approved.Metadata["reject_register_reason"] != nil {
		t.Fatalf("approve: %#v %v", approved, err)
	}
	if _, err := m.Review(ctx, user.ID, "approve", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("approve active user: %v", err)
	}
	if _, err := m.Review(ctx, 999999, "approve", ""); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}

	// Reset password clears failures (and logs warning if clearer fails).
	if _, err := m.ResetPassword(ctx, 0, "newpass1"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.ResetPassword(ctx, user.ID, "   "); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.ResetPassword(ctx, 999999, "newpass1"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	clearer := &passwordFailureClearerStub{}
	m.passwordFailures = clearer
	if _, err := m.ResetPassword(ctx, user.ID, "newpass1"); err != nil || len(clearer.ids) != 1 || clearer.ids[0] != user.ID {
		t.Fatalf("reset password: clearer=%v err=%v", clearer.ids, err)
	}
	clearer.err = errors.New("redis down")
	if _, err := m.ResetPassword(ctx, user.ID, "newpass2"); err != nil {
		t.Fatalf("reset password should ignore clearer error: %v", err)
	}
}

func TestUserListAndRelations(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	ctx := t.Context()

	// Create users with specific timestamps, statuses, and group membership.
	u1, err := m.Create(ctx, CreateUserInput{Username: "filter_alpha", Password: "secret1", ActionCodes: []string{dbtest.ActionCode(t, store, testWordAdminDefault)}})
	if err != nil {
		t.Fatal(err)
	}
	u2, err := m.Create(ctx, CreateUserInput{Username: "filter_beta", Password: "secret1"})
	if err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, store, `UPDATE t_user SET created_at = 1500, last_logged_in_at = 2500, status = 1 WHERE id = $1`, u1.ID)
	dbtest.Exec(t, store, `UPDATE t_user SET created_at = 5000, status = 0 WHERE id = $1`, u2.ID)
	var groupID int64
	if err := store.DB.QueryRow(ctx, `INSERT INTO t_user_group (name, word) VALUES ('FilterGroup', 'filter-group') RETURNING id`).Scan(&groupID); err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, store, `INSERT INTO t_user_user_group_relation (user_id, user_group_id) VALUES ($1, $2)`, u1.ID, groupID)

	// Filter by username + status.
	byName, err := m.List(ctx, ListUsersInput{Username: "filter_alpha", Statuses: []int16{StatusActive}})
	if err != nil || byName.Total != 1 || len(byName.Items) != 1 || byName.Items[0].ID != u1.ID {
		t.Fatalf("byName: %#v %v", byName, err)
	}

	// Filter by multi-code + statuses.
	byCodes, err := m.List(ctx, ListUsersInput{Code: u1.Code + "," + u2.Code, Statuses: []int16{StatusPending, StatusLocked}})
	if err != nil || byCodes.Total != 1 || byCodes.Items[0].ID != u2.ID {
		t.Fatalf("byCodes: %#v %v", byCodes, err)
	}

	// Filter by Q, CreatedFrom/To, LastLoggedInFrom/To, ExcludeUserGroupID.
	cFrom, cTo := int64(1000), int64(2000)
	lFrom, lTo := int64(2000), int64(3000)
	combined, err := m.List(ctx, ListUsersInput{
		Q:                "filter_",
		CreatedFrom:      &cFrom,
		CreatedTo:        &cTo,
		LastLoggedInFrom: &lFrom,
		LastLoggedInTo:   &lTo,
		Statuses:         []int16{StatusActive},
	})
	if err != nil || combined.Total != 1 || combined.Items[0].ID != u1.ID || combined.Items[0].LastLoggedInAt == nil || *combined.Items[0].LastLoggedInAt != 2500 {
		t.Fatalf("combined: %#v %v", combined, err)
	}

	excluded, err := m.List(ctx, ListUsersInput{Username: "filter_", ExcludeUserGroupID: &groupID})
	if err != nil || excluded.Total != 1 || excluded.Items[0].ID != u2.ID {
		t.Fatalf("excluded: %#v %v", excluded, err)
	}

	// Invalid ranges, out-of-range page, invalid status.
	for _, bounds := range [][2]int64{
		{-1, 1}, {1, -1}, {2, 1}, {1, 1}, {9007199254740992, 9007199254740993},
	} {
		if _, err := m.List(ctx, ListUsersInput{LastLoggedInFrom: &bounds[0], LastLoggedInTo: &bounds[1]}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted invalid last-login range %v: %v", bounds, err)
		}
		if _, err := m.List(ctx, ListUsersInput{CreatedFrom: &bounds[0], CreatedTo: &bounds[1]}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted invalid created range %v: %v", bounds, err)
		}
	}
	invalidPage := int32(-1)
	if result, err := m.List(ctx, ListUsersInput{Page: &invalidPage}); err != nil || len(result.Items) != 0 {
		t.Fatalf("range: %#v %v", result, err)
	}
	if _, err := m.List(ctx, ListUsersInput{Statuses: []int16{3}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid status: %v", err)
	}

	// Group member summaries and ID validation.
	summaries, err := m.SummariesByGroup(ctx, store.DB, groupID)
	if err != nil || len(summaries) != 1 || summaries[0].ID != u1.ID {
		t.Fatalf("SummariesByGroup: %#v %v", summaries, err)
	}
	byGroups, err := m.SummariesByGroups(ctx, store.DB, []int64{groupID})
	if err != nil || len(byGroups[groupID]) != 1 || byGroups[groupID][0].ID != u1.ID {
		t.Fatalf("SummariesByGroups: %#v %v", byGroups, err)
	}
	if emptyMap, err := m.SummariesByGroups(ctx, store.DB, nil); err != nil || len(emptyMap) != 0 {
		t.Fatalf("empty SummariesByGroups: %#v %v", emptyMap, err)
	}

	ids, err := m.ValidateIDs(ctx, store.DB, []int64{1, u1.ID, 1})
	if err != nil || len(ids) != 2 {
		t.Fatalf("ValidateIDs: %#v %v", ids, err)
	}
	if _, err := m.ValidateIDs(ctx, store.DB, []int64{999999}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing ValidateIDs: %v", err)
	}
	if _, err := m.ValidateIDs(ctx, store.DB, []int64{-1}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("negative ValidateIDs: %v", err)
	}
	if emptyIDs, err := m.ValidateIDs(ctx, store.DB, nil); err != nil || len(emptyIDs) != 0 {
		t.Fatalf("empty ValidateIDs: %#v %v", emptyIDs, err)
	}

	// DB error propagates without partial results.
	if result, err := newRawTestModule(t).List(ctx, ListUsersInput{}); err == nil || result != nil {
		t.Fatalf("expected error on empty schema: %#v %v", result, err)
	}
}

func TestUserPermissionSources(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	ctx := t.Context()

	adminDefault := dbtest.ActionCode(t, store, testWordAdminDefault)
	h5Default := dbtest.ActionCode(t, store, testWordH5Default)
	var roleID int64
	if err := store.DB.QueryRow(ctx, `INSERT INTO t_role (name, word) VALUES ('SourceRole', 'source-role') RETURNING id`).Scan(&roleID); err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, store, `INSERT INTO t_role_action_relation (role_id, action_id) SELECT $1, id FROM t_action WHERE code = $2`, roleID, h5Default)

	user, err := m.Create(ctx, CreateUserInput{
		Username:    "source_user",
		Password:    "secret1",
		RoleID:      &roleID,
		ActionCodes: []string{adminDefault},
	})
	if err != nil {
		t.Fatal(err)
	}

	var populatedGroupID, emptyGroupID int64
	if err := store.DB.QueryRow(ctx, `INSERT INTO t_user_group (name, word) VALUES ('PopGroup', 'pop-group') RETURNING id`).Scan(&populatedGroupID); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow(ctx, `INSERT INTO t_user_group (name, word) VALUES ('EmptyGroup', 'empty-group') RETURNING id`).Scan(&emptyGroupID); err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, store, `INSERT INTO t_user_group_action_relation (user_group_id, action_id) SELECT $1, id FROM t_action WHERE code = $2`, populatedGroupID, adminDefault)
	dbtest.Exec(t, store, `INSERT INTO t_user_user_group_relation (user_id, user_group_id) VALUES ($1, $2), ($1, $3)`, user.ID, populatedGroupID, emptyGroupID)

	got, err := m.GetSelected(ctx, user.ID, report.Fields{"id", "permission_sources"})
	if err != nil || got.PermissionSources == nil {
		t.Fatalf("permission sources: %#v %v", got, err)
	}
	sources := *got.PermissionSources
	if len(sources) != 4 {
		t.Fatalf("expected 4 sources (direct, role, 2 groups), got %+v", sources)
	}
	if sources[0].Kind != "direct" || len(sources[0].ActionCodes) == 0 || len(sources[0].Actions) == 0 {
		t.Fatalf("direct source: %+v", sources[0])
	}
	if sources[1].Kind != "role" || sources[1].ID != roleID || len(sources[1].ActionCodes) != 1 || sources[1].ActionCodes[0] != h5Default {
		t.Fatalf("role source: %+v", sources[1])
	}
	if sources[2].Kind != "group" || sources[2].ID != populatedGroupID || len(sources[2].ActionCodes) != 1 {
		t.Fatalf("populated group source: %+v", sources[2])
	}
	if sources[3].Kind != "group" || sources[3].ID != emptyGroupID || len(sources[3].ActionCodes) != 0 || len(sources[3].Actions) != 0 {
		t.Fatalf("empty group source: %+v", sources[3])
	}
}

func TestUserHelpers(t *testing.T) {
	t.Parallel()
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
	if !errors.Is(mapWriteError(&pgconn.PgError{Code: "23503", ConstraintName: "fk_user_role"}), ErrRoleNotFound) {
		t.Fatal("fk_user_role not mapped")
	}
	if !errors.Is(mapWriteError(&pgconn.PgError{Code: "23503", ConstraintName: "fk_user_action_relation_action"}), ErrActionNotFound) {
		t.Fatal("fk_user_action_relation_action not mapped")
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
	if _, err := encodeMetadata(map[string]any{"note": "bad\x00value"}); err == nil {
		t.Fatal("NUL metadata value was accepted")
	}
}

func TestStatusFilterSQLSubsets(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		statuses []int16
		wantSQL  string
	}{
		{"empty", nil, ""},
		{"pending", []int16{StatusPending}, "u.status = 0"},
		{"active", []int16{StatusActive}, "(u.status = 1 OR (u.status = 2 AND u.lock_expired_at BETWEEN 1 AND " + db.NowMSExpr + "))"},
		{"locked", []int16{StatusLocked}, "(u.status = 2 AND (u.lock_expired_at IS NULL OR u.lock_expired_at = 0 OR u.lock_expired_at > " + db.NowMSExpr + "))"},
		{"pending+active", []int16{StatusPending, StatusActive}, "(u.status IN (0, 1) OR (u.status = 2 AND u.lock_expired_at BETWEEN 1 AND " + db.NowMSExpr + "))"},
		{"pending+locked", []int16{StatusPending, StatusLocked}, "(u.status = 0 OR (u.status = 2 AND (u.lock_expired_at IS NULL OR u.lock_expired_at = 0 OR u.lock_expired_at > " + db.NowMSExpr + ")))"},
		{"active+locked", []int16{StatusActive, StatusLocked}, "u.status IN (1, 2)"},
		{"all", []int16{StatusPending, StatusActive, StatusLocked}, "u.status IN (0, 1, 2)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := statusFilterSQL(tc.statuses)
			if got != tc.wantSQL {
				t.Fatalf("got sql=%q; want sql=%q", got, tc.wantSQL)
			}
		})
	}
}

type userPermissionPolicy struct {
	allow      bool
	manageable map[int64]bool
}

func (p userPermissionPolicy) RequireUserEditControl(context.Context, string) error {
	if !p.allow {
		return authn.ErrPermissionGrantRequired
	}
	return nil
}

func (p userPermissionPolicy) RequireAllPermissions(context.Context) error {
	if !p.allow {
		return authn.ErrPermissionAdministrationRequired
	}
	return nil
}

func (p userPermissionPolicy) RequirePermissionGrant(context.Context) error {
	if !p.allow {
		return authn.ErrPermissionGrantRequired
	}
	return nil
}

func (userPermissionPolicy) LockPermissionMutation(context.Context) error { return nil }

func (p userPermissionPolicy) RequirePermissionEndpoint(ctx context.Context, _, _ string) error {
	return p.RequirePermissionGrant(ctx)
}

func (p userPermissionPolicy) RequirePermissionOperation(ctx context.Context, _, _ string) error {
	return p.RequirePermissionGrant(ctx)
}

func (p userPermissionPolicy) ManageableRoles(context.Context, []int64) (map[int64]bool, error) {
	return nil, nil
}

func (p userPermissionPolicy) ManageableUserGroups(context.Context, []int64) (map[int64]bool, error) {
	return nil, nil
}

func (p userPermissionPolicy) ManageableActions(context.Context, []int64) (map[int64]bool, error) {
	return nil, nil
}

func (p userPermissionPolicy) ManageableUsers(_ context.Context, ids []int64) (map[int64]bool, error) {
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

func TestUserAssignmentAndCredentialPolicies(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	ctx := t.Context()

	m.SetPermissionAdministration(userPermissionPolicy{})
	roleID := int64(1)
	codes := []string{dbtest.ActionCode(t, store, testWordAdminDefault)}
	username, password := "renamed-user", "new-password"
	operations := []struct {
		run  func() error
		want error
	}{
		{func() error {
			_, err := m.Create(ctx, CreateUserInput{Username: "plain-user", Password: "password1", RoleID: &roleID})
			return err
		}, authn.ErrPermissionGrantRequired},
		{func() error { _, err := m.Update(ctx, 2, UpdateUserInput{ActionCodes: &codes}); return err }, authn.ErrPermissionGrantRequired},
		{func() error { _, err := m.Update(ctx, 2, UpdateUserInput{Username: &username}); return err }, authn.ErrPermissionGrantRequired},
		{func() error { _, err := m.ResetPassword(ctx, 2, password); return err }, authn.ErrPermissionGrantRequired},
		{func() error { _, err := m.Lock(ctx, 2, 0); return err }, authn.ErrPermissionGrantRequired},
		{func() error { return m.Delete(ctx, 2) }, authn.ErrPermissionGrantRequired},
	}
	for _, operation := range operations {
		if err := operation.run(); !errors.Is(err, operation.want) {
			t.Fatalf("error=%v want=%v", err, operation.want)
		}
	}

	// Manageable enrichment populates Manageable on Get and List.
	authCtx := authenticatedContext(t)
	m.SetPermissionAdministration(userPermissionPolicy{allow: true, manageable: map[int64]bool{1: true}})
	got, err := m.Get(authCtx, 1)
	if err != nil || got.Manageable == nil || !*got.Manageable {
		t.Fatalf("get manageable: %#v %v", got, err)
	}
	listed, err := m.List(authCtx, ListUsersInput{Username: "super", Fields: report.Fields{"id", "manageable"}})
	if err != nil || len(listed.Items) != 1 || listed.Items[0].Manageable == nil || !*listed.Items[0].Manageable {
		t.Fatalf("list manageable: %#v %v", listed, err)
	}
}
