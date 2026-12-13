package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/modules/action"
)

type AlertTier struct {
	Window time.Duration
	Count  int
}

func validateAlertTiers(tiers []AlertTier) error {
	for i, t := range tiers {
		if t.Window < time.Millisecond || t.Window%time.Millisecond != 0 || t.Count < 1 ||
			(i > 0 && (t.Window < tiers[i-1].Window || t.Count <= tiers[i-1].Count)) {
			return errors.New("auth.email.alertTiers requires positive, ascending windows and strictly increasing counts")
		}
	}
	return nil
}

func (e *EmailCodes) recordSensitiveOperation(tx context.Context, userID int64, operation string) error {
	if len(e.config.AlertTiers) == 0 {
		return nil
	}
	conn := e.store.SQL(tx)
	// Order each actor's events by commit, with no contention between different users.
	if _, err := conn.Exec(tx, `SELECT pg_advisory_xact_lock(hashtextextended(COALESCE(current_schema(), '') || ':' || $1, 75016))`, fmt.Sprint(userID)); err != nil {
		return err
	}
	kind, permissionRelated := sensitiveOperationCategory(operation)
	_, err := conn.Exec(tx, `INSERT INTO t_sensitive_operation(user_id,operation_kind,permission_related) VALUES($1,$2,$3)`, userID, sensitiveOperationKindCode(kind), permissionRelated || action.IsPermissionMutation(tx))
	return err
}

// Notice rows are a transactional outbox. SMTP and retries run after commit;
// recovery and unlink transitions can complete while the transport is offline.
func (m *Module) enrollmentNotice(ctx context.Context, uid int64) error {
	if !m.sensitiveEmailEnabled() {
		return nil
	}
	var env outboxEnvelope
	var now int64
	err := m.store.SQL(ctx).QueryRow(ctx, `SELECT CASE WHEN s.totp_recovery_pending THEN 9::smallint ELSE 8::smallint END,
        u.id, u.email, s.credential_version, COALESCE(u.username, ''), COALESCE(u.metadata->>'language', ''), `+db.NowMSExpr+`
        FROM t_user AS u JOIN t_user_security AS s ON s.user_id = u.id
        WHERE u.id=$1 AND u.email IS NOT NULL AND u.email_verified_at IS NOT NULL`, uid).Scan(
		&env.purposeCode, &env.userID, &env.recipient, &env.credentialVersion, &env.account, &env.language, &now)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	id, err := randomSessionValue()
	if err != nil {
		return err
	}
	env.ticketID = id
	env.createdAt = now
	env.expiredAt = now + (24 * time.Hour).Milliseconds()
	return m.emailCodes.insertSealedEmail(ctx, env)
}

func (e *EmailCodes) unlinkNotice(ctx context.Context, uid, version int64, address string) error {
	id, err := randomSessionValue()
	if err != nil {
		return err
	}
	return e.loadAndInsertSealedEmail(ctx, outboxEnvelope{
		ticketID:          id,
		userID:            uid,
		purposeCode:       emailPurposeUnlinkNotice,
		recipient:         address,
		credentialVersion: version,
		ttl:               24 * time.Hour,
	})
}

// Queue the confirmation in the binding transaction, using only the newly
// verified persisted address. Workers cannot send it before that transaction commits.
func (e *EmailCodes) emailLinkedNotice(ctx context.Context, uid int64) error {
	var env outboxEnvelope
	var now int64
	err := e.store.SQL(ctx).QueryRow(ctx, `SELECT u.id, u.email, s.credential_version, COALESCE(u.username, ''), COALESCE(u.metadata->>'language', ''), `+db.NowMSExpr+`
        FROM t_user AS u JOIN t_user_security AS s ON s.user_id = u.id
        WHERE u.id=$1 AND u.email IS NOT NULL AND u.email_verified_at IS NOT NULL`, uid).Scan(
		&env.userID, &env.recipient, &env.credentialVersion, &env.account, &env.language, &now)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	id, err := randomSessionValue()
	if err != nil {
		return err
	}
	env.ticketID = id
	env.purposeCode = emailPurposeEmailLinked
	env.createdAt = now
	env.expiredAt = now + (24 * time.Hour).Milliseconds()
	return e.insertSealedEmail(ctx, env)
}

const defaultSensitiveScanBatchSize = 1000

func (e *EmailCodes) sensitiveScanLimit() int {
	if e.sensitiveScanBatchSize > 0 {
		return e.sensitiveScanBatchSize
	}
	return defaultSensitiveScanBatchSize
}

// Each invocation atomically reserves a ten-minute database time slot, marks
// visible pending events in bounded (created_at, id) batches and writes at most
// one notice per actor. Inserts racing a statement snapshot remain pending,
// even when their IDs precede the batch.
func (e *EmailCodes) ScanSensitiveOperations(ctx context.Context) error {
	tiers := e.config.AlertTiers
	if len(tiers) == 0 {
		return nil
	}
	windows, counts := make([]int64, len(tiers)), make([]int64, len(tiers))
	for i, t := range tiers {
		windows[i], counts[i] = t.Window.Milliseconds(), int64(t.Count)
	}
	batchSize := e.sensitiveScanLimit()
	notified := make(map[int64]bool)
	var scanID int64
	var scanned bool
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var claimedCount int64
		var keepGoing bool
		err := e.store.Tx(ctx, func(tx context.Context) error {
			db := e.store.SQL(tx)
			var acquired bool
			if err := db.QueryRow(tx, `SELECT pg_try_advisory_xact_lock(hashtextextended(COALESCE(current_schema(), ''), 173529021104))`).Scan(&acquired); err != nil || !acquired {
				return err
			}
			if scanID == 0 {
				err := db.QueryRow(tx, `INSERT INTO t_sensitive_scan(slot) VALUES (floor(extract(epoch FROM statement_timestamp())/600)::bigint)
            ON CONFLICT(slot) DO UPDATE SET slot = EXCLUDED.slot WHERE NOT t_sensitive_scan.completed RETURNING id`).Scan(&scanID)
				if errors.Is(err, pgx.ErrNoRows) {
					return nil
				}
				if err != nil {
					return err
				}
			}
			// Count through each event millisecond using [event+1-window, event+1).
			// The ID cutoff separately orders events sharing the same millisecond.
			// Stop counting after threshold+1 even for a large burst. Count == threshold is a new crossing. While a higher tier is active,
			// a lower crossing is suppressed. ID breaks timestamp ties for bursts.
			rows, err := db.Query(tx, `WITH batch AS (
            SELECT id FROM t_sensitive_operation
            WHERE scan_id IS NULL
            ORDER BY created_at, id LIMIT $4 FOR UPDATE SKIP LOCKED
        ), pending AS (
            UPDATE t_sensitive_operation SET scan_id=$1,updated_at=floor(extract(epoch FROM statement_timestamp())*1000)::bigint
            WHERE id IN (SELECT id FROM batch) RETURNING id,user_id,created_at
        ), tiers AS (SELECT * FROM unnest($2::bigint[], $3::bigint[]) WITH ORDINALITY AS t(ms,minimum,rank)),
        observed AS (
            SELECT p.*, tier.*, sample.n FROM pending p CROSS JOIN tiers tier
            CROSS JOIN LATERAL (SELECT count(*) n FROM (SELECT 1 FROM t_sensitive_operation h
                WHERE h.user_id=p.user_id AND h.created_at>=p.created_at+1-tier.ms AND h.created_at<p.created_at+1
                  AND (h.created_at,h.id)<=(p.created_at,p.id) LIMIT tier.minimum+1) bounded) sample
            WHERE sample.n >= tier.minimum
        ), highest_active AS (
            SELECT DISTINCT ON(id) * FROM observed ORDER BY id,rank DESC
        ), highest_crossing AS (
            SELECT DISTINCT ON(user_id) * FROM highest_active WHERE n=minimum ORDER BY user_id,rank DESC,created_at DESC,id DESC
        ), summary_windows AS (
            SELECT x.*, endpoint.created_at+1 AS ended_at, endpoint.id AS end_id
            FROM highest_crossing x
            CROSS JOIN LATERAL (
                SELECT o.created_at,o.id FROM observed o
                WHERE o.user_id=x.user_id AND o.rank=x.rank
                    AND (o.created_at,o.id)>=(x.created_at,x.id)
                ORDER BY o.created_at DESC,o.id DESC LIMIT 1
            ) endpoint
        ), notices AS (
            SELECT 'activity-' || $1::bigint::text || '-' || x.user_id AS ticket_id, x.user_id, u.email, s.credential_version,
                floor(extract(epoch FROM statement_timestamp())*1000)::bigint AS created_at,
                floor(extract(epoch FROM statement_timestamp())*1000)::bigint+86400000 AS expired_at,
                jsonb_build_object('version',2,'started_at',x.ended_at-x.ms,'ended_at',x.ended_at,
                    'create_count',summary.created,'delete_count',summary.deleted,
                    'update_count',summary.updated,'permission_count',summary.permissions,'other_count',summary.other)::text AS detail,
                COALESCE(u.username, '') AS account, COALESCE(u.metadata->>'language', '') AS language
            FROM summary_windows x JOIN t_user u ON u.id=x.user_id JOIN t_user_security s ON s.user_id=u.id
            CROSS JOIN LATERAL (
                SELECT count(*) FILTER (WHERE h.operation_kind=1) AS created,
                    count(*) FILTER (WHERE h.operation_kind=3) AS deleted,
                    count(*) FILTER (WHERE h.operation_kind=2) AS updated,
                    count(*) FILTER (WHERE h.permission_related) AS permissions,
                    count(*) FILTER (WHERE h.operation_kind=4) AS other
                FROM t_sensitive_operation h
                WHERE h.user_id=x.user_id AND h.created_at>=x.ended_at-x.ms AND h.created_at<x.ended_at
                    AND (h.created_at,h.id)<=(x.ended_at-1,x.end_id)
            ) summary
            WHERE u.email_verified_at IS NOT NULL AND u.email IS NOT NULL
        )
        SELECT (SELECT count(*) FROM pending)::bigint AS claimed_count,
            n.ticket_id, n.user_id, n.email, n.credential_version, n.created_at, n.expired_at, n.detail, n.account, n.language
        FROM (SELECT 1) AS _batch
        LEFT JOIN notices n ON TRUE`, scanID, windows, counts, batchSize)
			if err != nil {
				return err
			}
			var pending []outboxEnvelope
			for rows.Next() {
				var (
					claimed           int64
					ticketID          pgtype.Text
					userID            pgtype.Int8
					recipient         pgtype.Text
					credentialVersion pgtype.Int8
					createdAt         pgtype.Int8
					expiredAt         pgtype.Int8
					detail            pgtype.Text
					account           pgtype.Text
					language          pgtype.Text
				)
				if err = rows.Scan(&claimed, &ticketID, &userID, &recipient, &credentialVersion, &createdAt, &expiredAt, &detail, &account, &language); err != nil {
					rows.Close()
					return err
				}
				claimedCount = claimed
				if !ticketID.Valid || !userID.Valid || !recipient.Valid || !credentialVersion.Valid || !createdAt.Valid || !expiredAt.Valid || !detail.Valid || !account.Valid || !language.Valid {
					continue
				}
				pending = append(pending, outboxEnvelope{
					purposeCode:       emailPurposeSensitiveNotice,
					ticketID:          ticketID.String,
					userID:            userID.Int64,
					recipient:         recipient.String,
					credentialVersion: credentialVersion.Int64,
					createdAt:         createdAt.Int64,
					expiredAt:         expiredAt.Int64,
					detail:            detail.String,
					account:           account.String,
					language:          language.String,
				})
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return err
			}
			batchNotified := make([]int64, 0, len(pending))
			for _, env := range pending {
				if notified[env.userID] {
					continue
				}
				if err = e.insertSealedEmailIdempotent(tx, env); err != nil {
					return err
				}
				batchNotified = append(batchNotified, env.userID)
			}
			for _, uid := range batchNotified {
				notified[uid] = true
			}
			scanned = true
			keepGoing = claimedCount >= int64(batchSize)
			if !keepGoing {
				if _, err = db.Exec(tx, `UPDATE t_sensitive_scan SET completed = TRUE WHERE id = $1`, scanID); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		if !keepGoing {
			break
		}
	}
	if !scanned {
		return nil
	}
	return e.pruneClaimedSensitiveOperations(ctx, windows[len(windows)-1])
}

// pruneClaimedSensitiveOperations removes claimed operation records outside the active
// sliding-window horizon in bounded autocommit batches backed by idx_sensitive_operation_claimed_created.
func (e *EmailCodes) pruneClaimedSensitiveOperations(ctx context.Context, maxWindowMS int64) error {
	const query = `WITH expired AS (
            SELECT id FROM t_sensitive_operation
            WHERE scan_id IS NOT NULL AND created_at < (
                SELECT LEAST(
                    FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint,
                    COALESCE((SELECT MIN(created_at) FROM t_sensitive_operation WHERE scan_id IS NULL), 9223372036854775807)
                ) - $1
            )
            ORDER BY created_at, id LIMIT $2 FOR UPDATE SKIP LOCKED
        ) DELETE FROM t_sensitive_operation t USING expired WHERE t.id = expired.id`
	for range historyMaxBatchesPerTable {
		if err := ctx.Err(); err != nil {
			return err
		}
		result, err := e.store.SQL(ctx).Exec(ctx, query, maxWindowMS, historyBatchSize)
		if err != nil {
			return err
		}
		if result.RowsAffected() < historyBatchSize {
			return nil
		}
	}
	return nil
}

// Count successful requests, not affected rows. Permission counts overlap CRUD totals.
func sensitiveOperationCategory(operation string) (kind string, permissionRelated bool) {
	method, target, ok := strings.Cut(operation, " ")
	if !ok {
		return "other", false
	}
	target = path.Clean(target)
	parts := strings.Split(strings.Trim(target, "/"), "/")
	root := parts[0]
	permissionRelated = root == "role" || root == "action" || root == "user-group" ||
		(root == "user" && ((method == "POST" && len(parts) == 1) || method == "DELETE"))
	switch method {
	case "DELETE":
		return "delete", permissionRelated
	case "PATCH", "PUT":
		return "update", permissionRelated
	case "POST":
		if len(parts) == 1 {
			switch root {
			case "user", "role", "action", "user-group", "dictionary", "mail-template":
				return "create", permissionRelated
			}
		}
		return "update", permissionRelated
	default:
		return "other", false
	}
}

type sensitiveActivityCounts struct {
	Version     int   `json:"version"`
	StartedAt   int64 `json:"started_at"`
	EndedAt     int64 `json:"ended_at"`
	Created     int64 `json:"create_count"`
	Deleted     int64 `json:"delete_count"`
	Updated     int64 `json:"update_count"`
	Permissions int64 `json:"permission_count"`
	Other       int64 `json:"other_count"`
}

func sensitiveActivitySummary(detail, language string) string {
	var counts sensitiveActivityCounts
	if json.Unmarshal([]byte(detail), &counts) != nil || counts.Version != 2 {
		return ""
	}
	var lines []string
	if language == "en-US" {
		lines = []string{fmt.Sprintf("Created: %d", counts.Created), fmt.Sprintf("Deleted: %d", counts.Deleted), fmt.Sprintf("Updated: %d", counts.Updated)}
		if counts.Other > 0 {
			lines = append(lines, fmt.Sprintf("Other: %d", counts.Other))
		}
		lines = append(lines, fmt.Sprintf("Of these, permission-related: %d", counts.Permissions))
	} else {
		lines = []string{fmt.Sprintf("创建：%d 次", counts.Created), fmt.Sprintf("删除：%d 次", counts.Deleted), fmt.Sprintf("修改：%d 次", counts.Updated)}
		if counts.Other > 0 {
			lines = append(lines, fmt.Sprintf("其他：%d 次", counts.Other))
		}
		lines = append(lines, fmt.Sprintf("其中涉及权限：%d 次", counts.Permissions))
	}
	return strings.Join(lines, "\n")
}

// Persisted window bounds are the same [start, end) bounds used by the aggregate.
func sensitiveActivityPeriod(detail, language, timezone string) (string, string) {
	unknown := "未记录"
	if language == "en-US" {
		unknown = "Not recorded"
	}
	var counts sensitiveActivityCounts
	if json.Unmarshal([]byte(detail), &counts) != nil || counts.Version != 2 ||
		counts.StartedAt <= 0 || counts.EndedAt <= 0 || counts.StartedAt > counts.EndedAt {
		return unknown, unknown
	}
	location := emailTimeZone(timezone)
	return time.UnixMilli(counts.StartedAt).In(location).Format(time.RFC3339),
		time.UnixMilli(counts.EndedAt).In(location).Format(time.RFC3339)
}
