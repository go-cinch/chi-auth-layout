package report_test

import (
	"context"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestReadRecords(t *testing.T) {
	store := dbtest.OpenRaw(t)
	dbtest.Exec(t, store, `CREATE TABLE records (id BIGINT NOT NULL, stored_value TEXT)`)
	dbtest.Exec(t, store, `INSERT INTO records (id, stored_value) VALUES (7, NULL), (8, 'hello')`)

	type record struct {
		ID    int64   `json:"id"`
		Value *string `json:"value,omitempty"`
	}
	build := func(value *record, fields report.Fields) report.Projection {
		p := report.Projection{Fields: fields}
		p.Add("value", "stored_value", &value.Value)
		p.Add("id", "id", &value.ID)
		p.Replace("stored_value", "LEFT(stored_value, 160)")
		p.Require("id", &value.ID)
		return p
	}
	fields := report.Fields{"value"}
	items, err := report.ReadRecords(t.Context(), store.DB, fields, build, " FROM records ORDER BY id")
	if err != nil || len(items) != 2 || items[0].Value != nil || items[0].ID != 7 || items[1].Value == nil || *items[1].Value != "hello" {
		t.Fatalf("%+v %v", items, err)
	}

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := report.ReadRecords(canceled, store.DB, fields, build, " FROM records"); err == nil {
		t.Fatal("expected query error on canceled context")
	}

	// Scan error: select text into int64 destination.
	badBuild := func(value *record, fields report.Fields) report.Projection {
		p := report.Projection{Fields: fields}
		p.Add("id", "'not-an-int'", &value.ID)
		return p
	}
	if _, err := report.ReadRecords(t.Context(), store.DB, report.Fields{"id"}, badBuild, " FROM records"); err == nil {
		t.Fatal("scan error ignored")
	}
}
