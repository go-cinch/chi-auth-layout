package report

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pashagolub/pgxmock/v5"
)

func TestReadRecords(t *testing.T) {
	type record struct {
		ID    int64   `json:"id"`
		Value *string `json:"value,omitempty"`
	}
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer mock.Close()
	build := func(value *record, fields Fields) Projection {
		p := Projection{Fields: fields}
		p.Add("value", "stored_value", &value.Value)
		p.Add("id", "id", &value.ID)
		p.Replace("stored_value", "LEFT(stored_value, 160)")
		p.Require("id", &value.ID)
		return p
	}
	fields := Fields{"value"}
	query := `SELECT LEFT\(stored_value, 160\), id FROM records`
	mock.ExpectQuery(query).WillReturnRows(mock.NewRows([]string{"value", "id"}).AddRow(nil, 7))
	items, err := ReadRecords(t.Context(), queryOnly{mock}, fields, build, " FROM records")
	if err != nil || len(items) != 1 || items[0].Value != nil || items[0].ID != 7 {
		t.Fatalf("%+v %v", items, err)
	}
	mock.ExpectQuery(query).WillReturnError(pgconn.ErrConnClosed)
	if _, err := ReadRecords(t.Context(), queryOnly{mock}, fields, build, " FROM records"); !errors.Is(err, pgconn.ErrConnClosed) {
		t.Fatal(err)
	}
	mock.ExpectQuery(query).WillReturnRows(mock.NewRows([]string{"value", "id"}).AddRow(new("value"), "invalid"))
	if _, err := ReadRecords(t.Context(), queryOnly{mock}, fields, build, " FROM records"); err == nil {
		t.Fatal("scan error ignored")
	}
	mock.ExpectQuery(query).WillReturnRows(mock.NewRows([]string{"value", "id"}).AddRow(new("value"), 7).RowError(0, pgconn.ErrConnClosed))
	if _, err := ReadRecords(t.Context(), queryOnly{mock}, fields, build, " FROM records"); !errors.Is(err, pgconn.ErrConnClosed) {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// This adapter deliberately offers only queries, not the database's mutation API.
type queryOnly struct{ database pgxmock.PgxPoolIface }

func (q queryOnly) Query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	return q.database.Query(ctx, query, args...)
}
