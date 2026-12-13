package auth

import (
	"context"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
	"github.com/riverqueue/river"
)

func TestScanSensitiveOperationsAndTiers(t *testing.T) {
	t.Parallel()
	tiers := []AlertTier{ {Window: time.Minute, Count: 2}, {Window: 3 * time.Minute, Count: 5}}
	for _, invalid := range [][]AlertTier{ { {Window: 0, Count: 2}}, {tiers[1], tiers[0]}, { {Window: time.Minute, Count: 0}}} {
		if validateAlertTiers(invalid) == nil {
			t.Fatal("invalid tiers")
		}
	}

	e, store, _ := newEmailCodeTest(t)
	e.config.AlertTiers = []AlertTier{ {Window: time.Minute, Count: 2}}
	e.sensitiveScanBatchSize = 2
	setUserEmail(t, store, 3, "u3@example.test", true)
	setUserEmail(t, store, 4, "u4@example.test", true)
	now := time.Now().UnixMilli()
	// Insert 2 operations for user 3 and 2 for user 4 (crossing batch size 2) plus 1 old prunable row.
	dbtest.Exec(t, store, `
		INSERT INTO t_sensitive_operation (user_id, operation_kind, permission_related, created_at)
		VALUES
			(3, 1, TRUE, $1),
			(3, 2, FALSE, $1),
			(4, 3, TRUE, $1),
			(4, 1, FALSE, $1)
	`, now-1000)

	var enqueued []string
	e.enqueueJob = func(_ context.Context, args river.JobArgs, _ *river.InsertOpts) error {
		if job, ok := args.(emailDelivery); ok {
			enqueued = append(enqueued, job.TicketID)
		}
		return nil
	}
	if err := e.ScanSensitiveOperations(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(enqueued) != 2 {
		t.Fatalf("expected 2 enqueued notices (users 3 and 4), got %v", enqueued)
	}
	// Running again in the same 10-minute slot is a no-op (already completed).
	enqueued = nil
	if err := e.ScanSensitiveOperations(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(enqueued) != 0 {
		t.Fatalf("duplicate scan in same slot enqueued %v", enqueued)
	}
}

func TestSecurityNoticeOutbox(t *testing.T) {
	t.Parallel()
	m, store, ctx, identity, _ := newVerificationTest(t)
	if err := m.enrollmentNotice(ctx, identity.UserID); err != nil {
		t.Fatal(err)
	}
	attachTestEmail(t, m)
	e := m.emailCodes
	e.config.AlertTiers = []AlertTier{ {Window: time.Minute, Count: 3}}
	setUserEmail(t, store, identity.UserID, "owner@example.test", true)

	if err := e.recordSensitiveOperation(ctx, identity.UserID, "DELETE /msg/sent/1"); err != nil {
		t.Fatal(err)
	}
	if err := m.enrollmentNotice(ctx, identity.UserID); err != nil {
		t.Fatal(err)
	}
	if err := e.unlinkNotice(ctx, identity.UserID, identity.CredentialVersion, "old@example.test"); err != nil {
		t.Fatal(err)
	}
	if err := e.emailLinkedNotice(ctx, identity.UserID); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := store.DB.QueryRow(t.Context(), `SELECT COUNT(*) FROM t_auth_email_outbox WHERE user_id=$1`, identity.UserID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 3 {
		t.Fatalf("expected 3 security notice outbox rows, got %d", count)
	}
}

func TestSensitiveOperationCategories(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		operation, kind string
		permission      bool
	}{
		{"POST /user", "create", true}, {"POST /dictionary/", "create", false},
		{"POST /mail-template/9/publish", "update", false}, {"POST /auth/totp/confirm", "update", false},
		{"PATCH /role/1", "update", true}, {"PUT /action/1", "update", true},
		{"PATCH /user-group/1", "update", true}, {"PATCH /user/1", "update", false},
		{"DELETE /msg/sent/1,2", "delete", false}, {"DELETE /user/1", "delete", true},
		{"PATCH /role-other/1", "update", false}, {"unknown", "other", false},
	} {
		kind, permission := sensitiveOperationCategory(tc.operation)
		if kind != tc.kind || permission != tc.permission {
			t.Fatalf("%s: %s %v", tc.operation, kind, permission)
		}
	}
}

func TestSensitiveActivitySummaryLanguages(t *testing.T) {
	t.Parallel()
	detail := `{"version":2,"started_at":1700000000000,"ended_at":1700003600000,"create_count":3,"delete_count":2,"update_count":4,"permission_count":2}`
	if got := sensitiveActivitySummary(detail, "zh-CN"); got != "创建：3 次\n删除：2 次\n修改：4 次\n其中涉及权限：2 次" {
		t.Fatal(got)
	}
	if got := sensitiveActivitySummary(detail, "en-US"); got != "Created: 3\nDeleted: 2\nUpdated: 4\nOf these, permission-related: 2" {
		t.Fatal(got)
	}
	if sensitiveActivitySummary(detail, "") != sensitiveActivitySummary(detail, "zh-CN") {
		t.Fatal("language fallback mismatch")
	}
	if got := sensitiveActivitySummary(`{"version":2,"started_at":1700000000000,"ended_at":1700003600000,"other_count":2}`, "en-US"); got != "Created: 0\nDeleted: 0\nUpdated: 0\nOther: 2\nOf these, permission-related: 0" {
		t.Fatal(got)
	}
}
