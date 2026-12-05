package usergroup

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/pashagolub/pgxmock/v5"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/infra/db"
)

func TestListFieldProjection(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer mock.Close()
	// Nil association modules make accidental enrichment fail immediately.
	m := &Module{store: &db.Store{DB: mock}, limits: pagination.Limits{MaxP: 10000, MaxS: 10000}}
	input := ListUserGroupsInput{Fields: report.Fields{"name"}}
	mock.ExpectQuery("SELECT COUNT.*FROM t_user_group").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(1))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT name FROM t_user_group")).WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"name"}).AddRow(""))
	value, err := m.List(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if len(value.Items) != 1 {
		t.Fatalf("items: %+v", value)
	}
	encoded, err := json.Marshal(value.Items[0])
	if err != nil || string(encoded) != `{"name":""}` {
		t.Fatalf("projection: %s %v", encoded, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	for _, fields := range []report.Fields{
		{}, {"unknown"}, {"name", "name"}} {
		input.Fields = fields
		if _, err := m.List(t.Context(), input); err == nil {
			t.Fatal("accepted invalid selector")
		}
	}

	handler := m.HTTP()

	for _, query := range []string{"f=", "f=unknown", "f=name,name", "f=name,", "f=name&f=name", "f=Key"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/?"+query, nil))
		if response.Code != 400 {
			t.Fatalf("%s: %d %s", query, response.Code, response.Body.String())
		}
	}
	// An empty selected page retains the normal pagination envelope.
	input.Fields = report.Fields{"name"}
	mock.ExpectQuery("SELECT COUNT.*FROM t_user_group").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(0))

	value, err = m.List(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err = json.Marshal(value)
	if err != nil || string(encoded) != `{"items":[],"t":0,"p":1,"s":1}` {
		t.Fatalf("empty page: %s %v", encoded, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestGroupScalarAndMemberProjection(t *testing.T) {
	m, mock := newTestModule(t)
	mock.ExpectQuery("SELECT COUNT").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(1))
	// The internal id is loaded for the aggregate but omitted from JSON.
	mock.ExpectQuery("SELECT name, id FROM t_user_group").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"name", "id"}).AddRow("group", 1))
	mock.ExpectQuery("SELECT g.id,.*FROM unnest").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"id", "count"}).AddRow(1, 0))
	value, err := m.List(t.Context(), ListUserGroupsInput{Fields: report.Fields{"name", "member_count"}})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(value.Items[0])
	if err != nil || string(encoded) != `{"member_count":0,"name":"group"}` {
		t.Fatalf("%s %v", encoded, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestGroupScalarAndEmptyActions(t *testing.T) {
	m, mock := newTestModule(t)
	mock.ExpectQuery("SELECT COUNT").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(1))
	mock.ExpectQuery("SELECT name, action FROM t_user_group").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"name", "action"}).AddRow("group", ""))
	value, err := m.List(t.Context(), ListUserGroupsInput{Fields: report.Fields{"name", "actions"}})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(value.Items[0])
	if err != nil || string(encoded) != `{"actions":[],"name":"group"}` {
		t.Fatalf("%s %v", encoded, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestGroupSelectedCodesSkipAssociations(t *testing.T) {
	m, mock := newTestModule(t)
	mock.ExpectQuery("SELECT COUNT").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(1))
	mock.ExpectQuery("SELECT action FROM t_user_group").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"action"}).AddRow("READ,WRITE"))
	value, err := m.List(t.Context(), ListUserGroupsInput{Fields: report.Fields{"action_codes"}})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(value.Items[0])
	if err != nil || string(encoded) != `{"action_codes":["READ","WRITE"]}` {
		t.Fatalf("%s %v", encoded, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSelectedActionSummariesSkipRules(t *testing.T) {
	m, mock := newTestModule(t)
	size := int32(2)
	mock.ExpectQuery("SELECT COUNT").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"total"}).AddRow(2))
	mock.ExpectQuery("SELECT name, action FROM t_user_group").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"name", "action"}).AddRow("assigned", "WRITE,READ,MISSING").AddRow("empty", ""))
	mock.ExpectQuery("SELECT code, word, action_group, config - 'ui' - 'endpoints' FROM t_action WHERE code = ANY").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"code", "word", "action_group", "config"}).AddRow("READ", "Read", "Demo", `{}`).AddRow("WRITE", "Write", "Demo", `{}`))
	value, err := m.List(t.Context(), ListUserGroupsInput{PageSize: &size, Fields: report.Fields{"name", "action_summaries"}})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(value.Items)
	if err != nil || string(encoded) != `[{"action_summaries":[{"code":"WRITE","name":"Write","group":"Demo"},{"code":"READ","name":"Read","group":"Demo"}],"name":"assigned"},{"action_summaries":[],"name":"empty"}]` {
		t.Fatalf("%s %v", encoded, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
