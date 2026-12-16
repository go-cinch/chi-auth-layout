package audit

import (
	"testing"

	"{{ .Computed.module_name_final }}/internal/infra/jobs"
)

func TestAuditRiverRegistration(t *testing.T) {
	t.Parallel()
	if (historyCleanup{}).Kind() != "audit_history_cleanup" {
		t.Fatalf("unexpected job kind: %q", (historyCleanup{}).Kind())
	}
	registry := jobs.NewRegistry()
	(&Module{}).River(registry)
	if registry.QueueCount() != 1 || registry.PeriodicJobCount() != 1 {
		t.Fatalf("unexpected registration: queues=%d periodic=%d", registry.QueueCount(), registry.PeriodicJobCount())
	}
}
