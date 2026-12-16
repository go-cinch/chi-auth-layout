# Messages

## Publication retries and soft withdrawal

For a keyed `POST /msg`, `(sender_id, request_key)` on `t_msg` identifies one publication.
The message, recipients, and unread counters commit together.
Retrying the same payload returns the original message ID and publication time.
Reusing a key for different content returns 409. Withdrawing a publication sets
`t_msg.withdrawn_at` instead of physically deleting the row so inbox and active sent
queries exclude it, while idempotency replay returns 404 and cannot republish it.
Unkeyed clients continue to create a new publication on each request.

## Sent message detail selection

`GET /msg/sent/{id}` accepts `f` with the message list fields (including `withdrawn_at`)
plus `recipient_ids` and `recipients`. Omitted `f` preserves the complete legacy detail.
Explicit selections return only those fields, with no required metadata.
For example, `f=id,title,content` does not query recipients. `f=recipient_ids`
reads recipient IDs without joining users; selecting `recipients` loads their
`id`, `username`, and `code`. Selecting both reuses one query. Selected recipient
arrays remain `[]` for broadcast messages or an empty recipient set, and selected
nullable timestamps remain `null`. Invalid or repeated selectors return HTTP 400
before database access. Clients send the fields required by their current view.

## Personal message status and lazy broadcast version anchor

`GET /msg/unread-count` reads `t_user_msg_status` by its primary key alongside the
singleton `t_msg_broadcast_state` version anchor.
The existing response (`count`, `latest_unread_at`, `observed_at`, `user_id`)
is unchanged. Normal polling does not join messages or aggregate inbox rows.

The broadcast version anchor (`t_msg_broadcast_state`, single row `id = 1`) stores a
monotonic `version` counter incremented atomically on every broadcast publication or
broadcast withdrawal (O(1) write, zero per-user fanout, zero database-wide advisory lock).

The status table (`t_user_msg_status`) stores:

| Column | Meaning |
| --- | --- |
| `user_id` | Unique owner; cascades when the user is deleted |
| `broadcast_version` | Last `t_msg_broadcast_state.version` incorporated into this row |
| `unread_count` | Visible, unread, undeleted, unexpired, non-withdrawn messages |
| `latest_unread_at` | Latest publication in that set; null when empty |
| `next_refresh_at` | Next unread publication or expiry; null when none |

`t_msg` and sparse `t_msg_recipient` rows remain the source of truth. Statistics are
rebuildable from messages and receipts without changing read receipts. New users
initialize their row on first access or targeted delivery.

Publication, visibility, receipt timestamps, expiry validation, withdrawal timestamps,
and refresh checks use PostgreSQL's Unix-millisecond statement time, not the application
host clock. User registration timestamps use the same database clock for broadcast
eligibility. Statements after lock acquisition use a fresh time (not transaction start
time).

```text
broadcast send / broadcast withdraw:
  begin transaction
  lock singleton t_msg_broadcast_state (id = 1) / t_msg row
  insert or soft-withdraw t_msg (withdrawn_at) and purge withdrawn t_msg_recipient rows
  increment t_msg_broadcast_state.version by 1 (O(1))
  commit

targeted send / targeted withdraw / read / personal delete / read-all:
  begin transaction
  lock only affected users (t_user FOR KEY SHARE -> t_user_msg_status FOR UPDATE in user_id order)
  perform mutation (purging withdrawn t_msg_recipient rows on withdraw) and update/recalculate only affected users in one MVCC snapshot
  commit together

status(user):
  read t_user_msg_status row + singleton t_msg_broadcast_state.version
  if absent, next_refresh_at <= now, or broadcast_version < anchor.version:
    transaction: lock user, repair in one MVCC snapshot, reread
  return count, latest timestamp and server observation time

periodic expiry sweep (River job `msg_expire_status`):
  runs at `msg.expireStatusInterval` (default `24h`, set `0s` to disable); drains up to 10 batches of 100 users with next_refresh_at <= now using FOR UPDATE SKIP LOCKED and snoozes to continue if more rows remain
  inactive users with stale broadcast_version are not rewritten in background; they repair lazily on Status access

daily history cleanup (River job `msg_history_cleanup`):
  removes soft-withdrawn rows older than `msg.withdrawnRetentionDays` (default 7, 0 disables)
  removes expired rows (`expired_at IS NOT NULL`) older than `msg.expiredRetentionDays` (default 90, 0 disables), cascading `t_msg_recipient`
  active messages with `expired_at IS NULL` are never removed automatically
```
