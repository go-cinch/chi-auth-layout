package msg

import (
	"context"

	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pashagolub/pgxmock/v5"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/infra/db"
)

func testModule(t *testing.T) (*Module, pgxmock.PgxPoolIface) {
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
	limits, _ := pagination.New(100, 100)
	return New(&db.Store{DB: mock}, limits), mock
}

func messageRows(scope string) *pgxmock.Rows {
	now := time.Now()
	return pgxmock.NewRows([]string{"id", "created_at", "updated_at", "title", "content", "type", "scope", "sender_id", "published_at", "expired_at", "read_at"}).AddRow(1, now.UnixMilli(), now.UnixMilli(), "title", "body", "notice", scope, new(int64(1)), now.UnixMilli(), now.Add(time.Hour).UnixMilli(), now.UnixMilli())
}

func TestCreate(t *testing.T) {
	for _, scope := range []string{"all", "targeted"} {
		t.Run(scope, func(t *testing.T) {
			m, mock := testModule(t)
			input := CreateInput{Title: " title ", Content: " body ", Type: "notice", Scope: scope}
			if scope == "targeted" {
				input.RecipientIDs = []int64{2, 2}
			}
			expiry := time.Now().Add(time.Hour).UnixMilli()
			input.ExpiredAt = &expiry
			expectStatusTx(mock)
			expectStatusRefresh(mock)
			mock.ExpectQuery("INSERT INTO t_msg").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"id", "published_at"}).AddRow(1, time.Now().UnixMilli()))
			if scope == "targeted" {
				mock.ExpectExec("INSERT INTO t_msg_recipient").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
			}
			expectStatusRefresh(mock) // Increment after successful delivery.
			mock.ExpectQuery("SELECT .* FROM t_msg m WHERE").WithArgs(anySQLArgs{}).WillReturnRows(messageRows(scope))
			if scope == "targeted" {
				mock.ExpectQuery("SELECT r.user_id").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"user_id", "username", "code"}).AddRow(2, "guest", "ABCDEFGH"))
			}
			mock.ExpectCommit()
			value, err := m.Create(t.Context(), 1, input)
			if err != nil || value.Title != "title" || value.ExpiredAt == nil || value.ReadAt == nil {
				t.Fatalf("create: %#v %v", value, err)
			}
		})
	}
	m, mock := testModule(t)
	for _, input := range []CreateInput{
		{}, {Title: "x", Content: "x", Scope: "other", Type: "system"}, {Title: "x", Content: "x", Scope: "targeted", Type: "system"}, {Title: "x", Content: "x", Scope: "all", Type: "system", RecipientIDs: []int64{1}}, {Title: "x", Content: "x", Scope: "targeted", Type: "system", RecipientIDs: []int64{-1}},
	} {
		if _, err := m.Create(t.Context(), 1, input); err == nil {
			t.Fatal("invalid create accepted")
		}
	}
	expired := int64(0)
	if _, err := m.Create(t.Context(), 1, CreateInput{Title: "x", Content: "x", Scope: "all", Type: "system", ExpiredAt: &expired}); err == nil {
		t.Fatal("expired create accepted")
	}
	expectStatusTx(mock)
	expectStatusRefresh(mock)
	mock.ExpectQuery("INSERT INTO t_msg").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"id", "published_at"}).AddRow(1, time.Now().UnixMilli()))
	mock.ExpectExec("INSERT INTO t_msg_recipient").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 0))
	mock.ExpectRollback()
	if _, err := m.Create(t.Context(), 1, CreateInput{Title: "x", Content: "x", Scope: "targeted", Type: "system", RecipientIDs: []int64{999}}); !errors.Is(err, ErrRecipient) {
		t.Fatal(err)
	}
}

func TestInboxAndManagement(t *testing.T) {
	m, mock := testModule(t)
	mock.ExpectQuery("SELECT .* FROM").WithArgs(int64(2), int64(1)).WillReturnRows(messageRows("all"))
	if _, err := m.Get(t.Context(), 2, 1); err != nil {
		t.Fatal(err)
	}
	mock.ExpectQuery("SELECT .* FROM").WithArgs(anySQLArgs{}).WillReturnError(pgx.ErrNoRows)
	if _, err := m.Get(t.Context(), 2, 999); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	mock.ExpectQuery("SELECT .* FROM").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	if _, err := m.Get(t.Context(), 2, 1); err == nil {
		t.Fatal("query failure hidden")
	}
	for _, sent := range []bool{false, true} {
		mock.ExpectQuery("SELECT COUNT").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery("SELECT .* FROM").WithArgs(anySQLArgs{}).WillReturnRows(messageRows("all"))
		read := true
		input := ListInput{Type: "notice", Scope: "all"}
		if !sent {
			input.Read = &read
		}
		var result *ListResult
		var err error
		if sent {
			result, err = m.ListSent(t.Context(), input)
		} else {
			result, err = m.List(t.Context(), 2, input)
		}
		if err != nil || result.Total != 1 || len(result.Items) != 1 {
			t.Fatalf("list: %#v %v", result, err)
		}
	}
	zero := int32(0)
	if value, err := m.List(t.Context(), 2, ListInput{Page: &zero}); err != nil || value.Total != 0 {
		t.Fatal(value, err)
	}
	mock.ExpectQuery("SELECT COUNT").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"count"}).AddRow(0))
	read := false
	if _, err := m.List(t.Context(), 2, ListInput{Read: &read}); err != nil {
		t.Fatal(err)
	}
	for _, operation := range []func() error{func() error { return m.Read(t.Context(), 2, 1) }, func() error { return m.Delete(t.Context(), 2, 1) }, func() error { return m.ReadAll(t.Context(), 2) }} {
		expectStatusTx(mock)
		mock.ExpectExec("INSERT INTO t_msg_recipient").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
		expectStatusRefresh(mock)
		mock.ExpectCommit()
		if err := operation(); err != nil {
			t.Fatal(err)
		}
	}
	expectStatusTx(mock)
	mock.ExpectExec("DELETE FROM t_msg").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	expectStatusRefresh(mock)
	mock.ExpectCommit()
	if err := m.DeleteSent(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	mock.ExpectQuery("SELECT id, username").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"id", "username"}).AddRow(2, "guest"))
	if values, err := m.RecipientOptions(t.Context(), "guest"); err != nil || len(values) != 1 {
		t.Fatal(values, err)
	}
}

func TestFailures(t *testing.T) {
	m, mock := testModule(t)
	if _, err := m.Get(t.Context(), 0, 1); err == nil {
		t.Fatal("invalid get")
	}
	if _, err := m.GetSent(t.Context(), 0); err == nil {
		t.Fatal("invalid sent get")
	}
	if _, err := m.List(t.Context(), 0, ListInput{}); err == nil {
		t.Fatal("invalid user")
	}
	if _, err := m.ListSent(t.Context(), ListInput{Type: "invalid"}); err == nil {
		t.Fatal("invalid type")
	}
	for _, err := range []error{m.Read(t.Context(), 0, 1), m.Delete(t.Context(), 1, 0), m.ReadAll(t.Context(), 0), m.DeleteSent(t.Context(), 0)} {
		if err == nil {
			t.Fatal("invalid operation")
		}
	}
	if !errors.Is(affected(pgxmock.NewResult("EXEC", 0), nil), ErrNotFound) {
		t.Fatal("missing result")
	}
	if !errors.Is(affected(pgconn.CommandTag{}, pgconn.ErrConnClosed), pgconn.ErrConnClosed) {
		t.Fatal("result error hidden")
	}
	mock.ExpectQuery("SELECT .* FROM").WithArgs(anySQLArgs{}).WillReturnError(pgx.ErrNoRows)
	if _, err := m.GetSent(t.Context(), 999); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	mock.ExpectQuery("SELECT .* FROM").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	if _, err := m.GetSent(t.Context(), 1); err == nil {
		t.Fatal("error hidden")
	}
	mock.ExpectQuery("SELECT COUNT").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	if _, err := m.ListSent(t.Context(), ListInput{}); err == nil {
		t.Fatal("error hidden")
	}
	mock.ExpectQuery("SELECT COUNT").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery("SELECT .* FROM").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	if _, err := m.ListSent(t.Context(), ListInput{}); err == nil {
		t.Fatal("error hidden")
	}
	expectStatusTx(mock)
	expectStatusRefresh(mock)
	mock.ExpectQuery("INSERT INTO t_msg").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	mock.ExpectRollback()
	if _, err := m.Create(t.Context(), 1, CreateInput{Title: "x", Content: "x", Scope: "all", Type: "system"}); err == nil {
		t.Fatal("insert failure hidden")
	}
	mock.ExpectQuery("SELECT id, username").WithArgs(anySQLArgs{}).WillReturnError(pgconn.ErrConnClosed)
	if _, err := m.RecipientOptions(t.Context(), ""); err == nil {
		t.Fatal("options failure hidden")
	}
}

func TestCreateRejectsExpiredAtDatabaseTime(t *testing.T) {
	m, mock := testModule(t)
	expectStatusTx(mock)
	expectStatusRefresh(mock)
	mock.ExpectQuery("INSERT INTO t_msg").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"id", "published_at"}))
	mock.ExpectRollback()
	expiry := time.Now().Add(time.Hour).UnixMilli()
	if _, err := m.Create(t.Context(), 1, CreateInput{Title: "expired", Content: "body", Type: "notice", Scope: "all", ExpiredAt: &expiry}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestGetSentRecipients(t *testing.T) {
	m, mock := testModule(t)
	mock.ExpectQuery("SELECT .* FROM t_msg m WHERE").WithArgs(int64(1)).WillReturnRows(messageRows("targeted"))
	mock.ExpectQuery("SELECT r.user_id, COALESCE.*LEFT JOIN t_user.*ORDER BY r.user_id").WithArgs(int64(1)).WillReturnRows(pgxmock.NewRows([]string{"user_id", "username", "code"}).AddRow(2, "ren.zhi", "ABCDEFGH").AddRow(3, "", ""))
	value, err := m.GetSent(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(value.Recipients) != 2 || value.Recipients[0].Username != "ren.zhi" || value.Recipients[0].Code != "ABCDEFGH" || value.Recipients[1].ID != 3 || len(value.RecipientIDs) != 2 {
		t.Fatalf("recipients: %#v", value)
	}
	// Personal inbox details must not expose other recipients.
	mock.ExpectQuery("SELECT .* FROM").WithArgs(int64(2), int64(1)).WillReturnRows(messageRows("targeted"))
	personal, err := m.Get(t.Context(), 2, 1)
	if err != nil || len(personal.Recipients) != 0 || len(personal.RecipientIDs) != 0 {
		t.Fatalf("personal recipients: %#v %v", personal, err)
	}
}

func TestGetSentRecipientFailures(t *testing.T) {
	for _, failure := range []string{"query", "scan", "rows"} {
		t.Run(failure, func(t *testing.T) {
			m, mock := testModule(t)
			mock.ExpectQuery("SELECT .* FROM t_msg m WHERE").WithArgs(anySQLArgs{}).WillReturnRows(messageRows("targeted"))
			query := mock.ExpectQuery("SELECT r.user_id").WithArgs(anySQLArgs{})
			switch failure {
			case "query":
				query.WillReturnError(pgconn.ErrConnClosed)
			case "scan":
				query.WillReturnRows(pgxmock.NewRows([]string{"user_id", "username", "code"}).AddRow("invalid", "guest", "ABCDEFGH"))
			case "rows":
				query.WillReturnRows(pgxmock.NewRows([]string{"user_id", "username", "code"}).AddRow(2, "guest", "ABCDEFGH").RowError(0, pgconn.ErrConnClosed))
			}
			if _, err := m.GetSent(t.Context(), 1); err == nil {
				t.Fatal("recipient failure hidden")
			}
		})
	}

}

func TestInboxKeywordKeepsVisibilityAndPagination(t *testing.T) {
	m, mock := testModule(t)
	read := false
	page, size := int32(1), int32(10)
	// Literal wildcard escaping and the signed-in identity apply to both queries.
	predicate := "delivery.user_id = .*JOIN t_user u ON u.id = .*r.deleted_at IS NULL.*m.title ILIKE.*OR m.content ILIKE.*r.read_at IS NULL.*m.type ="
	mock.ExpectQuery("SELECT COUNT.*"+predicate).WithArgs(int64(2), "%100!%!_!!%", "notice").WillReturnRows(pgxmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery("SELECT .*"+predicate+".*ORDER BY m.published_at DESC, m.id DESC").WithArgs(int64(2), "%100!%!_!!%", "notice", size, int64(0)).WillReturnRows(messageRows("targeted"))
	result, err := m.List(t.Context(), 2, ListInput{Query: " 100%_! ", Type: "notice", Read: &read, Page: &page, PageSize: &size})
	if err != nil || result.Total != 1 || len(result.Items) != 1 {
		t.Fatalf("inbox search: %#v %v", result, err)
	}
}

func TestInboxIDFilterKeepsVisibilityAndPagination(t *testing.T) {
	m, mock := testModule(t)
	id := int64(1)
	page, size := int32(1), int32(10)
	predicate := "delivery.user_id = .*JOIN t_user u ON u.id = .*r.deleted_at IS NULL.*m.id = \\$2.*m.title ILIKE"
	mock.ExpectQuery("SELECT COUNT.*"+predicate).WithArgs(int64(2), id, "%hello%").WillReturnRows(pgxmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery("SELECT .*"+predicate+".*ORDER BY").WithArgs(int64(2), id, "%hello%", size, int64(0)).WillReturnRows(messageRows("targeted"))
	value, err := m.List(t.Context(), 2, ListInput{ID: &id, Query: "hello", Page: &page, PageSize: &size})
	if err != nil || value.Total != 1 || len(value.Items) != 1 || value.Items[0].ID != id {
		t.Fatalf("%+v %v", value, err)
	}
	for _, invalid := range []int64{0, -1} {
		if _, err := m.List(t.Context(), 2, ListInput{ID: &invalid}); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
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
