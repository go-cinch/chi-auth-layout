package auth

import (
{{- if .Computed.enable_trace_final }}
	"context"
	"errors"
{{- end }}
	"testing"
	"time"
{{- if .Computed.enable_trace_final }}

	"github.com/exaring/otelpgx"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river/rivertype"
	"go.opentelemetry.io/otel"
	otelcodes "go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
{{- end }}
)

func TestRiverJobKindsAndSlotSchedule(t *testing.T) {
	t.Parallel()
	if (emailDelivery{}).Kind() != "auth_email_deliver" ||
		(sensitiveActivityScan{}).Kind() != "auth_sensitive_activity_scan" ||
		(historyCleanup{}).Kind() != "auth_history_cleanup" ||
		(auditHistoryCleanup{}).Kind() != "audit_history_cleanup" ||
		(msgHistoryCleanup{}).Kind() != "msg_history_cleanup" {
		t.Fatal("unexpected River job kind")
	}
	base := time.Date(2026, time.December, 5, 10, 3, 45, 0, time.UTC)
	want := time.Date(2026, time.December, 5, 10, 10, 0, 0, time.UTC)
	if got := (tenMinuteSlot{}).Next(base); !got.Equal(want) {
		t.Fatalf("Next() = %v, want %v", got, want)
	}
}
{{- if .Computed.enable_trace_final }}

func TestRiverTraceMiddlewareRecordsSQLSpans(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(previous)
		_ = provider.Shutdown(context.Background())
	})

	dbTracer := otelpgx.NewTracer(otelpgx.WithDisableAcquireTracer())
	middleware := riverTraceMiddleware()
	job := &rivertype.JobRow{ID: 99, Kind: "auth_history_cleanup", Queue: "auth_history_cleanup", Attempt: 2}
	err := middleware.Work(t.Context(), job, func(ctx context.Context) error {
		qCtx := dbTracer.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: "DELETE FROM t_auth_email_outbox WHERE expired_at < $1"})
		dbTracer.TraceQueryEnd(qCtx, nil, pgx.TraceQueryEndData{})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	ended := recorder.Ended()
	if len(ended) != 2 {
		t.Fatalf("ended spans = %d, want 2", len(ended))
	}
	if ended[0].Name() != "DELETE" || ended[1].Name() != "river.work auth_history_cleanup" {
		t.Fatalf("unexpected span names: %q, %q", ended[0].Name(), ended[1].Name())
	}
	if ended[0].Parent().SpanID() != ended[1].SpanContext().SpanID() {
		t.Fatal("SQL span is not a child of the River job span")
	}

	boom := errors.New("job failed")
	if got := middleware.Work(t.Context(), job, func(context.Context) error { return boom }); !errors.Is(got, boom) {
		t.Fatalf("Work() error = %v, want %v", got, boom)
	}
	last := recorder.Ended()[len(recorder.Ended())-1]
	if last.Status().Code != otelcodes.Error {
		t.Fatalf("failed job span status = %v", last.Status())
	}
}
{{- end }}
