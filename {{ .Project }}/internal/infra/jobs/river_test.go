package jobs

import (
	"context"
{{- if .Computed.enable_trace_final }}
	"errors"
{{- end }}
	"sync/atomic"
	"testing"
	"time"

{{- if .Computed.enable_trace_final }}
	"github.com/exaring/otelpgx"
	"github.com/jackc/pgx/v5"
{{- end }}
	"github.com/riverqueue/river"
{{- if .Computed.enable_trace_final }}
	"github.com/riverqueue/river/rivertype"
	"go.opentelemetry.io/otel"
	otelcodes "go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
{{- end }}
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

type sampleJobArgs struct {
	Label string `json:"label"`
}

func (sampleJobArgs) Kind() string { return "sample_periodic_job" }

type plainWorker struct {
	river.WorkerDefaults[sampleJobArgs]
}

func (*plainWorker) Work(context.Context, *river.Job[sampleJobArgs]) error { return nil }

func TestRegistryAndTimedWorker(t *testing.T) {
	t.Parallel()
	registry := NewRegistry()
	if !registry.Empty() || registry.QueueCount() != 0 || registry.PeriodicJobCount() != 0 {
		t.Fatal("new registry must be empty")
	}

	called := false
	AddTimedWorker(registry, 0, func(_ context.Context, job *river.Job[sampleJobArgs]) error {
		called = job.Args.Label == "ok"
		return nil
	})
	registry.AddQueue(" ", river.QueueConfig{})
	registry.AddQueue("maintenance", river.QueueConfig{})
	registry.AddPeriodicJob(nil)
	registry.AddPeriodicJob(river.NewPeriodicJob(
		river.PeriodicInterval(time.Hour),
		func() (river.JobArgs, *river.InsertOpts) {
			return sampleJobArgs{Label: "ok"}, &river.InsertOpts{
				Queue:      "maintenance",
				UniqueOpts: river.UniqueOpts{ByPeriod: time.Hour},
			}
		},
		&river.PeriodicJobOpts{RunOnStart: true},
	))
	if registry.Empty() || registry.QueueCount() != 1 || registry.PeriodicJobCount() != 1 {
		t.Fatalf("registry counts = (%d, %d)", registry.QueueCount(), registry.PeriodicJobCount())
	}
	if registry.queues["maintenance"].MaxWorkers != 1 {
		t.Fatalf("default MaxWorkers = %d, want 1", registry.queues["maintenance"].MaxWorkers)
	}
	registry.AddQueue("maintenance", river.QueueConfig{MaxWorkers: 4})
	registry.AddQueue("maintenance", river.QueueConfig{MaxWorkers: 2})
	if registry.queues["maintenance"].MaxWorkers != 4 {
		t.Fatalf("duplicate queue MaxWorkers = %d, want 4", registry.queues["maintenance"].MaxWorkers)
	}
	if registry.rescueStuckAfter() != DefaultRescueStuckAfter {
		t.Fatalf("default rescueStuckAfter = %v, want %v", registry.rescueStuckAfter(), DefaultRescueStuckAfter)
	}
	if registry.Workers() == nil {
		t.Fatal("Workers() returned nil")
	}

	other := NewRegistry()
	AddWorker(other, &plainWorker{})

	longRegistry := NewRegistry()
	AddTimedWorker(longRegistry, 10*time.Minute, func(context.Context, *river.Job[sampleJobArgs]) error { return nil })
	if got := longRegistry.rescueStuckAfter(); got != 11*time.Minute {
		t.Fatalf("long timeout rescueStuckAfter = %v, want 11m", got)
	}

	worker := &TimedWorker[sampleJobArgs]{
		timeout: 30 * time.Second,
		work: func(_ context.Context, job *river.Job[sampleJobArgs]) error {
			called = job.Args.Label == "ok"
			return nil
		},
	}
	if worker.Timeout(nil) != 30*time.Second {
		t.Fatalf("timeout = %v", worker.Timeout(nil))
	}
	if err := worker.Work(t.Context(), &river.Job[sampleJobArgs]{Args: sampleJobArgs{Label: "ok"}}); err != nil || !called {
		t.Fatalf("Work() = %v, called = %v", err, called)
	}
}

func TestStartValidationAndTxInserter(t *testing.T) {
	t.Parallel()
	stop, err := Start(t.Context(), nil, nil)
	if err != nil {
		t.Fatalf("empty Start() error = %v", err)
	}
	stop()

	stop, err = Start(t.Context(), nil, NewRegistry())
	if err != nil {
		t.Fatalf("empty registry Start() error = %v", err)
	}
	stop()

	registry := NewRegistry()
	registry.AddQueue("maintenance", river.QueueConfig{MaxWorkers: 1})
	if _, err := Start(t.Context(), nil, registry); err == nil {
		t.Fatal("nil store accepted")
	}
	if _, err := Start(t.Context(), &db.Store{}, registry); err == nil {
		t.Fatal("nil pool accepted")
	}

	if _, err := NewTxInserter(nil); err == nil {
		t.Fatal("nil store inserter accepted")
	}
	inserter, err := NewTxInserter(&db.Store{})
	if err != nil {
		t.Fatal(err)
	}
	if err := inserter(t.Context(), sampleJobArgs{Label: "no-tx"}, nil); err == nil {
		t.Fatal("enqueue outside transaction accepted")
	}
}

func TestStartExecutesPeriodicJob(t *testing.T) {
	t.Parallel()
	store := dbtest.Open(t)

	var runs atomic.Int32
	done := make(chan struct{}, 1)
	registry := NewRegistry()
	AddTimedWorker(registry, 10*time.Second, func(_ context.Context, _ *river.Job[sampleJobArgs]) error {
		if runs.Add(1) == 1 {
			select {
			case done <- struct{}{}:
			default:
			}
		}
		return nil
	})
	registry.AddQueue("maintenance", river.QueueConfig{MaxWorkers: 1})
	registry.AddPeriodicJob(river.NewPeriodicJob(
		river.PeriodicInterval(time.Hour),
		func() (river.JobArgs, *river.InsertOpts) {
			return sampleJobArgs{Label: "tick"}, &river.InsertOpts{
				Queue:      "maintenance",
				UniqueOpts: river.UniqueOpts{ByPeriod: time.Hour},
			}
		},
		&river.PeriodicJobOpts{RunOnStart: true},
	))

	stop, err := Start(t.Context(), store, registry)
	if err != nil {
		t.Fatalf("Start() = %v", err)
	}
	defer stop()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for periodic job")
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
