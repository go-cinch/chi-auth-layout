package action

import (
	"context"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pashagolub/pgxmock/v5"
)

func TestDefaultUserCodesJoinTransactionAndDeduplicate(t *testing.T) {
	m, mock := newTestModule(t)
	mock.ExpectBegin()
	mock.ExpectExec("SELECT pg_advisory_xact_lock").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	mock.ExpectQuery("SELECT a.code FROM t_action AS a").WithArgs(anySQLArgs{}).WillReturnRows(pgxmock.NewRows([]string{"code"}).AddRow("ABCDEFGH").AddRow("QWERTYUI"))
	mock.ExpectCommit()
	err := m.store.Tx(t.Context(), func(ctx context.Context) error {
		values, err := m.DefaultUserCodes(ctx, []string{"ABCDEFGH"})
		if err == nil && !reflect.DeepEqual(values, []string{"ABCDEFGH", "QWERTYUI"}) {
			t.Fatal(values)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDefaultUserCodesPreserveFailures(t *testing.T) {
	for _, stage := range []string{"lock", "query", "scan", "rows"} {
		t.Run(stage, func(t *testing.T) {
			m, mock := newTestModule(t)
			lock := mock.ExpectExec("SELECT pg_advisory_xact_lock").WithArgs(anySQLArgs{})
			if stage == "lock" {
				lock.WillReturnError(pgconn.ErrConnClosed)
			} else {
				lock.WillReturnResult(pgxmock.NewResult("EXEC", 1))
				query := mock.ExpectQuery("SELECT a.code FROM t_action AS a").WithArgs(anySQLArgs{})
				switch stage {
				case "query":
					query.WillReturnError(pgconn.ErrConnClosed)
				case "scan":
					query.WillReturnRows(pgxmock.NewRows([]string{"code"}).AddRow(nil))
				case "rows":
					query.WillReturnRows(pgxmock.NewRows([]string{"code"}).AddRow("ABCDEFGH").RowError(0, pgconn.ErrConnClosed))
				}
			}
			if _, err := m.DefaultUserCodes(t.Context(), nil); err == nil {
				t.Fatal("failure lost")
			}
		})
	}
}
