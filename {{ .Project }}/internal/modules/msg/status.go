package msg

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/riverqueue/river"
)

// UnreadStatus is a compact snapshot, independent of inbox pagination. The same
// visibility predicate covers broadcasts, targeted delivery, deletion, withdrawal and expiry.
// ObservedAt provides a server-clock anchor for local notification acknowledgements.
type UnreadStatus struct {
	UserID         int64  `json:"user_id"`
	Count          int64  `json:"count"`
	LatestUnreadAt *int64 `json:"latest_unread_at"`
	ObservedAt     int64  `json:"observed_at"`
}

// The ordinary polling path reads one indexed row alongside the singleton broadcast version
// anchor. Pure new-broadcast catch-up runs an O(delta) scan over broadcasts newer than
// last_broadcast_id; full recalculation runs on personal/targeted mutations, withdrawals,
// first use by a new user, or when a scheduled expiry becomes due.
func (m *Module) Status(ctx context.Context, userID int64) (*UnreadStatus, error) {
	if userID <= 0 {
		return nil, ErrInvalid
	}
	value, due, incrementalOnly, err := m.storedStatus(ctx, userID)
	if err == nil && !due {
		return value, nil
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	err = m.statusRepairTx(ctx, []int64{userID}, func(ctx context.Context) error {
		if incrementalOnly {
			updated, err := m.refreshBroadcastDelta(ctx, []int64{userID})
			if err != nil {
				return err
			}
			if updated == 0 {
				if err := m.refreshStatus(ctx, []int64{userID}, true); err != nil {
					return err
				}
			}
		} else if err := m.refreshStatus(ctx, []int64{userID}, true); err != nil {
			return err
		}
		value, _, _, err = m.storedStatus(ctx, userID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return value, err
}

func (m *Module) storedStatus(ctx context.Context, userID int64) (*UnreadStatus, bool, bool, error) {
	value := &UnreadStatus{UserID: userID}
	var latest, expiry pgtype.Int8
	var userVersion, userWithdrawVersion, globalVersion, globalWithdrawVersion, observed int64
	err := m.store.SQL(ctx).QueryRow(ctx, `SELECT s.unread_count, s.latest_unread_at, s.next_refresh_at, s.broadcast_version, s.withdraw_version,
 COALESCE(a.version, 0), COALESCE(a.withdraw_version, 0), `+messageTime+`
 FROM t_user_msg_status s
 LEFT JOIN t_msg_broadcast_state a ON a.id = 1
 WHERE s.user_id = $1`, userID).Scan(&value.Count, &latest, &expiry, &userVersion, &userWithdrawVersion, &globalVersion, &globalWithdrawVersion, &observed)
	value.ObservedAt = observed
	if latest.Valid {
		at := latest.Int64
		value.LatestUnreadAt = &at
	}
	expired := expiry.Valid && expiry.Int64 <= observed
	due := expired || userVersion != globalVersion || userWithdrawVersion != globalWithdrawVersion
	incrementalOnly := !expired && userWithdrawVersion == globalWithdrawVersion && userVersion < globalVersion
	return value, due, incrementalOnly, err
}

func (m *Module) lockBroadcastState(ctx context.Context) error {
	executor := m.store.SQL(ctx)
	var version int64
	err := executor.QueryRow(ctx, `SELECT version FROM t_msg_broadcast_state WHERE id = 1 FOR UPDATE`).Scan(&version)
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if _, err := executor.Exec(ctx, `INSERT INTO t_msg_broadcast_state (id) VALUES (1) ON CONFLICT (id) DO NOTHING`); err != nil {
		return err
	}
	return executor.QueryRow(ctx, `SELECT version FROM t_msg_broadcast_state WHERE id = 1 FOR UPDATE`).Scan(&version)
}

func (m *Module) bumpBroadcastState(ctx context.Context) error {
	_, err := m.store.SQL(ctx).Exec(ctx, `UPDATE t_msg_broadcast_state SET version = version + 1, updated_at = `+messageTime+` WHERE id = 1`)
	return err
}

func (m *Module) advanceBroadcastState(ctx context.Context) error {
	_, err := m.store.SQL(ctx).Exec(ctx, `INSERT INTO t_msg_broadcast_state (id, created_at, updated_at, version, withdraw_version)
 VALUES (1, `+messageTime+`, `+messageTime+`, 1, 1)
 ON CONFLICT (id) DO UPDATE SET
  version = t_msg_broadcast_state.version + 1,
  withdraw_version = t_msg_broadcast_state.withdraw_version + 1,
  updated_at = `+messageTime)
	return err
}

// statusTx locks only the affected users in ascending user_id order, locking t_user
// (FOR KEY SHARE) before t_user_msg_status (FOR UPDATE) to keep lock order aligned with
// user deletion while staying compatible with FOR NO KEY UPDATE in auth flows.
func (m *Module) statusTx(ctx context.Context, users []int64, change func(context.Context) error) error {
	return m.statusTxWithUsers(ctx, users, users, change)
}

func (m *Module) statusRepairTx(ctx context.Context, users []int64, change func(context.Context) error) error {
	return m.store.Tx(ctx, func(ctx context.Context) error {
		return m.lockStatusRows(ctx, users, users, change)
	})
}

func (m *Module) statusTxWithUsers(ctx context.Context, lockUsers, statusUsers []int64, change func(context.Context) error) error {
	return m.store.MutationTx(ctx, func(ctx context.Context) error {
		return m.lockStatusRows(ctx, lockUsers, statusUsers, change)
	})
}

func (m *Module) lockStatusRows(ctx context.Context, lockUsers, statusUsers []int64, change func(context.Context) error) error {
	executor := m.store.SQL(ctx)
	userRows, err := executor.Query(ctx, `SELECT id FROM t_user WHERE id = ANY($1) ORDER BY id FOR KEY SHARE`, lockUsers)
	if err != nil {
		return err
	}
	for userRows.Next() {
		// Exhaust cursor so every existing user is locked before touching t_user_msg_status.
	}
	userRows.Close()
	if err := userRows.Err(); err != nil {
		return err
	}
	// An epoch deadline marks a newly initialized row for recalculation.
	if _, err := executor.Exec(ctx, `INSERT INTO t_user_msg_status (user_id, next_refresh_at)
 SELECT id, 0 FROM t_user WHERE id = ANY($1) ORDER BY id
 ON CONFLICT (user_id) DO NOTHING`, statusUsers); err != nil {
		return err
	}
	rows, err := executor.Query(ctx, `SELECT user_id FROM t_user_msg_status WHERE user_id = ANY($1) ORDER BY user_id FOR UPDATE`, statusUsers)
	if err != nil {
		return err
	}
	for rows.Next() {
		// Exhaust the cursor so every selected row is locked before writing.
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	return change(ctx)
}

// refreshBroadcastDelta applies O(delta) catch-up for users whose status is only behind
// on newly published broadcasts (no due expiry, no broadcast withdrawal, no version reset).
func (m *Module) refreshBroadcastDelta(ctx context.Context, users []int64) (int64, error) {
	result, err := m.store.SQL(ctx).Exec(ctx, `UPDATE t_user_msg_status s SET
 unread_count = s.unread_count + v.n,
 latest_unread_at = GREATEST(s.latest_unread_at, v.latest),
 next_refresh_at = LEAST(s.next_refresh_at, v.expiry),
 broadcast_version = v.anchor_version,
 last_broadcast_id = GREATEST(s.last_broadcast_id, v.anchor_max_id),
 updated_at = `+messageTime+`
 FROM (SELECT state.user_id, anchor.version AS anchor_version, anchor.max_broadcast_id AS anchor_max_id,
 delta.n, delta.latest, delta.expiry
 FROM (SELECT COALESCE(a.version, 0) AS version,
  COALESCE(a.withdraw_version, 0) AS withdraw_version,
  COALESCE((SELECT MAX(id) FROM t_msg WHERE scope = 1 AND withdrawn_at IS NULL), 0) AS max_broadcast_id
  FROM (SELECT 1) AS _a LEFT JOIN t_msg_broadcast_state a ON a.id = 1) anchor
 JOIN t_user_msg_status state ON state.user_id = ANY($1)
 JOIN t_user u ON u.id = state.user_id
 CROSS JOIN LATERAL (
  SELECT COUNT(*) AS n,
  MAX(b.published_at) AS latest,
  MIN(b.expired_at) AS expiry
  FROM t_msg b
  LEFT JOIN t_msg_recipient r ON r.msg_id = b.id AND r.user_id = state.user_id
  WHERE b.scope = 1 AND b.withdrawn_at IS NULL
  AND b.id > state.last_broadcast_id
  AND b.published_at >= u.created_at
  AND (b.expired_at IS NULL OR b.expired_at > `+messageTime+`)
  AND r.read_at IS NULL AND r.deleted_at IS NULL
 ) delta
 WHERE state.withdraw_version = anchor.withdraw_version
 AND state.broadcast_version < anchor.version
 AND (state.next_refresh_at IS NULL OR state.next_refresh_at > `+messageTime+`)
 ) v WHERE s.user_id = v.user_id`, users)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected(), nil
}

func (m *Module) refreshDueStatus(ctx context.Context, users []int64) error {
	updated, err := m.refreshBroadcastDelta(ctx, users)
	if err != nil {
		return err
	}
	if updated == int64(len(users)) {
		return nil
	}
	return m.refreshStatus(ctx, users, true)
}

// refreshStatus recalculates unread statistics in a single MVCC statement snapshot
// so broadcast_version, withdraw_version and last_broadcast_id match the exact broadcasts observed.
func (m *Module) refreshStatus(ctx context.Context, users []int64, dueOnly bool) error {
	duePredicate := ""
	if dueOnly {
		duePredicate = ` WHERE state.next_refresh_at <= ` + messageTime + ` OR state.broadcast_version <> anchor.version OR state.withdraw_version <> anchor.withdraw_version`
	}
	_, err := m.store.SQL(ctx).Exec(ctx, `UPDATE t_user_msg_status s SET
 unread_count = v.n, latest_unread_at = v.latest, next_refresh_at = v.expiry,
 broadcast_version = v.anchor_version, withdraw_version = v.anchor_withdraw_version,
 last_broadcast_id = v.anchor_max_id, updated_at = `+messageTime+`
 FROM (SELECT state.user_id, anchor.version AS anchor_version, anchor.withdraw_version AS anchor_withdraw_version,
 anchor.max_broadcast_id AS anchor_max_id, aggregate.*
 FROM (SELECT COALESCE(a.version, 0) AS version,
  COALESCE(a.withdraw_version, 0) AS withdraw_version,
  COALESCE((SELECT MAX(id) FROM t_msg WHERE scope = 1 AND withdrawn_at IS NULL), 0) AS max_broadcast_id
  FROM (SELECT 1) AS _a LEFT JOIN t_msg_broadcast_state a ON a.id = 1) anchor
 JOIN t_user_msg_status state ON state.user_id = ANY($1)
 CROSS JOIN LATERAL (
 SELECT COUNT(*) AS n,
 MAX(m.published_at) AS latest,
 MIN(m.expired_at) AS expiry FROM (
 SELECT b.published_at, b.expired_at FROM t_msg b
 JOIN t_user u ON u.id = state.user_id
 LEFT JOIN t_msg_recipient r ON r.msg_id = b.id AND r.user_id = state.user_id
 WHERE b.scope = 1 AND b.withdrawn_at IS NULL AND b.published_at >= u.created_at
 AND (b.expired_at IS NULL OR b.expired_at > `+messageTime+`)
 AND r.read_at IS NULL AND r.deleted_at IS NULL
 UNION ALL
 SELECT target.published_at, target.expired_at FROM t_msg_recipient d
 JOIN t_msg target ON target.id = d.msg_id
 WHERE d.user_id = state.user_id AND d.read_at IS NULL AND d.deleted_at IS NULL
 AND target.scope = 2 AND target.withdrawn_at IS NULL
 AND (target.expired_at IS NULL OR target.expired_at > `+messageTime+`)
 ) m
 ) aggregate`+duePredicate+`
 ) v WHERE s.user_id = v.user_id`, users)
	return err
}

// Sending targeted messages increments persisted statistics without rescanning every
// recipient's message history. broadcast_version is intentionally untouched so any
// concurrent broadcast version bump is caught on the next status read.
func (m *Module) addStatus(ctx context.Context, users []int64, published int64, expiry any) error {
	_, err := m.store.SQL(ctx).Exec(ctx, `UPDATE t_user_msg_status SET
 unread_count = unread_count + 1, latest_unread_at = GREATEST(latest_unread_at, $2),
 next_refresh_at = LEAST(next_refresh_at, $3::bigint), updated_at = `+messageTime+`
 WHERE user_id = ANY($1)`, users, published, expiry)
	return err
}

const (
	expireStatusBatchSize       = 100
	maxExpireStatusBatches      = 10
	expireStatusSnoozeDelay     = 5 * time.Second
	defaultExpireStatusInterval = 24 * time.Hour
)

// ExpireStatus bounds each River maintenance sweep for scheduled publication and expiry
// deadlines. Locking candidates directly with FOR UPDATE SKIP LOCKED lets concurrent
// executions skip busy rows without contending or rewriting inactive users whose stale
// broadcast_version is repaired lazily on Status access. When all batches are full, it
// returns river.JobSnooze so River continues draining remaining rows cleanly.
func (m *Module) ExpireStatus(ctx context.Context) error {
	for batch := range maxExpireStatusBatches {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var processed int
		err := m.store.Tx(ctx, func(ctx context.Context) error {
			rows, err := m.store.SQL(ctx).Query(ctx, `SELECT user_id FROM t_user_msg_status
 WHERE next_refresh_at <= `+messageTime+`
 ORDER BY next_refresh_at, user_id
 LIMIT 100
 FOR UPDATE SKIP LOCKED`)
			if err != nil {
				return err
			}
			var locked []int64
			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					rows.Close()
					return err
				}
				locked = append(locked, id)
			}
			rows.Close()
			if err := rows.Err(); err != nil || len(locked) == 0 {
				return err
			}
			processed = len(locked)
			return m.refreshStatus(ctx, locked, true)
		})
		if err != nil {
			return err
		}
		if processed < expireStatusBatchSize {
			return nil
		}
		if batch == maxExpireStatusBatches-1 {
			return river.JobSnooze(expireStatusSnoozeDelay)
		}
	}
	return nil
}
