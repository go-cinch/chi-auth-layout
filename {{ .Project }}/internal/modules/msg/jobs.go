package msg

import (
	"context"
	"time"

	"github.com/riverqueue/river"
	"{{ .Computed.module_name_final }}/internal/infra/jobs"
	"{{ .Computed.module_name_final }}/internal/modules"
)

var _ modules.RiverModule = (*Module)(nil)

type historyCleanup struct{}

func (historyCleanup) Kind() string { return "msg_history_cleanup" }

type expireStatusJob struct{}

func (expireStatusJob) Kind() string { return "msg_expire_status" }

// River registers the message module's PostgreSQL River workers, queues, and periodic jobs.
func (m *Module) River(registry *jobs.Registry) {
	jobs.AddTimedWorker(registry, jobs.DefaultJobTimeout, func(ctx context.Context, _ *river.Job[historyCleanup]) error {
		return m.CleanupHistory(ctx)
	})
	registry.AddQueue("msg_history_cleanup", river.QueueConfig{MaxWorkers: 1})
	registry.AddPeriodicJob(river.NewPeriodicJob(
		river.PeriodicInterval(24*time.Hour),
		func() (river.JobArgs, *river.InsertOpts) {
			return historyCleanup{}, &river.InsertOpts{
				Queue:      "msg_history_cleanup",
				UniqueOpts: river.UniqueOpts{ByPeriod: 24 * time.Hour},
			}
		},
		&river.PeriodicJobOpts{RunOnStart: true},
	))

	jobs.AddTimedWorker(registry, jobs.DefaultJobTimeout, func(ctx context.Context, _ *river.Job[expireStatusJob]) error {
		return m.ExpireStatus(ctx)
	})
	if interval := m.expireStatusInterval; interval > 0 {
		registry.AddQueue("msg_expire_status", river.QueueConfig{MaxWorkers: 1})
		registry.AddPeriodicJob(river.NewPeriodicJob(
			river.PeriodicInterval(interval),
			func() (river.JobArgs, *river.InsertOpts) {
				return expireStatusJob{}, &river.InsertOpts{
					Queue:      "msg_expire_status",
					UniqueOpts: river.UniqueOpts{ByPeriod: interval},
				}
			},
			&river.PeriodicJobOpts{RunOnStart: true},
		))
	}
}
