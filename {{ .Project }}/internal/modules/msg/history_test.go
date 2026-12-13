package msg

import (
	"context"
	"errors"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestCleanupHistoryRetentionAndBatches(t *testing.T) {
	t.Parallel()
	m, store := testModule(t)
	ctx := t.Context()

	now := time.Now().UnixMilli()
	oldWithdrawn := now - (10 * 24 * time.Hour).Milliseconds()
	recentWithdrawn := now - (2 * 24 * time.Hour).Milliseconds()
	oldExpired := now - (100 * 24 * time.Hour).Milliseconds()
	recentExpired := now - (10 * 24 * time.Hour).Milliseconds()

	// Seed 22 old withdrawn messages (> historyBatchSize=20 to exercise multi-batch loop),
	// 1 recent withdrawn message, 2 old expired messages (one with recipients), 1 recent expired,
	// and 1 active targeted message without expiry.
	dbtest.Exec(t, store, `
INSERT INTO t_msg (title, content, type, scope, sender_id, published_at, expired_at, withdrawn_at)
SELECT 'old-w-' || i, 'body', 1, 2, 1, $1, NULL, $2
FROM generate_series(1, 22) AS i`, oldWithdrawn-1000, oldWithdrawn)
	dbtest.Exec(t, store, `
INSERT INTO t_msg (title, content, type, scope, sender_id, published_at, expired_at, withdrawn_at)
VALUES
  ('recent-w', 'body', 1, 2, 1, $1, NULL, $2),
  ('old-exp-1', 'body', 2, 2, 1, $3, $4, NULL),
  ('old-exp-2', 'body', 2, 1, 1, $3, $4, NULL),
  ('recent-exp', 'body', 2, 1, 1, $5, $6, NULL),
  ('active-targeted', 'body', 2, 2, 1, $7, NULL, NULL)`,
		recentWithdrawn-1000, recentWithdrawn,
		oldExpired-1000, oldExpired,
		recentExpired-1000, recentExpired,
		now-1000)

	// Attach recipients to old expired and old withdrawn messages to verify child-first cleanup.
	dbtest.Exec(t, store, `
INSERT INTO t_msg_recipient (msg_id, user_id)
SELECT id, 2 FROM t_msg WHERE title IN ('old-w-1', 'old-exp-1', 'active-targeted')`)

	// Negative values clamp to 0; disabled retention removes nothing.
	m.SetRetention(-1, -5)
	if err := m.CleanupHistory(ctx); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_msg`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 27 {
		t.Fatalf("disabled cleanup modified rows: got %d want 27", count)
	}

	// Withdrawn-only cleanup removes the 22 old withdrawn messages while keeping recent withdrawn & expired.
	m.SetRetention(0, 7)
	if err := m.CleanupHistory(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_msg`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 5 {
		t.Fatalf("after withdrawn cleanup: got %d want 5", count)
	}

	// Expired-only cleanup removes the 2 old expired messages and their recipients, keeping recent-w, recent-exp, active-targeted.
	m.SetRetention(90, 0)
	if err := m.CleanupHistory(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_msg`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 3 {
		t.Fatalf("after expired cleanup: got %d want 3", count)
	}

	// Both enabled is a clean no-op when nothing remains past retention.
	m.SetRetention(90, 7)
	if err := m.CleanupHistory(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_msg_recipient`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected only active-targeted recipient remaining, got %d", count)
	}
}

func TestCleanupHistoryErrors(t *testing.T) {
	t.Parallel()
	m := rawTestModule(t)
	m.SetRetention(90, 7)
	if err := m.CleanupHistory(t.Context()); err == nil {
		t.Fatal("expected CleanupHistory DB error on raw schema")
	}

	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := m.CleanupHistory(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled cleanup = %v, want context.Canceled", err)
	}
}
