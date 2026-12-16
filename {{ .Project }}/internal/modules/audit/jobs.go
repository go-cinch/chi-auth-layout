package audit

import (
	"context"
	"time"

	"github.com/riverqueue/river"
	"{{ .Computed.module_name_final }}/internal/infra/jobs"
	"{{ .Computed.module_name_final }}/internal/modules"
)

var _ modules.RiverModule = (*Module)(nil)

type historyCleanup struct{}

func (historyCleanup) Kind() string { return "audit_history_cleanup" }

// River registers the audit module's PostgreSQL River workers, queues, and periodic jobs.
func (m *Module) River(registry *jobs.Registry) {
	jobs.AddTimedWorker(registry, jobs.DefaultJobTimeout, func(ctx context.Context, _ *river.Job[historyCleanup]) error {
		return m.CleanupHistory(ctx)
	})
	registry.AddQueue("audit_history_cleanup", river.QueueConfig{MaxWorkers: 1})
	registry.AddPeriodicJob(river.NewPeriodicJob(
		river.PeriodicInterval(24*time.Hour),
		func() (river.JobArgs, *river.InsertOpts) {
			return historyCleanup{}, &river.InsertOpts{
				Queue:      "audit_history_cleanup",
				UniqueOpts: river.UniqueOpts{ByPeriod: 24 * time.Hour},
			}
		},
		&river.PeriodicJobOpts{RunOnStart: true},
	))
}
