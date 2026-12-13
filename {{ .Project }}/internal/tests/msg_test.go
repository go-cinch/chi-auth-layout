package tests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"net/http/httptest"

	"strings"
	"sync"
	"testing"
	"time"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/config"
	"{{ .Computed.module_name_final }}/internal/common/idempotency"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/common/server"
	"{{ .Computed.module_name_final }}/internal/modules/action"
	"{{ .Computed.module_name_final }}/internal/modules/auth"
	"{{ .Computed.module_name_final }}/internal/modules/msg"
	"{{ .Computed.module_name_final }}/internal/modules/role"
	"{{ .Computed.module_name_final }}/internal/modules/user"
)

func TestMessageDeliveryAndIsolation(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	limits, _ := pagination.New(100, 100)
	m := msg.New(store, limits)
	ctx := t.Context()
	// Stable registration times also exercise exclusion of later registrations.
	if _, err := store.DB.Exec(ctx, `UPDATE t_user SET created_at = FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint - 86400000`); err != nil {
		t.Fatal(err)
	}
	broadcast, err := m.Create(ctx, 1, msg.CreateInput{Title: "broadcast", Content: "<script>plain text</script>", Type: "notice", Scope: "all"})
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_msg_recipient WHERE msg_id=$1`, broadcast.ID).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if status, err := m.Status(ctx, 2); err != nil || status.Count != 1 {
		t.Fatal(status, err)
	}
	if _, err := m.Get(ctx, 2, broadcast.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_msg_recipient WHERE msg_id=$1`, broadcast.ID).Scan(&n); err != nil || n != 0 {
		t.Fatal("read query inserted state", n, err)
	}
	if err := m.Read(ctx, 2, broadcast.ID); err != nil {
		t.Fatal(err)
	}
	first, err := m.Get(ctx, 2, broadcast.ID)
	if err != nil || first.ReadAt == nil {
		t.Fatal(first, err)
	}
	if err := m.Read(ctx, 2, broadcast.ID); err != nil {
		t.Fatal(err)
	}
	again, _ := m.Get(ctx, 2, broadcast.ID)
	if *again.ReadAt != *first.ReadAt {
		t.Fatal("read timestamp changed")
	}
	if status, err := m.Status(ctx, 3); err != nil || status.Count != 1 {
		t.Fatal("cross-user state", status, err)
	}
	for range 2 {
		if err := m.Delete(ctx, 3, broadcast.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.Get(ctx, 3, broadcast.ID); !errors.Is(err, msg.ErrNotFound) {
		t.Fatal(err)
	}
	if err := m.ReadAll(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if status, err := m.Status(ctx, 3); err != nil || status.Count != 0 {
		t.Fatal("deleted broadcast reappeared", status, err)
	}
	targeted, err := m.Create(ctx, 1, msg.CreateInput{Title: "targeted", Content: "body", Type: "system", Scope: "targeted", RecipientIDs: []int64{2, 2}})
	if err != nil {
		t.Fatal(err)
	}
	var recipientName, recipientCode string
	if err := store.DB.QueryRow(ctx, `SELECT username, code FROM t_user WHERE id = 2`).Scan(&recipientName, &recipientCode); err != nil {
		t.Fatal(err)
	}
	if len(targeted.Recipients) != 1 || targeted.Recipients[0].Username != recipientName || targeted.Recipients[0].Code != recipientCode {
		t.Fatalf("recipient identity: %#v", targeted.Recipients)
	}
	if _, err := store.DB.Exec(ctx, `UPDATE t_user SET username = 'renamed-recipient' WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	current, err := m.GetSent(ctx, targeted.ID)
	if err != nil || len(current.Recipients) != 1 || current.Recipients[0].Username != "renamed-recipient" || current.Recipients[0].Code != recipientCode {
		t.Fatalf("current recipient identity: %#v %v", current, err)
	}
	if _, err := m.Get(ctx, 3, targeted.ID); !errors.Is(err, msg.ErrNotFound) {
		t.Fatal("non-recipient can read", err)
	}
	if err := m.Read(ctx, 3, targeted.ID); !errors.Is(err, msg.ErrNotFound) {
		t.Fatal("non-recipient can mutate", err)
	}
	if err := m.Delete(ctx, 3, targeted.ID); !errors.Is(err, msg.ErrNotFound) {
		t.Fatal("non-recipient can delete", err)
	}
	if _, err := m.Create(ctx, 1, msg.CreateInput{Title: "rollback", Content: "body", Type: "system", Scope: "targeted", RecipientIDs: []int64{2, 999999}}); !errors.Is(err, msg.ErrRecipient) {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_msg WHERE title='rollback'`).Scan(&n); err != nil || n != 0 {
		t.Fatal("partial delivery committed", n, err)
	}
	if err := m.ReadAll(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if status, err := m.Status(ctx, 2); err != nil || status.Count != 0 {
		t.Fatal(status, err)
	}
	if _, err := store.DB.Exec(ctx, `UPDATE t_user SET created_at=$1 WHERE id=4`, time.Now().Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Get(ctx, 4, broadcast.ID); !errors.Is(err, msg.ErrNotFound) {
		t.Fatal("late registration sees old broadcast", err)
	}
	if _, err := store.DB.Exec(ctx, `UPDATE t_msg SET published_at=FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint - 7200000, expired_at=FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint - 3600000 WHERE id=$1`, targeted.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Get(ctx, 2, targeted.ID); !errors.Is(err, msg.ErrNotFound) {
		t.Fatal("expired message visible", err)
	}
	if err := m.DeleteSent(ctx, broadcast.ID); err != nil {
		t.Fatal(err)
	}
	var withdrawnAt *int64
	if err := store.DB.QueryRow(ctx, `SELECT withdrawn_at FROM t_msg WHERE id=$1`, broadcast.ID).Scan(&withdrawnAt); err != nil || withdrawnAt == nil || *withdrawnAt <= 0 {
		t.Fatalf("soft withdraw did not persist withdrawn_at: %v %v", withdrawnAt, err)
	}
	if _, err := m.Get(ctx, 2, broadcast.ID); !errors.Is(err, msg.ErrNotFound) {
		t.Fatalf("withdrawn message still readable in inbox: %v", err)
	}
	if listed, err := m.List(ctx, 2, msg.ListInput{ID: &broadcast.ID}); err != nil || listed.Total != 0 {
		t.Fatalf("withdrawn message still listed in inbox: %#v %v", listed, err)
	}
	if err := m.Read(ctx, 2, broadcast.ID); !errors.Is(err, msg.ErrNotFound) {
		t.Fatalf("withdrawn message still mutable via Read: %v", err)
	}
	if err := m.Delete(ctx, 2, broadcast.ID); !errors.Is(err, msg.ErrNotFound) {
		t.Fatalf("withdrawn message still mutable via Delete: %v", err)
	}
	if _, err := m.GetSent(ctx, broadcast.ID); !errors.Is(err, msg.ErrNotFound) {
		t.Fatalf("withdrawn message still returned by GetSent: %v", err)
	}
	if listed, err := m.ListSent(ctx, msg.ListInput{ID: &broadcast.ID}); err != nil || listed.Total != 0 {
		t.Fatalf("withdrawn message still returned by ListSent: %#v %v", listed, err)
	}
	if err := m.DeleteSent(ctx, broadcast.ID); !errors.Is(err, msg.ErrNotFound) {
		t.Fatalf("repeat DeleteSent must return ErrNotFound: %v", err)
	}
}

func TestMessageHTTPPermissions(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	localizer := testLocalization(t, store)
	limits, _ := pagination.New(100, 100)
	messages := msg.New(store, limits)
	manager, err := authn.New("test", strings.Repeat("k", 64), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	authorizer := auth.New(store, manager, nil, nil, nil, nil, nil, localizer, nil, &auth.Verification{})
	cfg := &config.Config{}
	cfg.Auth.Authorization.Enabled = true
	cfg.Idempotency.TTL = time.Minute
	handler, err := server.NewRouter(cfg, manager, idempotency.NewMemoryStore(), authorizer, messages)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := manager.Issue(authn.Identity{Methods: authn.Methods{Primary: authn.Password}, UserID: 2, Username: "guest", Code: "12345678", CredentialVersion: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/msg/inbox", "", 200}, {"GET", "/msg/unread-count", "", 200},
		{"GET", "/msg/inbox/999", "", 404}, {"PATCH", "/msg/inbox/999", `{"read":true}`, 404},
		{"DELETE", "/msg/inbox/999", "", 404}, {"POST", "/msg/inbox/read-all", "", 200},
		{"POST", "/msg", `{}`, 403}, {"GET", "/msg/sent", "", 403},
		{"GET", "/msg/sent/1", "", 403}, {"DELETE", "/msg/sent/1", "", 403},
		{"GET", "/msg/recipient-option", "", 403},
	} {
		r := httptest.NewRequest(item.method, item.path, strings.NewReader(item.body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != item.status {
			t.Fatalf("%s %s: %d %s", item.method, item.path, w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/msg/inbox", nil))
	if w.Code != 401 {
		t.Fatalf("anonymous inbox: %d", w.Code)
	}
}

// Exercise the HTTP key and database transaction together, including concurrent
// retries, rollback, sender isolation, and a retry after the publication is withdrawn.
func TestMessageSendReplayPostgres(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	limits, _ := pagination.New(100, 100)
	messages := msg.New(store, limits)
	manager, err := authn.New("test", strings.Repeat("k", 64), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Idempotency.TTL = time.Hour
	handler, err := server.NewRouter(cfg, manager, idempotency.NewMemoryStore(), messages)
	if err != nil {
		t.Fatal(err)
	}
	token := func(id int64) string {
		value, _, err := manager.Issue(authn.Identity{Methods: authn.Methods{Primary: authn.Password}, UserID: id, Username: fmt.Sprint("sender", id), Code: "12345678", CredentialVersion: 1})
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	send := func(bearer, payload string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/msg", strings.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+bearer)
		req.Header.Set(server.IdempotencyHeader, "send-replay-test")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}
	messageID := func(response *httptest.ResponseRecorder) int64 {
		t.Helper()
		var item msg.Message
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &item) != nil || item.ID == 0 {
			t.Fatalf("expected publication, got %d %s", response.Code, response.Body.String())
		}
		return item.ID
	}

	first, other := token(1), token(2)
	const payload = `{"title":"Notice","content":"Body","type":"notice","scope":"targeted","recipient_ids":[3]}`
	if result := send(first, strings.Replace(payload, "[3]", "[999999]", 1)); result.Code != 400 {
		t.Fatalf("invalid delivery = %d", result.Code)
	}
	results := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { results <- send(first, payload) }()
	}
	original := messageID(<-results)
	if replay := messageID(<-results); replay != original {
		t.Fatalf("concurrent send returned IDs %d and %d", original, replay)
	}
	if status, err := messages.Status(t.Context(), 3); err != nil || status.Count != 1 {
		t.Fatalf("concurrent delivery status = %+v, err = %v", status, err)
	}
	if result := send(first, strings.Replace(payload, "Body", "Changed", 1)); result.Code != 409 {
		t.Fatalf("different payload reused a key: %d", result.Code)
	}
	if id := messageID(send(other, payload)); id == original {
		t.Fatal("senders shared a publication")
	}
	var createdAt int64
	if err := store.DB.QueryRow(t.Context(), `UPDATE t_msg SET updated_at = 1 WHERE id = $1 RETURNING created_at`, original).Scan(&createdAt); err != nil {
		t.Fatal(err)
	}
	if err := messages.DeleteSent(t.Context(), original); err != nil {
		t.Fatal(err)
	}
	var withdrawn bool
	if err := store.DB.QueryRow(t.Context(), `SELECT withdrawn_at IS NOT NULL AND created_at = $1 AND updated_at >= created_at
FROM t_msg WHERE sender_id = 1 AND request_key = 'send-replay-test'`, createdAt).Scan(&withdrawn); err != nil || !withdrawn {
		t.Fatalf("withdrawal did not timestamp the soft-withdrawn message: %v", err)
	}
	if result := send(first, payload); result.Code != 404 {
		t.Fatalf("withdrawn publication replay = %d", result.Code)
	}
	if result := send(first, strings.Replace(payload, "Body", "Changed", 1)); result.Code != 409 {
		t.Fatalf("withdrawn different payload reused a key: %d", result.Code)
	}
	if status, err := messages.Status(t.Context(), 3); err != nil || status.Count != 1 {
		t.Fatalf("remaining deliveries = %+v, err = %v", status, err)
	}
}

// Status must remain a compact, exact snapshot after every delivery/state change.
func TestMessageStatusLifecycle(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	limits, _ := pagination.New(100, 100)
	m := msg.New(store, limits)
	ctx := t.Context()
	if _, err := store.DB.Exec(ctx, `UPDATE t_user SET created_at=FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint - 86400000`); err != nil {
		t.Fatal(err)
	}
	check := func(userID, count int64, latest *int64) {
		t.Helper()
		value, err := m.Status(ctx, userID)
		if err != nil {
			t.Fatal(err)
		}
		if value.UserID != userID || value.Count != count || (latest == nil) != (value.LatestUnreadAt == nil) || (latest != nil && *latest != *value.LatestUnreadAt) {
			t.Fatalf("status for %d: %#v; want count=%d latest=%v", userID, value, count, latest)
		}
	}
	check(2, 0, nil)
	first, err := m.Create(ctx, 1, msg.CreateInput{Title: "broadcast", Content: "one", Type: "notice", Scope: "all"})
	if err != nil {
		t.Fatal(err)
	}
	check(2, 1, &first.PublishedAt)
	second, err := m.Create(ctx, 1, msg.CreateInput{Title: "targeted", Content: "two", Type: "system", Scope: "targeted", RecipientIDs: []int64{2}})
	if err != nil {
		t.Fatal(err)
	}
	check(2, 2, &second.PublishedAt)
	check(3, 1, &first.PublishedAt)
	if err := m.Read(ctx, 2, second.ID); err != nil {
		t.Fatal(err)
	}
	check(2, 1, &first.PublishedAt)
	if err := m.Delete(ctx, 2, first.ID); err != nil {
		t.Fatal(err)
	}
	check(2, 0, nil)
	if err := m.DeleteSent(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	check(3, 0, nil)
	expiry := time.Now().Add(300 * time.Millisecond).UnixMilli()
	expiring, err := m.Create(ctx, 1, msg.CreateInput{Title: "expires", Content: "three", Type: "notice", Scope: "all", ExpiredAt: &expiry})
	if err != nil {
		t.Fatal(err)
	}
	check(2, 1, &expiring.PublishedAt)
	// PostgreSQL owns expiry visibility; wait on its clock, as in the future-publication test.
	waitCtx, cancelWait := context.WithTimeout(ctx, 2*time.Second)
	_, err = store.DB.Exec(waitCtx, `SELECT pg_sleep(GREATEST(0, ($1::bigint - FLOOR(EXTRACT(EPOCH FROM clock_timestamp()) * 1000)::bigint) / 1000.0)+0.02)`, expiry)
	cancelWait()
	if err != nil {
		t.Fatal(err)
	}

	check(2, 0, nil)
	check(3, 0, nil)
	var late int64
	if err := store.DB.QueryRow(ctx, `INSERT INTO t_user(username,code) VALUES ('late','LATE0001') RETURNING id`).Scan(&late); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(ctx, `INSERT INTO t_user_security(user_id,password_hash) VALUES ($1,'test')`, late); err != nil {
		t.Fatal(err)
	}
	check(late, 0, nil)
}

// Concurrent writers must keep broadcast version anchor and targeted status rows
// consistent so lazy Status repair and targeted updates always match inbox truth.
func TestMessagePersistedStatusConcurrency(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	limits, _ := pagination.New(100, 100)
	m := msg.New(store, limits)
	ctx := t.Context()
	var wg sync.WaitGroup
	failures := make(chan error, 32)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			input := msg.CreateInput{Title: fmt.Sprint("concurrent-", i), Content: "body", Type: "notice", Scope: "all"}
			if i%2 == 0 {
				input.Scope = "targeted"
				input.RecipientIDs = []int64{2, 3}
			}
			value, err := m.Create(ctx, 1, input)
			if err != nil {
				failures <- err
				return
			}
			if i%3 == 0 {
				err = m.Read(ctx, 2, value.ID)
			} else if i%3 == 1 {
				err = m.Delete(ctx, 2, value.ID)
			} else {
				err = m.DeleteSent(ctx, value.ID)
			}
			if err != nil {
				failures <- err
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	assertStored := func(userID int64) {
		t.Helper()
		var stored, actual, userVer, anchorVer int64
		var same bool
		err := store.DB.QueryRow(ctx, `SELECT s.unread_count, COUNT(m.id), s.latest_unread_at IS NOT DISTINCT FROM MAX(m.published_at),
 s.broadcast_version, COALESCE((SELECT version FROM t_msg_broadcast_state WHERE id = 1), 0)
 FROM t_user_msg_status s JOIN t_user u ON u.id=s.user_id
 LEFT JOIN t_msg m ON m.withdrawn_at IS NULL
  AND (m.scope=1 AND m.published_at>=u.created_at OR (m.scope=2 AND EXISTS(SELECT 1 FROM t_msg_recipient d WHERE d.msg_id=m.id AND d.user_id=u.id)))
  AND NOT EXISTS(SELECT 1 FROM t_msg_recipient r WHERE r.msg_id=m.id AND r.user_id=u.id AND (r.read_at IS NOT NULL OR r.deleted_at IS NOT NULL))
 WHERE s.user_id=$1 GROUP BY s.unread_count,s.latest_unread_at,s.broadcast_version`, userID).Scan(&stored, &actual, &same, &userVer, &anchorVer)
		if err != nil || stored != actual || !same || userVer != anchorVer {
			t.Fatalf("persisted user %d: stored=%d actual=%d latest=%t ver=%d/%d error=%v", userID, stored, actual, same, userVer, anchorVer, err)
		}
	}
	for _, userID := range []int64{2, 3} {
		if _, err := m.Status(ctx, userID); err != nil {
			t.Fatal(err)
		}
		assertStored(userID)
	}
	// A partially delivered invalid recipient set must roll back counters too.
	if _, err := m.Create(ctx, 1, msg.CreateInput{Title: "rollback", Content: "body", Type: "notice", Scope: "targeted", RecipientIDs: []int64{2, 999999}}); !errors.Is(err, msg.ErrRecipient) {
		t.Fatal(err)
	}
	assertStored(2)
	if err := m.ReadAll(ctx, 2); err != nil {
		t.Fatal(err)
	}
	assertStored(2)
}

func TestMessageStatusExpiryWorkerAndBackfill(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	limits, _ := pagination.New(100, 100)
	m := msg.New(store, limits)
	ctx := t.Context()
	first, err := m.Create(ctx, 1, msg.CreateInput{Title: "lasting", Content: "body", Type: "notice", Scope: "all"})
	if err != nil {
		t.Fatal(err)
	}
	expiry := time.Now().Add(200 * time.Millisecond).UnixMilli()
	if _, err := m.Create(ctx, 1, msg.CreateInput{Title: "expires", Content: "body", Type: "system", Scope: "all", ExpiredAt: &expiry}); err != nil {
		t.Fatal(err)
	}
	// Active user 2 observes the broadcast (scheduling next_refresh_at = expiry), while
	// inactive user 3 stays untouched so ExpireStatus must not rewrite dormant rows.
	if st2, err := m.Status(ctx, 2); err != nil || st2.Count != 2 {
		t.Fatalf("active user 2 before expiry: %#v %v", st2, err)
	}
	if _, err := store.DB.Exec(ctx, `UPDATE t_user_msg_status SET updated_at = 1000 WHERE user_id = 3`); err != nil {
		t.Fatal(err)
	}
	// PostgreSQL owns expiry visibility; wait on its clock, as in the future-publication test.
	waitCtx, cancelWait := context.WithTimeout(ctx, 2*time.Second)
	_, err = store.DB.Exec(waitCtx, `SELECT pg_sleep(GREATEST(0, ($1::bigint - FLOOR(EXTRACT(EPOCH FROM clock_timestamp()) * 1000)::bigint) / 1000.0)+0.02)`, expiry)
	cancelWait()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.ExpireStatus(ctx); err != nil {
		t.Fatal(err)
	}
	var count int64
	var latest int64
	if err := store.DB.QueryRow(ctx, `SELECT unread_count,latest_unread_at FROM t_user_msg_status WHERE user_id=2`).Scan(&count, &latest); err != nil || count != 1 || latest != first.PublishedAt {
		t.Fatal(count, latest, err)
	}
	var dormantUpdated int64
	if err := store.DB.QueryRow(ctx, `SELECT updated_at FROM t_user_msg_status WHERE user_id=3`).Scan(&dormantUpdated); err != nil || dormantUpdated != 1000 {
		t.Fatalf("ExpireStatus unexpectedly rewrote dormant user 3: updated_at=%d err=%v", dormantUpdated, err)
	}
	if st3, err := m.Status(ctx, 3); err != nil || st3.Count != 1 {
		t.Fatalf("dormant user 3 lazy status repair: %#v %v", st3, err)
	}
	if err := m.Delete(ctx, 3, first.ID); err != nil {
		t.Fatal(err)
	}
	// Rebuild derived rows from source messages after a lost statistics table entry.
	if _, err := store.DB.Exec(ctx, `DELETE FROM t_user_msg_status`); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{2, 3} {
		if _, err := m.Status(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	for userID, want := range map[int64]int64{2: 1, 3: 0} {
		if err := store.DB.QueryRow(ctx, `SELECT unread_count FROM t_user_msg_status WHERE user_id=$1`, userID).Scan(&count); err != nil || count != want {
			t.Fatal(userID, count, err)
		}
	}
	if _, err := store.DB.Exec(ctx, `DELETE FROM t_user WHERE id=2`); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_user_msg_status WHERE user_id=2`).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}

func TestMessageCreateChecksExpiryAfterLock(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	limits, _ := pagination.New(100, 100)
	m := msg.New(store, limits)
	ctx := t.Context()
	tx, err := store.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, `SELECT version FROM t_msg_broadcast_state WHERE id = 1 FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	var expiry int64
	if err := tx.QueryRow(ctx, `SELECT (EXTRACT(EPOCH FROM clock_timestamp())*1000)::bigint+200`).Scan(&expiry); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := m.Create(ctx, 1, msg.CreateInput{Title: "expires while waiting", Content: "body", Type: "notice", Scope: "all", ExpiredAt: &expiry})
		done <- err
	}()
	if _, err := tx.Exec(ctx, `SELECT pg_sleep(0.3)`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, msg.ErrInvalid) {
		t.Fatalf("expired send accepted: %v", err)
	}
	var count int64
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_msg`).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}

func TestMessageAndRegistrationShareDatabaseClock(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	localizer := testLocalization(t, store)
	ctx := t.Context()
	// Require the statement's exact timestamp, so passing an application timestamp
	// fails even when the database and application clocks are almost synchronized.
	_, err := store.DB.Exec(ctx, `CREATE FUNCTION require_statement_time() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN
  IF NEW.created_at IS DISTINCT FROM FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint
   OR NEW.updated_at IS DISTINCT FROM FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint THEN
   RAISE EXCEPTION 'creation must use the database clock';
  END IF;
  RETURN NEW;
 END $$;
 CREATE TRIGGER user_clock BEFORE INSERT ON t_user FOR EACH ROW EXECUTE FUNCTION require_statement_time();
 CREATE TRIGGER message_clock BEFORE INSERT ON t_msg FOR EACH ROW EXECUTE FUNCTION require_statement_time();`)
	if err != nil {
		t.Fatal(err)
	}
	limits, _ := pagination.New(100, 100)
	messages := msg.New(store, limits)
	if _, err := messages.Create(ctx, 1, msg.CreateInput{Title: "before registration", Content: "body", Type: "notice", Scope: "all"}); err != nil {
		t.Fatal(err)
	}
	actions := action.New(store, limits, localizer)
	authentication := auth.New(store, nil, nil, nil, nil, nil, nil, localizer, actions, &auth.Verification{})
	if err := authentication.Register(ctx, auth.RegisterInput{Username: "clock-registered", Password: "secret123"}); err != nil {
		t.Fatal(err)
	}
	var registeredID int64
	if err := store.DB.QueryRow(ctx, `SELECT id FROM t_user WHERE username='clock-registered'`).Scan(&registeredID); err != nil {
		t.Fatal(err)
	}
	roles := role.New(store, limits, actions)
	users := user.New(store, limits, nil, nil, actions, roles)
	created, err := users.Create(ctx, user.CreateUserInput{Username: "clock-created", Password: "secret123"})
	if err != nil {
		t.Fatal(err)
	}
	message, err := messages.Create(ctx, 1, msg.CreateInput{Title: "after registration", Content: "body", Type: "notice", Scope: "all"})
	if err != nil {
		t.Fatal(err)
	}
	for _, userID := range []int64{registeredID, created.ID} {
		status, err := messages.Status(ctx, userID)
		if err != nil || status.Count != 1 || status.LatestUnreadAt == nil || *status.LatestUnreadAt != message.PublishedAt {
			t.Fatalf("registration cutoff: %#v %v", status, err)
		}
	}
}

func TestInboxIDFilterIsolation(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	ctx := t.Context()
	limits, _ := pagination.New(100, 100)
	m := msg.New(store, limits)
	message, err := m.Create(ctx, 1, msg.CreateInput{Title: "same title", Content: "target", Type: "notice", Scope: "targeted", RecipientIDs: []int64{2}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, 1, msg.CreateInput{Title: "same title", Content: "other", Type: "notice", Scope: "targeted", RecipientIDs: []int64{2}}); err != nil {
		t.Fatal(err)
	}
	for _, userID := range []int64{2, 3} {
		value, err := m.List(ctx, userID, msg.ListInput{ID: &message.ID})
		if err != nil {
			t.Fatal(err)
		}
		if userID == 2 {
			if value.Total != 1 || len(value.Items) != 1 || value.Items[0].ID != message.ID {
				t.Fatalf("%+v", value)
			}
		} else if value.Total != 0 || len(value.Items) != 0 {
			t.Fatal("ID filter exposed another inbox")
		}
	}
	value, err := m.List(ctx, 2, msg.ListInput{ID: &message.ID, Query: "missing"})
	if err != nil || value.Total != 0 {
		t.Fatalf("combined filter: %+v %v", value, err)
	}
	if err := m.Delete(ctx, 2, message.ID); err != nil {
		t.Fatal(err)
	}
	var deletedUpdatedAt int64
	if err := store.DB.QueryRow(ctx, `SELECT updated_at FROM t_msg_recipient WHERE msg_id = $1 AND user_id = 2`, message.ID).Scan(&deletedUpdatedAt); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	if err := m.Delete(ctx, 2, message.ID); err != nil {
		t.Fatalf("idempotent re-delete failed: %v", err)
	}
	var afterUpdatedAt int64
	if err := store.DB.QueryRow(ctx, `SELECT updated_at FROM t_msg_recipient WHERE msg_id = $1 AND user_id = 2`, message.ID).Scan(&afterUpdatedAt); err != nil {
		t.Fatal(err)
	}
	if afterUpdatedAt != deletedUpdatedAt {
		t.Fatalf("idempotent re-delete modified updated_at: before=%d after=%d", deletedUpdatedAt, afterUpdatedAt)
	}
	value, err = m.List(ctx, 2, msg.ListInput{ID: &message.ID})
	if err != nil || value.Total != 0 {
		t.Fatalf("deleted message returned: %+v %v", value, err)
	}
}

func TestMessageBroadcastVersionAnchorAndSoftWithdraw(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	ctx := t.Context()
	limits, _ := pagination.New(100, 100)
	m := msg.New(store, limits)
	if _, err := store.DB.Exec(ctx, `UPDATE t_user SET created_at = FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint - 86400000`); err != nil {
		t.Fatal(err)
	}

	// Capture user 2 and 3's initial status timestamps and broadcast_version.
	var v0, u2UpdatedBefore, u3UpdatedBefore int64
	if err := store.DB.QueryRow(ctx, `SELECT version FROM t_msg_broadcast_state WHERE id = 1`).Scan(&v0); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(ctx, `UPDATE t_user_msg_status SET updated_at = 1000 WHERE user_id IN (2, 3)`); err != nil {
		t.Fatal(err)
	}
	u2UpdatedBefore, u3UpdatedBefore = 1000, 1000

	// Broadcast Create must bump t_msg_broadcast_state.version O(1) without rewriting t_user_msg_status.
	bc, err := m.Create(ctx, 1, msg.CreateInput{Title: "anchor-bc", Content: "body", Type: "notice", Scope: "all"})
	if err != nil {
		t.Fatal(err)
	}
	var v1, u2UpdatedAfter, u2VerAfter int64
	if err := store.DB.QueryRow(ctx, `SELECT version FROM t_msg_broadcast_state WHERE id = 1`).Scan(&v1); err != nil || v1 != v0+1 {
		t.Fatalf("broadcast version did not advance: v0=%d v1=%d err=%v", v0, v1, err)
	}
	if err := store.DB.QueryRow(ctx, `SELECT updated_at, broadcast_version FROM t_user_msg_status WHERE user_id = 2`).Scan(&u2UpdatedAfter, &u2VerAfter); err != nil || u2UpdatedAfter != u2UpdatedBefore || u2VerAfter != v0 {
		t.Fatalf("broadcast fanout unexpectedly wrote user 2 status: updated=%d ver=%d err=%v", u2UpdatedAfter, u2VerAfter, err)
	}

	// Lazy Status read refreshes only user 2 and syncs broadcast_version = v1.
	st2, err := m.Status(ctx, 2)
	if err != nil || st2.Count != 1 {
		t.Fatalf("user 2 lazy status: %#v %v", st2, err)
	}
	if err := store.DB.QueryRow(ctx, `SELECT broadcast_version FROM t_user_msg_status WHERE user_id = 2`).Scan(&u2VerAfter); err != nil || u2VerAfter != v1 {
		t.Fatalf("user 2 broadcast_version = %d want %d err=%v", u2VerAfter, v1, err)
	}
	var u3UpdatedAfter int64
	if err := store.DB.QueryRow(ctx, `SELECT updated_at FROM t_user_msg_status WHERE user_id = 3`).Scan(&u3UpdatedAfter); err != nil || u3UpdatedAfter != u3UpdatedBefore {
		t.Fatalf("user 3 status unexpectedly touched: %d %v", u3UpdatedAfter, err)
	}

	// Targeted send + targeted soft-withdraw must NOT bump broadcast_version, must purge
	// t_msg_recipient rows (no zombie entries in idx_msg_recipient_unread), and must update only affected user 2.
	targeted, err := m.Create(ctx, 1, msg.CreateInput{Title: "anchor-targeted", Content: "body", Type: "system", Scope: "targeted", RecipientIDs: []int64{2}})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteSent(ctx, targeted.ID); err != nil {
		t.Fatal(err)
	}
	var remainingRecipients int64
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_msg_recipient WHERE msg_id = $1`, targeted.ID).Scan(&remainingRecipients); err != nil || remainingRecipients != 0 {
		t.Fatalf("targeted withdraw left %d zombie t_msg_recipient rows: %v", remainingRecipients, err)
	}
	var vAfterTargeted int64
	if err := store.DB.QueryRow(ctx, `SELECT version FROM t_msg_broadcast_state WHERE id = 1`).Scan(&vAfterTargeted); err != nil || vAfterTargeted != v1 {
		t.Fatalf("targeted withdraw bumped broadcast version: %d want %d err=%v", vAfterTargeted, v1, err)
	}
	if err := store.DB.QueryRow(ctx, `SELECT updated_at FROM t_user_msg_status WHERE user_id = 3`).Scan(&u3UpdatedAfter); err != nil || u3UpdatedAfter != u3UpdatedBefore {
		t.Fatalf("targeted withdraw touched unrelated user 3: %d %v", u3UpdatedAfter, err)
	}
	if st2, err = m.Status(ctx, 2); err != nil || st2.Count != 1 {
		t.Fatalf("user 2 status after targeted withdraw: %#v %v", st2, err)
	}

	// Mark the broadcast read by user 2 so a sparse t_msg_recipient row exists, then verify
	// broadcast soft-withdraw purges it, bumps anchor to v1+1, and hides from SentSummary/inbox.
	if err := m.Read(ctx, 2, bc.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteSent(ctx, bc.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRow(ctx, `SELECT COUNT(*) FROM t_msg_recipient WHERE msg_id = $1`, bc.ID).Scan(&remainingRecipients); err != nil || remainingRecipients != 0 {
		t.Fatalf("broadcast withdraw left %d zombie t_msg_recipient rows: %v", remainingRecipients, err)
	}
	var v2 int64
	if err := store.DB.QueryRow(ctx, `SELECT version FROM t_msg_broadcast_state WHERE id = 1`).Scan(&v2); err != nil || v2 != v1+1 {
		t.Fatalf("broadcast withdraw version = %d want %d err=%v", v2, v1+1, err)
	}
	summary, err := m.SentSummary(ctx)
	if err != nil || summary.Total != 0 {
		t.Fatalf("withdrawn messages leaked into SentSummary: %#v %v", summary, err)
	}
	if st2, err = m.Status(ctx, 2); err != nil || st2.Count != 0 || st2.LatestUnreadAt != nil {
		t.Fatalf("user 2 status after broadcast withdraw: %#v %v", st2, err)
	}
	if st3, err := m.Status(ctx, 3); err != nil || st3.Count != 0 || st3.LatestUnreadAt != nil {
		t.Fatalf("user 3 status after broadcast withdraw: %#v %v", st3, err)
	}
}

func TestMessageUnreadIndexPlanAndSkipLockedExpire(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	ctx := t.Context()
	limits, _ := pagination.New(100, 100)
	m := msg.New(store, limits)

	// Verify unread inbox queries push read_at/deleted_at onto branch 2 and use idx_msg_recipient_unread.
	tx, err := store.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SET LOCAL enable_seqscan = off`); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatal(err)
	}
	rows, err := tx.Query(ctx, `EXPLAIN SELECT m.id FROM (
 SELECT b.id, b.published_at, b.expired_at, r.read_at, r.deleted_at
 FROM t_msg b
 JOIN t_user u ON u.id = $1
 LEFT JOIN t_msg_recipient r ON r.msg_id = b.id AND r.user_id = $1
 WHERE b.scope = 1 AND b.withdrawn_at IS NULL AND b.published_at >= u.created_at
 UNION ALL
 SELECT target.id, target.published_at, target.expired_at, delivery.read_at, delivery.deleted_at
 FROM t_msg_recipient delivery
 JOIN t_msg target ON target.id = delivery.msg_id
 WHERE delivery.user_id = $1 AND target.scope = 2 AND target.withdrawn_at IS NULL
) m
WHERE m.published_at <= (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint)
  AND (m.expired_at IS NULL OR m.expired_at > (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint))
  AND m.deleted_at IS NULL AND m.read_at IS NULL`, int64(2))
	if err != nil {
		_ = tx.Rollback(ctx)
		t.Fatal(err)
	}
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			rows.Close()
			_ = tx.Rollback(ctx)
			t.Fatal(err)
		}
		plan.WriteString(line)
		plan.WriteByte('\n')
	}
	rows.Close()
	_ = tx.Rollback(ctx)
	if !strings.Contains(plan.String(), "idx_msg_recipient_unread") {
		t.Fatalf("expected unread inbox plan to use idx_msg_recipient_unread:\n%s", plan.String())
	}

	// Verify direct FOR UPDATE SKIP LOCKED in ExpireStatus skips locked due rows and still processes unlocked due rows.
	expiry := time.Now().Add(150 * time.Millisecond).UnixMilli()
	if _, err := m.Create(ctx, 1, msg.CreateInput{Title: "targeted-exp", Content: "body", Type: "system", Scope: "targeted", RecipientIDs: []int64{2, 3}, ExpiredAt: &expiry}); err != nil {
		t.Fatal(err)
	}
	waitCtx, cancelWait := context.WithTimeout(ctx, 2*time.Second)
	_, err = store.DB.Exec(waitCtx, `SELECT pg_sleep(GREATEST(0, ($1::bigint - FLOOR(EXTRACT(EPOCH FROM clock_timestamp()) * 1000)::bigint) / 1000.0)+0.02)`, expiry)
	cancelWait()
	if err != nil {
		t.Fatal(err)
	}
	holdTx, err := store.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holdTx.Rollback(context.Background()) }()
	var lockedUser int64
	if err := holdTx.QueryRow(ctx, `SELECT user_id FROM t_user_msg_status WHERE user_id = 2 FOR UPDATE`).Scan(&lockedUser); err != nil {
		t.Fatal(err)
	}
	// While user 2 is locked by another worker/tx, ExpireStatus must immediately skip user 2 and refresh user 3.
	if err := m.ExpireStatus(ctx); err != nil {
		t.Fatal(err)
	}
	var u3Count int64
	var u3Refresh *int64
	if err := store.DB.QueryRow(ctx, `SELECT unread_count, next_refresh_at FROM t_user_msg_status WHERE user_id = 3`).Scan(&u3Count, &u3Refresh); err != nil || u3Count != 0 || u3Refresh != nil {
		t.Fatalf("unlocked due user 3 was not refreshed while user 2 was locked: count=%d next_refresh=%v err=%v", u3Count, u3Refresh, err)
	}
	if err := holdTx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := m.ExpireStatus(ctx); err != nil {
		t.Fatal(err)
	}
	var u2Count int64
	var u2Refresh *int64
	if err := store.DB.QueryRow(ctx, `SELECT unread_count, next_refresh_at FROM t_user_msg_status WHERE user_id = 2`).Scan(&u2Count, &u2Refresh); err != nil || u2Count != 0 || u2Refresh != nil {
		t.Fatalf("user 2 was not refreshed after lock release: count=%d next_refresh=%v err=%v", u2Count, u2Refresh, err)
	}
}
