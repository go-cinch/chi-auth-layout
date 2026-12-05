package tracing

import (
	"context"
	"errors"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	oteltrace "go.opentelemetry.io/otel/trace"
)

const workerTracerName = "{{ .Computed.module_name_final }}/worker"

// StartWorker starts an internal span for one background sweep or scheduled tick.
func StartWorker(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, func(error)) {
	return startBackgroundSpan(ctx, name, oteltrace.SpanKindInternal, attrs...)
}

// StartConsumer starts a consumer span for one asynchronous queue job or stream delivery.
func StartConsumer(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, func(error)) {
	return startBackgroundSpan(ctx, name, oteltrace.SpanKindConsumer, attrs...)
}

func startBackgroundSpan(ctx context.Context, name string, kind oteltrace.SpanKind, attrs ...attribute.KeyValue) (context.Context, func(error)) {
	options := make([]oteltrace.SpanStartOption, 0, 2)
	options = append(options, oteltrace.WithSpanKind(kind))
	if len(attrs) > 0 {
		options = append(options, oteltrace.WithAttributes(attrs...))
	}
	ctx, span := otel.Tracer(workerTracerName).Start(ctx, name, options...)
	return ctx, func(err error) {
		if err != nil && !errors.Is(err, context.Canceled) && span.IsRecording() {
			span.RecordError(err)
			span.SetStatus(otelcodes.Error, err.Error())
		}
		span.End()
	}
}
