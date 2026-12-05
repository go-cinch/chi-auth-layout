package audit

import (
	"context"
	"errors"
	"testing"

	"github.com/pashagolub/pgxmock/v5"
{{- if .Computed.enable_trace_final }}
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
{{- end }}
	"{{ .Computed.module_name_final }}/internal/common/config"
	"{{ .Computed.module_name_final }}/internal/infra/db"
)

func TestDeliveryRetriesWholeTransaction(t *testing.T) {
	for _, recover := range []bool{false, true} {
		name := "exhausted"
		if recover {
			name = "last retry commits"
		}
		t.Run(name, func(t *testing.T) {
			mock, err := pgxmock.NewPool()
			if err != nil {
				t.Fatal(err)
			}
			defer mock.Close()
			m := Module{store: &db.Store{DB: mock}, settings: config.DefaultAudit()}
			for attempt := 1; attempt <= 4; attempt++ {
				mock.ExpectBegin()
				mock.ExpectExec("INSERT INTO t_audit_event").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
				second := mock.ExpectExec("INSERT INTO t_audit_event").WithArgs(anySQLArgs{})
				if recover && attempt == 4 {
					second.WillReturnResult(pgxmock.NewResult("EXEC", 1))
					mock.ExpectCommit()
				} else {
					second.WillReturnError(errors.New("write interrupted"))
					mock.ExpectRollback()
				}
			}
			fields := map[string]any{"event": `{"kind":"login","status":200}`, "delivery_id": "id", "additional_user_operation": "recover_totp"}
			if err := m.persistDelivery(t.Context(), fields); (err == nil) != recover {
				t.Fatal(err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestInvalidOrCanceledDelivery(t *testing.T) {
	var m Module
	if err := m.persistDelivery(t.Context(), map[string]any{"event": "oops"}); err == nil {
		t.Fatal("malformed delivery accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if waitStream(ctx, config.DefaultAudit().RecordTimeout) {
		t.Fatal("canceled wait did not stop")
	}
}
{{- if .Computed.enable_trace_final }}

func TestPersistDeliveryRecordsConsumerSpan(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(previous)
		_ = provider.Shutdown(context.Background())
	})

	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer mock.Close()
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO t_audit_event").WithArgs(anySQLArgs{}).WillReturnResult(pgxmock.NewResult("EXEC", 1))
	mock.ExpectCommit()

	m := Module{store: &db.Store{DB: mock}, settings: config.DefaultAudit()}
	const traceID = "0123456789abcdef0123456789abcdef"
	fields := map[string]any{"event": `{"kind":"login","status":200,"trace_id":"` + traceID + `"}`, "delivery_id": "id-1"}
	if err := m.persistDelivery(t.Context(), fields); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	ended := recorder.Ended()
	if len(ended) != 1 || ended[0].Name() != "audit.persist_delivery" {
		t.Fatalf("ended spans = %#v", ended)
	}
	var sawTraceAttr bool
	for _, attr := range ended[0].Attributes() {
		if string(attr.Key) == "audit.trace_id" && attr.Value.AsString() == traceID {
			sawTraceAttr = true
		}
	}
	if !sawTraceAttr {
		t.Fatalf("audit.trace_id missing in %#v", ended[0].Attributes())
	}
}
{{- end }}
