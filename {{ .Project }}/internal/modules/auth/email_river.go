package auth

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
{{- if .Computed.enable_trace_final }}
	"github.com/riverqueue/river/rivertype"
	"go.opentelemetry.io/otel/attribute"
	"{{ .Computed.module_name_final }}/internal/common/tracing"
{{- end }}
)

type emailDelivery struct {
	TicketID string `json:"ticket_id"`
}

func (emailDelivery) Kind() string { return "auth_email_deliver" }

type sensitiveActivityScan struct{}

func (sensitiveActivityScan) Kind() string { return "auth_sensitive_activity_scan" }

type historyCleanup struct{}

func (historyCleanup) Kind() string { return "auth_history_cleanup" }

type auditHistoryCleanup struct{}

func (auditHistoryCleanup) Kind() string { return "audit_history_cleanup" }

type msgHistoryCleanup struct{}

func (msgHistoryCleanup) Kind() string { return "msg_history_cleanup" }

type tenMinuteSlot struct{}

func (tenMinuteSlot) Next(now time.Time) time.Time {
	return now.Truncate(10 * time.Minute).Add(10 * time.Minute)
}

const (
	maintenanceJobTimeout = 5 * time.Minute
	riverRescueStuckAfter = 6 * time.Minute
)

type timedWorker[T river.JobArgs] struct {
	river.WorkerDefaults[T]
	timeout time.Duration
	work    func(context.Context, *river.Job[T]) error
}

func (w *timedWorker[T]) Timeout(*river.Job[T]) time.Duration { return w.timeout }

func (w *timedWorker[T]) Work(ctx context.Context, job *river.Job[T]) error {
	return w.work(ctx, job)
}

func (e *EmailCodes) StartWorkers(ctx context.Context) (func(), error) {
	workers := river.NewWorkers()
	river.AddWorker(workers, &timedWorker[historyCleanup]{
		timeout: maintenanceJobTimeout,
		work: func(ctx context.Context, _ *river.Job[historyCleanup]) error {
			return e.CleanupHistory(ctx)
		},
	})
	river.AddWorker(workers, &timedWorker[auditHistoryCleanup]{
		timeout: maintenanceJobTimeout,
		work: func(ctx context.Context, _ *river.Job[auditHistoryCleanup]) error {
			if e.auditHistoryCleanup == nil {
				return nil
			}
			return e.auditHistoryCleanup(ctx)
		},
	})
	river.AddWorker(workers, &timedWorker[msgHistoryCleanup]{
		timeout: maintenanceJobTimeout,
		work: func(ctx context.Context, _ *river.Job[msgHistoryCleanup]) error {
			if e.msgHistoryCleanup == nil {
				return nil
			}
			return e.msgHistoryCleanup(ctx)
		},
	})
	river.AddWorker(workers, river.WorkFunc(e.sendTestEmail))
	river.AddWorker(workers, river.WorkFunc(func(ctx context.Context, job *river.Job[emailDelivery]) error {
		return e.handleEmail(ctx, job.Args.TicketID, job.Queue)
	}))
	river.AddWorker(workers, &timedWorker[sensitiveActivityScan]{
		timeout: maintenanceJobTimeout,
		work: func(ctx context.Context, _ *river.Job[sensitiveActivityScan]) error {
			return e.ScanSensitiveOperations(ctx)
		},
	})
	cleanup := river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour), func() (river.JobArgs, *river.InsertOpts) {
		return historyCleanup{}, &river.InsertOpts{Queue: "auth_history_cleanup", UniqueOpts: river.UniqueOpts{ByPeriod: 24 * time.Hour}}
	}, &river.PeriodicJobOpts{RunOnStart: true})
	periodic := []*river.PeriodicJob{cleanup}
	queues := map[string]river.QueueConfig{"auth_history_cleanup": {MaxWorkers: 1}}
	if e.auditHistoryCleanup != nil {
		queues["audit_history_cleanup"] = river.QueueConfig{MaxWorkers: 1}
		periodic = append(periodic, river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour), func() (river.JobArgs, *river.InsertOpts) {
			return auditHistoryCleanup{}, &river.InsertOpts{Queue: "audit_history_cleanup", UniqueOpts: river.UniqueOpts{ByPeriod: 24 * time.Hour}}
		}, &river.PeriodicJobOpts{RunOnStart: true}))
	}
	if e.msgHistoryCleanup != nil {
		queues["msg_history_cleanup"] = river.QueueConfig{MaxWorkers: 1}
		periodic = append(periodic, river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour), func() (river.JobArgs, *river.InsertOpts) {
			return msgHistoryCleanup{}, &river.InsertOpts{Queue: "msg_history_cleanup", UniqueOpts: river.UniqueOpts{ByPeriod: 24 * time.Hour}}
		}, &river.PeriodicJobOpts{RunOnStart: true}))
	}
	// Retention runs even with SMTP disabled. Delivery and security scans retain
	// their previous readiness gate so disabled transport cannot consume tickets.
	if e.sender.Ready() {
		queues["mail_template_test"] = river.QueueConfig{MaxWorkers: 1}
		queues["auth_email_interactive"] = river.QueueConfig{MaxWorkers: 8}
		queues["auth_email_notice"] = river.QueueConfig{MaxWorkers: 4}
		queues["email_sensitive_activity_notification"] = river.QueueConfig{MaxWorkers: 1}
		scan := river.NewPeriodicJob(tenMinuteSlot{}, func() (river.JobArgs, *river.InsertOpts) {
			return sensitiveActivityScan{}, &river.InsertOpts{Queue: "email_sensitive_activity_notification"}
		}, &river.PeriodicJobOpts{RunOnStart: true})
		periodic = append(periodic, scan)
	}

	var pool *pgxpool.Pool
	if pooled, ok := e.store.DB.(*pgxpool.Pool); ok {
		pool = pooled
	}
	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Workers:              workers,
		Queues:               queues,
		PeriodicJobs:         periodic,
{{- if .Computed.enable_trace_final }}
		Middleware:           []rivertype.Middleware{riverTraceMiddleware()},
{{- end }}
		RescueStuckJobsAfter: riverRescueStuckAfter,
	})
	if err != nil {
		return nil, err
	}
	if err := client.Start(ctx); err != nil {
		return nil, err
	}
	return func() { _ = client.StopAndCancel(context.WithoutCancel(ctx)) }, nil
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
