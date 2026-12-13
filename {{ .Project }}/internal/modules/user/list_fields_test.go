package user

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
	rolemodule "{{ .Computed.module_name_final }}/internal/modules/role"
)

func TestListFieldProjection(t *testing.T) {
	t.Parallel()
	store := dbtest.Open(t)
	// Nil association modules make accidental enrichment fail immediately.
	m := &Module{store: store, limits: pagination.Limits{MaxP: 10000, MaxS: 10000}}

	input := ListUsersInput{Username: "super", Fields: report.Fields{"username"}}
	value, err := m.List(t.Context(), input)
	if err != nil || len(value.Items) != 1 {
		t.Fatalf("items: %+v %v", value, err)
	}
	encoded, err := json.Marshal(value.Items[0])
	if err != nil || string(encoded) != `{"username":"super"}` {
		t.Fatalf("projection: %s %v", encoded, err)
	}

	for _, fields := range []report.Fields{ {}, {"unknown"}, {"username", "username"}} {
		input.Fields = fields
		if _, err := m.List(t.Context(), input); err == nil {
			t.Fatal("accepted invalid selector")
		}
	}

	handler := m.HTTP()
	for _, query := range []string{"f=", "f=unknown", "f=username,username", "f=username,", "f=username&f=username", "f=Key"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/?"+query, nil))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", query, response.Code, response.Body.String())
		}
	}

	// An empty selected page retains the normal pagination envelope.
	value, err = m.List(t.Context(), ListUsersInput{Username: "no_match_xyz", Fields: report.Fields{"username"}})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err = json.Marshal(value)
	if err != nil || string(encoded) != `{"items":[],"t":0,"p":1,"s":1}` {
		t.Fatalf("empty page: %s %v", encoded, err)
	}
}

func TestUserListSelectedEmail(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	ctx := t.Context()

	u1, err := m.Create(ctx, CreateUserInput{Username: "email_bound", Password: "secret1"})
	if err != nil {
		t.Fatal(err)
	}
	u2, err := m.Create(ctx, CreateUserInput{Username: "email_unbound", Password: "secret1"})
	if err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, store, `UPDATE t_user SET email = 'bound@example.test', email_verified_at = 1000 WHERE id = $1`, u1.ID)

	size := int32(2)
	value, err := m.List(ctx, ListUsersInput{
		Username: "email_",
		PageSize: &size,
		Fields:   report.Fields{"email"},
	})
	if err != nil || len(value.Items) != 2 {
		t.Fatalf("email list: %+v %v", value, err)
	}
	// Ordered by id DESC so u2 (nil) comes before u1 (bound).
	_ = u2
	encoded, err := json.Marshal(value.Items)
	if err != nil || string(encoded) != `[{"email":null},{"email":"bound@example.test"}]` {
		t.Fatalf("email projection: %s %v", encoded, err)
	}
}

func TestUserListSelectedRoleSummaryAndCodes(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	ctx := t.Context()

	var roleID int64
	if err := store.DB.QueryRow(ctx, `INSERT INTO t_role (name, word) VALUES ('Reader', 'reader_proj') RETURNING id`).Scan(&roleID); err != nil {
		t.Fatal(err)
	}
	_, err := m.Create(ctx, CreateUserInput{Username: "proj_a", Password: "secret1"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.Create(ctx, CreateUserInput{Username: "proj_b", Password: "secret1", RoleID: &roleID, ActionCodes: []string{dbtest.ActionCode(t, store, testWordAdminDefault)}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.Create(ctx, CreateUserInput{Username: "proj_c", Password: "secret1", RoleID: &roleID})
	if err != nil {
		t.Fatal(err)
	}

	size := int32(10)
	// role_summary without full role batches LookupSummaries.
	summaryPage, err := m.List(ctx, ListUsersInput{
		Username: "proj_",
		PageSize: &size,
		Fields:   report.Fields{"username", "role_summary"},
	})
	if err != nil || len(summaryPage.Items) != 3 {
		t.Fatalf("role_summary: %+v %v", summaryPage, err)
	}
	if summaryPage.Items[0].RoleSummary == nil || summaryPage.Items[0].RoleSummary.Word != "reader_proj" ||
		summaryPage.Items[1].RoleSummary == nil || summaryPage.Items[1].RoleSummary.Word != "reader_proj" ||
		summaryPage.Items[2].RoleSummary != nil {
		t.Fatalf("role_summary items: %+v", summaryPage.Items)
	}

	// Both role and role_summary derives summary from loaded role.
	bothPage, err := m.List(ctx, ListUsersInput{
		Username: "proj_b",
		PageSize: &size,
		Fields:   report.Fields{"username", "role", "role_summary", "metadata", "login_count", "wrong"},
	})
	if err != nil || len(bothPage.Items) != 1 || bothPage.Items[0].Role == nil || bothPage.Items[0].RoleSummary == nil || bothPage.Items[0].RoleSummary.ID != roleID {
		t.Fatalf("role+summary: %+v %v", bothPage, err)
	}

	// action_codes skips all association lookups.
	codesOnly := &Module{store: store, limits: m.limits}
	codePage, err := codesOnly.List(ctx, ListUsersInput{
		Username: "proj_b",
		PageSize: &size,
		Fields:   report.Fields{"action_codes"},
	})
	if err != nil || len(codePage.Items) != 1 || len(codePage.Items[0].ActionCodes) == 0 {
		t.Fatalf("action_codes: %+v %v", codePage, err)
	}
}

type missingRolesStub struct {
	keep map[int64]rolemodule.Role
}

func (s missingRolesStub) LookupSummaries(_ context.Context, _ db.SQLExecutor, ids []int64) (map[int64]rolemodule.Summary, error) {
	result := map[int64]rolemodule.Summary{}
	for _, id := range ids {
		if r, ok := s.keep[id]; ok {
			result[id] = rolemodule.Summary{ID: r.ID, Name: r.Name, Word: r.Word}
		}
	}
	return result, nil
}

func (s missingRolesStub) LookupRecords(_ context.Context, _ db.SQLExecutor, ids []int64) (map[int64]rolemodule.Role, error) {
	result := map[int64]rolemodule.Role{}
	for _, id := range ids {
		if r, ok := s.keep[id]; ok {
			result[id] = r
		}
	}
	return result, nil
}

func (s missingRolesStub) Lookup(_ context.Context, _ db.SQLExecutor, id int64) (*rolemodule.Role, error) {
	if r, ok := s.keep[id]; ok {
		return &r, nil
	}
	return nil, rolemodule.ErrNotFound
}

func (s missingRolesStub) Exists(_ context.Context, _ db.SQLExecutor, id int64) (bool, error) {
	_, ok := s.keep[id]
	return ok, nil
}

func TestUserGetAndListTolerateConcurrentlyDeletedRoles(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	ctx := t.Context()

	var survivingID, vanishedID int64
	if err := store.DB.QueryRow(ctx, `INSERT INTO t_role (name, word) VALUES ('Surviving', 'surviving_role') RETURNING id`).Scan(&survivingID); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow(ctx, `INSERT INTO t_role (name, word) VALUES ('Vanished', 'vanished_role') RETURNING id`).Scan(&vanishedID); err != nil {
		t.Fatal(err)
	}
	uVanished, err := m.Create(ctx, CreateUserInput{Username: "race_vanished", Password: "secret1", RoleID: &vanishedID})
	if err != nil {
		t.Fatal(err)
	}
	uSurviving, err := m.Create(ctx, CreateUserInput{Username: "race_surviving", Password: "secret1", RoleID: &survivingID})
	if err != nil {
		t.Fatal(err)
	}

	// Simulate vanishedID disappearing between t_user and t_role reads.
	m.roles = missingRolesStub{keep: map[int64]rolemodule.Role{
		survivingID: {ID: survivingID, Name: "Surviving", Word: "surviving_role"},
	}}

	got, err := m.Get(ctx, uVanished.ID)
	if err != nil || got.RoleID != nil || got.Role != nil {
		t.Fatalf("get with deleted role = %+v, err = %v", got, err)
	}

	size := int32(2)
	summaryPage, err := m.List(ctx, ListUsersInput{Username: "race_", PageSize: &size, Fields: report.Fields{"id", "role_summary"}})
	if err != nil || len(summaryPage.Items) != 2 ||
		summaryPage.Items[0].ID != uSurviving.ID || summaryPage.Items[0].RoleSummary == nil || summaryPage.Items[0].RoleSummary.ID != survivingID ||
		summaryPage.Items[1].ID != uVanished.ID || summaryPage.Items[1].RoleSummary != nil || summaryPage.Items[1].RoleID != nil {
		t.Fatalf("list role_summary with deleted role = %+v, err = %v", summaryPage, err)
	}

	rolePage, err := m.List(ctx, ListUsersInput{Username: "race_", PageSize: &size, Fields: report.Fields{"id", "role"}})
	if err != nil || len(rolePage.Items) != 2 ||
		rolePage.Items[0].ID != uSurviving.ID || rolePage.Items[0].Role == nil || rolePage.Items[0].Role.ID != survivingID ||
		rolePage.Items[1].ID != uVanished.ID || rolePage.Items[1].Role != nil || rolePage.Items[1].RoleID != nil {
		t.Fatalf("list role with deleted role = %+v, err = %v", rolePage, err)
	}
}
