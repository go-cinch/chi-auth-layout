// Package jobs configures and runs PostgreSQL-backed River workers and periodic jobs.
package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
{{- if .Computed.enable_trace_final }}
	"github.com/riverqueue/river/rivertype"
	"go.opentelemetry.io/otel/attribute"
	"{{ .Computed.module_name_final }}/internal/common/tracing"
{{- end }}
	"{{ .Computed.module_name_final }}/internal/infra/db"
)

const (
	// DefaultJobTimeout bounds periodic maintenance and scheduled job executions.
	DefaultJobTimeout = 5 * time.Minute
	// DefaultRescueStuckAfter must exceed DefaultJobTimeout so running jobs are not prematurely rescued.
	DefaultRescueStuckAfter = 6 * time.Minute
)

// TimedWorker wraps a function as a River worker with an explicit per-job timeout.
type TimedWorker[T river.JobArgs] struct {
	river.WorkerDefaults[T]
	timeout time.Duration
	work    func(context.Context, *river.Job[T]) error
}

func (w *TimedWorker[T]) Timeout(*river.Job[T]) time.Duration { return w.timeout }

func (w *TimedWorker[T]) Work(ctx context.Context, job *river.Job[T]) error {
	return w.work(ctx, job)
}

// Registry collects River workers, queues, and periodic jobs from business modules.
type Registry struct {
	workers          *river.Workers
	queues           map[string]river.QueueConfig
	periodicJobs     []*river.PeriodicJob
	maxWorkerTimeout time.Duration
}

func NewRegistry() *Registry {
	return &Registry{
		workers: river.NewWorkers(),
		queues:  make(map[string]river.QueueConfig),
	}
}

func (r *Registry) Workers() *river.Workers { return r.workers }

func (r *Registry) AddQueue(name string, cfg river.QueueConfig) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	if cfg.MaxWorkers <= 0 {
		cfg.MaxWorkers = 1
	}
	if existing, ok := r.queues[name]; ok && existing.MaxWorkers > cfg.MaxWorkers {
		cfg.MaxWorkers = existing.MaxWorkers
	}
	r.queues[name] = cfg
}

func (r *Registry) AddPeriodicJob(job *river.PeriodicJob) {
	if job == nil {
		return
	}
	r.periodicJobs = append(r.periodicJobs, job)
}

func (r *Registry) Empty() bool {
	return len(r.queues) == 0 && len(r.periodicJobs) == 0
}

func (r *Registry) QueueCount() int { return len(r.queues) }

func (r *Registry) PeriodicJobCount() int { return len(r.periodicJobs) }

func (r *Registry) rescueStuckAfter() time.Duration {
	if r.maxWorkerTimeout >= DefaultRescueStuckAfter {
		return r.maxWorkerTimeout + time.Minute
	}
	return DefaultRescueStuckAfter
}

// AddWorker registers a River worker on the registry.
func AddWorker[T river.JobArgs](registry *Registry, worker river.Worker[T]) {
	river.AddWorker(registry.workers, worker)
}

// AddTimedWorker registers a function worker with a bounded execution timeout.
func AddTimedWorker[T river.JobArgs](registry *Registry, timeout time.Duration, work func(context.Context, *river.Job[T]) error) {
	if timeout <= 0 {
		timeout = DefaultJobTimeout
	}
	if timeout > registry.maxWorkerTimeout {
		registry.maxWorkerTimeout = timeout
	}
	river.AddWorker(registry.workers, &TimedWorker[T]{
		timeout: timeout,
		work:    work,
	})
}

// NewTxInserter returns a transactional River job enqueue function bound to store.
func NewTxInserter(store *db.Store) (func(context.Context, river.JobArgs, *river.InsertOpts) error, error) {
	if store == nil {
		return nil, errors.New("database store is required for river inserter")
	}
	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, args river.JobArgs, opts *river.InsertOpts) error {
		tx, ok := store.SQL(ctx).(pgx.Tx)
		if !ok {
			return errors.New("river job enqueue requires an active transaction")
		}
		_, err := client.InsertTx(ctx, tx, args, opts)
		return err
	}, nil
}

// NewClient constructs a River client backed by the application's PostgreSQL pool.
func NewClient(store *db.Store, registry *Registry) (*river.Client[pgx.Tx], error) {
	if store == nil || store.DB == nil {
		return nil, errors.New("database store is required for river jobs")
	}
	pool, ok := store.DB.(*pgxpool.Pool)
	if !ok || pool == nil {
		return nil, fmt.Errorf("river jobs require *pgxpool.Pool, got %T", store.DB)
	}
	if registry == nil {
		registry = NewRegistry()
	}
	cfg := &river.Config{
		Workers:              registry.workers,
		Queues:               registry.queues,
		PeriodicJobs:         registry.periodicJobs,
		RescueStuckJobsAfter: registry.rescueStuckAfter(),
{{- if .Computed.enable_trace_final }}
		Middleware:           []rivertype.Middleware{riverTraceMiddleware()},
{{- end }}
	}
	return river.NewClient(riverpgxv5.New(pool), cfg)
}

// Start launches the PostgreSQL River client when at least one queue or periodic job is registered.
// The returned stop function cancels in-flight work and waits for workers to exit cleanly.
func Start(ctx context.Context, store *db.Store, registry *Registry) (func(), error) {
	if registry == nil || registry.Empty() {
		return func() {}, nil
	}
	client, err := NewClient(store, registry)
	if err != nil {
		return nil, err
	}
	if err := client.Start(ctx); err != nil {
		return nil, fmt.Errorf("start river client: %w", err)
	}
	slog.InfoContext(ctx, fmt.Sprintf("river started with %d queues and %d periodic jobs", registry.QueueCount(), registry.PeriodicJobCount()),
		slog.String("operation", "river_start"),
		slog.String("outcome", "success"),
		slog.Int("queues", registry.QueueCount()),
		slog.Int("periodic_jobs", registry.PeriodicJobCount()),
	)
	return func() {
		if err := client.StopAndCancel(context.WithoutCancel(ctx)); err != nil {
			slog.Error("stop river client failed: "+err.Error(),
				slog.String("operation", "river_stop"),
				slog.String("outcome", "failure"),
				slog.Any("error", err),
			)
			return
		}
		slog.Info("river stopped",
			slog.String("operation", "river_stop"),
			slog.String("outcome", "success"),
		)
	}, nil
}
{{- if .Computed.enable_trace_final }}

func riverTraceMiddleware() rivertype.WorkerMiddleware {
	return river.WorkerMiddlewareFunc(func(ctx context.Context, job *rivertype.JobRow, doInner func(ctx context.Context) error) (err error) {
		var attrs []attribute.KeyValue
		name := "river.work"
		if job != nil {
			if job.Kind != "" {
				name = "river.work " + job.Kind
			}
			attrs = []attribute.KeyValue{
				attribute.String("messaging.system", "river"),
				attribute.String("messaging.destination.name", job.Queue),
				attribute.String("river.job.kind", job.Kind),
				attribute.Int64("river.job.id", job.ID),
				attribute.Int("river.job.attempt", job.Attempt),
			}
		}
		ctx, endTrace := tracing.StartConsumer(ctx, name, attrs...)
		defer func() { endTrace(err) }()
		return doInner(ctx)
	})
}
{{- end }}
