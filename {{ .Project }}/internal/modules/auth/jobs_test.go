package auth

import (
	"context"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/infra/jobs"
)

type jobsDisabledSender struct{}

func (jobsDisabledSender) Ready() bool { return false }

func (jobsDisabledSender) SendHTML(context.Context, string, string, string, string) error { return nil }

func TestRiverJobKindsAndSlotSchedule(t *testing.T) {
	t.Parallel()
	if (emailDelivery{}).Kind() != "auth_email_deliver" ||
		(sensitiveActivityScan{}).Kind() != "auth_sensitive_activity_scan" ||
		(historyCleanup{}).Kind() != "auth_history_cleanup" {
		t.Fatal("unexpected River job kind")
	}
	base := time.Date(2026, time.December, 5, 10, 3, 45, 0, time.UTC)
	want := time.Date(2026, time.December, 5, 10, 10, 0, 0, time.UTC)
	if got := (tenMinuteSlot{}).Next(base); !got.Equal(want) {
		t.Fatalf("Next() = %v, want %v", got, want)
	}

	codes, err := NewEmailCodes(&db.Store{}, jobsDisabledSender{}, EmailConfig{
		CodeTTL: time.Minute, ResendInterval: time.Minute, SendLimit: 3, MaxAttempts: 3,
	}, strings.Repeat("k", 64))
	if err != nil {
		t.Fatal(err)
	}
	m := &Module{emailCodes: codes}
	registry := jobs.NewRegistry()
	m.River(registry)
	if registry.QueueCount() != 1 || registry.PeriodicJobCount() != 1 {
		t.Fatalf("disabled sender registration = (%d, %d), want (1, 1)", registry.QueueCount(), registry.PeriodicJobCount())
	}
}
