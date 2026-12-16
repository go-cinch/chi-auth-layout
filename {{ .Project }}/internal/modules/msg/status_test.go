package msg

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/riverqueue/river"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestUnreadStatusAndCaching(t *testing.T) {
	t.Parallel()
	m, _ := testModule(t)
	ctx := t.Context()

	if _, err := m.Status(ctx, 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid user status = %v", err)
	}
	if _, err := m.Status(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing user status = %v, want ErrNotFound", err)
	}

	// Fresh user has 0 unread messages and nil LatestUnreadAt.
	initial, err := m.Status(ctx, 2)
	if err != nil || initial.Count != 0 || initial.UserID != 2 || initial.LatestUnreadAt != nil || initial.ObservedAt <= 0 {
		t.Fatalf("initial status: %#v %v", initial, err)
	}

	// Send targeted message -> updates status in-transaction.
	targeted, err := m.Create(ctx, 1, CreateInput{
		Title:        "targeted",
		Content:      "body",
		Type:         "notice",
		Scope:        "targeted",
		RecipientIDs: []int64{2},
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		status, err := m.Status(ctx, 2)
		if err != nil || status.Count != 1 || status.LatestUnreadAt == nil || *status.LatestUnreadAt != targeted.PublishedAt || status.ObservedAt < targeted.PublishedAt {
			t.Fatalf("cached status: %#v %v", status, err)
		}
	}
}

func TestStatusRepairsMissingExpiredOrBroadcastStaleRows(t *testing.T) {
	t.Parallel()
	m, store := testModule(t)
	ctx := t.Context()

	checkNoMutationRecorder := func(t *testing.T, wantCount int64) *UnreadStatus {
		t.Helper()
		var mutated bool
		rctx := db.WithMutationRecorder(ctx, nil, func(context.Context) error {
			mutated = true
			return nil
		})
		value, err := m.Status(rctx, 2)
		if err != nil || value.Count != wantCount {
			t.Fatalf("status = %#v (want count=%d), err=%v", value, wantCount, err)
		}
		if mutated {
			t.Fatal("read-path status repair must not trigger mutation recorder")
		}
		return value
	}

	// 1. Stale broadcast (incremental delta path: userVersion < globalVersion, same withdraw_version, no expiry due).
	b1, err := m.Create(ctx, 1, CreateInput{Title: "b1", Content: "body", Type: "notice", Scope: "all"})
	if err != nil {
		t.Fatal(err)
	}
	checkNoMutationRecorder(t, 1)

	// 2. Stale broadcast fallback when broadcast_version < anchor but next_refresh_at is due during delta check
	// (we force user broadcast_version behind AND delete broadcast row or advance version to test full refresh).
	b2, err := m.Create(ctx, 1, CreateInput{Title: "b2", Content: "body", Type: "notice", Scope: "all"})
	if err != nil {
		t.Fatal(err)
	}
	// Put user 2 behind on broadcast_version with an already-expired next_refresh_at so full refresh runs.
	dbtest.Exec(t, store, `UPDATE t_user_msg_status SET next_refresh_at = 1 WHERE user_id = 2`)
	checkNoMutationRecorder(t, 2)

	// 3. Withdrawn broadcast advances withdraw_version -> triggers full recalculation.
	if err := m.DeleteSent(ctx, b2.ID); err != nil {
		t.Fatal(err)
	}
	checkNoMutationRecorder(t, 1)

	// 4. Missing status row -> recreated and recalculated on read without triggering mutation recorder.
	dbtest.Exec(t, store, `DELETE FROM t_user_msg_status WHERE user_id = 2`)
	checkNoMutationRecorder(t, 1)

	// 5. Expired message -> next_refresh_at <= observed triggers recalculation and excludes expired message.
	now := time.Now().UnixMilli()
	dbtest.Exec(t, store, `UPDATE t_msg SET published_at = $2, expired_at = $3 WHERE id = $1`, b1.ID, now-10_000, now-1_000)
	dbtest.Exec(t, store, `UPDATE t_user_msg_status SET next_refresh_at = $1 WHERE user_id = 2`, now-1_000)
	checkNoMutationRecorder(t, 0)

	// 6. Broadcast version reset (userVersion > globalVersion) -> triggers full recalculation.
	dbtest.Exec(t, store, `UPDATE t_user_msg_status SET broadcast_version = 999 WHERE user_id = 2`)
	checkNoMutationRecorder(t, 0)
}

func TestExpireStatusAndMultiBatch(t *testing.T) {
	t.Parallel()
	m, store := testModule(t)
	ctx := t.Context()

	// Empty sweep succeeds.
	if err := m.ExpireStatus(ctx); err != nil {
		t.Fatal(err)
	}

	// Cancelled context returns immediately.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if !errors.Is(m.ExpireStatus(cancelled), context.Canceled) {
		t.Fatal("expected context.Canceled")
	}

	// Insert > maxExpireStatusBatches * expireStatusBatchSize (1000) due users to exercise
	// multi-batch FOR UPDATE SKIP LOCKED draining and river.JobSnooze continuation.
	dbtest.Exec(t, store, `
INSERT INTO t_user (username, code, status)
SELECT 'expuser' || i, 'EX' || lpad(i::text, 6, '0'), 1
FROM generate_series(1, 1005) AS i`)
	dbtest.Exec(t, store, `
INSERT INTO t_user_msg_status (user_id, unread_count, latest_unread_at, next_refresh_at)
SELECT id, 1, 1000, 1
FROM t_user
WHERE username LIKE 'expuser%'`)

	var snooze *river.JobSnoozeError
	if err := m.ExpireStatus(ctx); !errors.As(err, &snooze) {
		t.Fatalf("ExpireStatus full batches = %v, want river.JobSnoozeError", err)
	}

	var remaining int64
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_user_msg_status WHERE next_refresh_at IS NOT NULL AND next_refresh_at <= 1`).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 5 {
		t.Fatalf("expected 5 due status rows remaining before snooze follow-up, got %d", remaining)
	}

	if err := m.ExpireStatus(ctx); err != nil {
		t.Fatalf("ExpireStatus snooze follow-up: %v", err)
	}
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_user_msg_status WHERE next_refresh_at IS NOT NULL AND next_refresh_at <= 1`).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("expected 0 due status rows remaining, got %d", remaining)
	}
}

func TestStatusDatabaseFailure(t *testing.T) {
	t.Parallel()
	m := rawTestModule(t)
	if _, err := m.Status(t.Context(), 2); err == nil {
		t.Fatal("expected Status DB error on raw schema")
	}
	if err := m.ExpireStatus(t.Context()); err == nil {
		t.Fatal("expected ExpireStatus DB error on raw schema")
	}
}
