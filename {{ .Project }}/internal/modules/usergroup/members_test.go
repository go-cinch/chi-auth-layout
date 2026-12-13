package usergroup

import (
	"encoding/json"
	"errors"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestApplyMemberDelta(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearGroups(t, store)
	ctx := t.Context()

	group, err := m.Create(ctx, CreateUserGroupInput{Name: "Delta", Word: "delta"})
	if err != nil {
		t.Fatal(err)
	}
	if err := applyMemberDelta(ctx, m.store.DB, group.ID, []int64{5, 2, 3}, nil); err != nil {
		t.Fatal(err)
	}
	if err := applyMemberDelta(ctx, m.store.DB, group.ID, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := applyMemberDelta(ctx, m.store.DB, group.ID, []int64{999999}, nil); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("FK 23503 error = %v, want %v", err, ErrUserNotFound)
	}
	if err := applyMemberDelta(ctx, m.store.DB, group.ID, nil, []int64{3}); err != nil {
		t.Fatal(err)
	}
	size := int32(10)
	members, err := m.ListMembers(ctx, group.ID, ListMembersInput{PageSize: &size})
	if err != nil || members.Total != 2 || len(members.Items) != 2 || members.Items[0].ID != 2 || members.Items[1].ID != 5 {
		t.Fatalf("members after delta: %+v %v", members, err)
	}
}

func TestSelectedGroupFields(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearGroups(t, store)
	ctx := t.Context()

	group, err := m.Create(ctx, CreateUserGroupInput{Name: "Empty", Word: "empty"})
	if err != nil {
		t.Fatal(err)
	}

	for _, fields := range []report.Fields{
		{"member_count"},
		{"member_preview"},
		{"member_count", "member_preview"},
		{"actions"},
		{"users"},
		{"users", "member_count", "member_preview"},
	} {
		t.Run(fields[0]+string(rune(len(fields)+'0')), func(t *testing.T) {
			result, err := m.List(ctx, ListUserGroupsInput{Fields: fields})
			if err != nil || len(result.Items) != 1 {
				t.Fatalf("list %v: %+v %v", fields, result, err)
			}
			data, err := json.Marshal(result.Items[0])
			if err != nil {
				t.Fatal(err)
			}
			var object map[string]json.RawMessage
			if err := json.Unmarshal(data, &object); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"actions", "users", "member_count", "member_preview"} {
				value, ok := object[name]
				if ok != fields.Has(name) {
					t.Fatalf("%s: %s", name, data)
				}
				if ok && string(value) == "null" {
					t.Fatalf("selected empty value is null: %s", data)
				}
			}
		})
	}

	// Verify previewFromUsers caps preview at 5 members when full users are selected.
	_, err = m.Update(ctx, group.ID, UpdateUserGroupInput{AddUserIDs: &[]int64{1, 2, 3, 4, 5, 6}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := m.Get(ctx, group.ID, "users", "member_count", "member_preview")
	if err != nil || len(got.Users) != 6 || got.MemberCount == nil || *got.MemberCount != 6 || got.MemberPreview == nil || len(*got.MemberPreview) != 5 {
		t.Fatalf("preview from users: %+v %v", got, err)
	}

	for _, fields := range []report.Fields{
		{}, {"unknown"}, {"users", "users"},
	} {
		if _, err := m.List(ctx, ListUserGroupsInput{Fields: fields}); err == nil {
			t.Fatal("accepted invalid fields on list")
		}
		if _, err := m.Get(ctx, group.ID, fields...); err == nil {
			t.Fatal("accepted invalid fields on get")
		}
	}
}

func TestMemberPages(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearGroups(t, store)
	ctx := t.Context()

	// Insert a user with an underscore in username to verify ESCAPE '!' matching.
	dbtest.Exec(t, store, `INSERT INTO t_user (username, code, status) VALUES ('name_21', 'NAME0021', 1)`)
	var specialID int64
	if err := store.DB.QueryRow(ctx, `SELECT id FROM t_user WHERE username = 'name_21'`).Scan(&specialID); err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, store, `INSERT INTO t_user_security (user_id, password_hash) VALUES ($1, 'unused')`, specialID)

	group, err := m.Create(ctx, CreateUserGroupInput{Name: "Members", Word: "members", UserIDs: []int64{2, 3, 4, specialID}})
	if err != nil {
		t.Fatal(err)
	}

	p, s := int32(2), int32(2)
	page2, err := m.ListMembers(ctx, group.ID, ListMembersInput{Page: &p, PageSize: &s})
	if err != nil || page2.Total != 4 || len(page2.Items) != 2 || page2.Items[0].ID != 4 || page2.Items[1].ID != specialID {
		t.Fatalf("page2: %+v %v", page2, err)
	}

	filtered, err := m.ListMembers(ctx, group.ID, ListMembersInput{Q: " name_ "})
	if err != nil || filtered.Total != 1 || len(filtered.Items) != 1 || filtered.Items[0].ID != specialID {
		t.Fatalf("filtered: %+v %v", filtered, err)
	}

	p = 0
	if result, err := m.ListMembers(ctx, group.ID, ListMembersInput{Page: &p}); err != nil || result.Total != 0 || len(result.Items) != 0 {
		t.Fatalf("out of range: %+v %v", result, err)
	}
	if _, err := m.ListMembers(ctx, 0, ListMembersInput{}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.ListMembers(ctx, 999999, ListMembersInput{}); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}

	emptyGroup, err := m.Create(ctx, CreateUserGroupInput{Name: "Empty", Word: "empty-members"})
	if err != nil {
		t.Fatal(err)
	}
	if result, err := m.ListMembers(ctx, emptyGroup.ID, ListMembersInput{}); err != nil || result.Items == nil || result.Total != 0 {
		t.Fatalf("empty group: %+v %v", result, err)
	}

	if _, err := newRawTestModule(t).ListMembers(ctx, 1, ListMembersInput{}); err == nil {
		t.Fatal("expected database error on empty schema")
	}
}

func TestMemberDelta(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearGroups(t, store)
	ctx := t.Context()

	group, err := m.Create(ctx, CreateUserGroupInput{Name: "DeltaGroup", Word: "delta-group", UserIDs: []int64{4}})
	if err != nil {
		t.Fatal(err)
	}

	add, remove := []int64{3, 3, 2}, []int64{4}
	for _, input := range []UpdateUserGroupInput{
		{AddUserIDs: &add, RemoveUserIDs: &add},
		{AddUserIDs: &[]int64{-1}},
		{RemoveUserIDs: &[]int64{0}},
	} {
		if _, err := m.Update(ctx, group.ID, input); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid delta %+v = %v", input, err)
		}
	}

	result, err := m.Update(ctx, group.ID, UpdateUserGroupInput{AddUserIDs: &add, RemoveUserIDs: &remove}, "member_count")
	if err != nil || result.MemberCount == nil || *result.MemberCount != 2 || result.Users != nil {
		t.Fatalf("delta update: %+v %v", result, err)
	}

	missing := []int64{999999}
	if _, err := m.Update(ctx, group.ID, UpdateUserGroupInput{AddUserIDs: &missing}); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("missing member = %v", err)
	}
}
