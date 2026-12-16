package msg

import (
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/infra/jobs"
)

func TestMsgRiverRegistration(t *testing.T) {
	t.Parallel()
	if (historyCleanup{}).Kind() != "msg_history_cleanup" || (expireStatusJob{}).Kind() != "msg_expire_status" {
		t.Fatal("unexpected msg River job kind")
	}

	m := New(&db.Store{}, pagination.Limits{})
	registry := jobs.NewRegistry()
	m.River(registry)
	if registry.QueueCount() != 2 || registry.PeriodicJobCount() != 2 {
		t.Fatalf("default registration = (%d, %d), want (2, 2)", registry.QueueCount(), registry.PeriodicJobCount())
	}

	m.SetExpireStatusInterval(0)
	disabled := jobs.NewRegistry()
	m.River(disabled)
	if disabled.QueueCount() != 1 || disabled.PeriodicJobCount() != 1 {
		t.Fatalf("disabled expire status registration = (%d, %d), want (1, 1)", disabled.QueueCount(), disabled.PeriodicJobCount())
	}

	m.SetExpireStatusInterval(-time.Second)
	if m.expireStatusInterval != 0 {
		t.Fatalf("negative interval = %v, want 0", m.expireStatusInterval)
	}

	m.SetExpireStatusInterval(500 * time.Millisecond)
	if m.expireStatusInterval != time.Second {
		t.Fatalf("sub-second interval = %v, want 1s", m.expireStatusInterval)
	}
}
