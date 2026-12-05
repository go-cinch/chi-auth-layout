package tracing_test

import (
	"context"
	"errors"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/tracing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	oteltrace "go.opentelemetry.io/otel/trace"
)

func TestStartWorkerAndConsumerSpans(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(previous)
		_ = provider.Shutdown(context.Background())
	})

	ctx, endWorker := tracing.StartWorker(t.Context(), "message_expire_status", attribute.String("component", "msg"))
	if !oteltrace.SpanFromContext(ctx).IsRecording() || tracing.TraceIDFromContext(ctx) == "" {
		t.Fatal("worker span is not recording")
	}
	endWorker(nil)

	ctx, endCanceled := tracing.StartWorker(t.Context(), "canceled_worker")
	endCanceled(context.Canceled)

	boom := errors.New("delivery failed")
	ctx, endConsumer := tracing.StartConsumer(t.Context(), "river.work auth_email_deliver", attribute.Int64("river.job.id", 42))
	if !oteltrace.SpanFromContext(ctx).IsRecording() {
		t.Fatal("consumer span is not recording")
	}
	endConsumer(boom)

	ended := recorder.Ended()
	if len(ended) != 3 {
		t.Fatalf("ended spans = %d, want 3", len(ended))
	}
	if ended[0].Name() != "message_expire_status" || ended[0].SpanKind() != oteltrace.SpanKindInternal || ended[0].Status().Code != otelcodes.Unset {
		t.Fatalf("worker span = %#v", ended[0])
	}
	if ended[1].Name() != "canceled_worker" || ended[1].Status().Code != otelcodes.Unset {
		t.Fatalf("canceled span status = %v", ended[1].Status())
	}
	if ended[2].Name() != "river.work auth_email_deliver" || ended[2].SpanKind() != oteltrace.SpanKindConsumer || ended[2].Status().Code != otelcodes.Error {
		t.Fatalf("consumer span = %#v", ended[2])
	}
}
