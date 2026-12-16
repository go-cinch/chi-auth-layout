package auth

import (
	"context"
	"time"

	"github.com/riverqueue/river"
	"{{ .Computed.module_name_final }}/internal/infra/jobs"
	"{{ .Computed.module_name_final }}/internal/modules"
)

var _ modules.RiverModule = (*Module)(nil)

type emailDelivery struct {
	TicketID string `json:"ticket_id"`
}

func (emailDelivery) Kind() string { return "auth_email_deliver" }

type sensitiveActivityScan struct{}

func (sensitiveActivityScan) Kind() string { return "auth_sensitive_activity_scan" }

type historyCleanup struct{}

func (historyCleanup) Kind() string { return "auth_history_cleanup" }

type tenMinuteSlot struct{}

func (tenMinuteSlot) Next(now time.Time) time.Time {
	return now.Truncate(10 * time.Minute).Add(10 * time.Minute)
}

// River registers the auth module's PostgreSQL River workers, queues, and periodic jobs.
func (m *Module) River(registry *jobs.Registry) {
	if m.emailCodes != nil {
		m.emailCodes.RegisterRiver(registry)
	}
}

func (e *EmailCodes) RegisterRiver(registry *jobs.Registry) {
	jobs.AddTimedWorker(registry, jobs.DefaultJobTimeout, func(ctx context.Context, _ *river.Job[historyCleanup]) error {
		return e.CleanupHistory(ctx)
	})
	jobs.AddWorker(registry, river.WorkFunc(e.sendTestEmail))
	jobs.AddWorker(registry, river.WorkFunc(func(ctx context.Context, job *river.Job[emailDelivery]) error {
		return e.handleEmail(ctx, job.Args.TicketID, job.Queue)
	}))
	jobs.AddTimedWorker(registry, jobs.DefaultJobTimeout, func(ctx context.Context, _ *river.Job[sensitiveActivityScan]) error {
		return e.ScanSensitiveOperations(ctx)
	})

	registry.AddQueue("auth_history_cleanup", river.QueueConfig{MaxWorkers: 1})
	registry.AddPeriodicJob(river.NewPeriodicJob(
		river.PeriodicInterval(24*time.Hour),
		func() (river.JobArgs, *river.InsertOpts) {
			return historyCleanup{}, &river.InsertOpts{
				Queue:      "auth_history_cleanup",
				UniqueOpts: river.UniqueOpts{ByPeriod: 24 * time.Hour},
			}
		},
		&river.PeriodicJobOpts{RunOnStart: true},
	))

	// Retention runs even with SMTP disabled. Delivery and security scans retain
	// their previous readiness gate so disabled transport cannot consume tickets.
	if e.sender.Ready() {
		registry.AddQueue("mail_template_test", river.QueueConfig{MaxWorkers: 1})
		registry.AddQueue("auth_email_interactive", river.QueueConfig{MaxWorkers: 8})
		registry.AddQueue("auth_email_notice", river.QueueConfig{MaxWorkers: 4})
		registry.AddQueue("email_sensitive_activity_notification", river.QueueConfig{MaxWorkers: 1})
		registry.AddPeriodicJob(river.NewPeriodicJob(
			tenMinuteSlot{},
			func() (river.JobArgs, *river.InsertOpts) {
				return sensitiveActivityScan{}, &river.InsertOpts{
					Queue:      "email_sensitive_activity_notification",
					UniqueOpts: river.UniqueOpts{ByPeriod: 10 * time.Minute},
				}
			},
			&river.PeriodicJobOpts{RunOnStart: true},
		))
	}
}

func (e *EmailCodes) StartWorkers(ctx context.Context) (func(), error) {
	registry := jobs.NewRegistry()
	e.RegisterRiver(registry)
	return jobs.Start(ctx, e.store, registry)
}
