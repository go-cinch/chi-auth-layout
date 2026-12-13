package tests

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/modules/action"
	"{{ .Computed.module_name_final }}/internal/modules/auth"
	"{{ .Computed.module_name_final }}/internal/modules/mailtemplate"
	"{{ .Computed.module_name_final }}/internal/modules/msg"
	"{{ .Computed.module_name_final }}/internal/modules/role"
	"{{ .Computed.module_name_final }}/internal/modules/user"
)

func assertNoDeadlock(t *testing.T, op string, err error) {
	t.Helper()
	if err == nil {
		return
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "40P01" {
		t.Fatalf("%s hit PostgreSQL deadlock 40P01: %v", op, err)
	}
	t.Fatalf("%s failed unexpectedly: %v", op, err)
}

func TestUserDeleteConcurrentWithMsgCleanupHistoryNoDeadlock(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	ctx := t.Context()
	limits, err := pagination.New(100, 100)
	if err != nil {
		t.Fatal(err)
	}
	catalog := testLocalization(t, store)
	actions := action.New(store, limits, catalog)
	users := user.New(store, limits, nil, nil, actions, role.New(store, limits, actions))
	msgs := msg.New(store, limits)
	msgs.SetRetention(1, 1)

	now, err := store.NowMS(ctx)
	if err != nil {
		t.Fatal(err)
	}
	veryOld := now - (10 * 24 * time.Hour).Milliseconds()
	expiredAt := now - (3 * 24 * time.Hour).Milliseconds()

	// Part 1: verify CleanupHistory skips locked t_msg_recipient rows without blocking
	// and does not delete the parent t_msg while a locked receipt remains.
	lockedUser, err := users.Create(ctx, user.CreateUserInput{Username: "cleanup_skip_user", Password: "password123"})
	if err != nil {
		t.Fatal(err)
	}
	var skipMsgID int64
	if err := store.DB.QueryRow(ctx, `INSERT INTO t_msg(created_at,updated_at,sender_id,published_at,expired_at,withdrawn_at,type,scope,title,content)
		VALUES($1,$1,$2,$1,$3,NULL,1,2,'skip-locked','body') RETURNING id`, veryOld, lockedUser.ID, expiredAt).Scan(&skipMsgID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(ctx, `INSERT INTO t_msg_recipient(msg_id,user_id) VALUES($1,$2)`, skipMsgID, lockedUser.ID); err != nil {
		t.Fatal(err)
	}
	holderTx, err := store.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := holderTx.Exec(ctx, `SELECT 1 FROM t_msg_recipient WHERE msg_id=$1 AND user_id=$2 FOR UPDATE`, skipMsgID, lockedUser.ID); err != nil {
		_ = holderTx.Rollback(ctx)
		t.Fatal(err)
	}
	cleanupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := msgs.CleanupHistory(cleanupCtx); err != nil {
		_ = holderTx.Rollback(ctx)
		t.Fatalf("CleanupHistory blocked or failed while recipient locked: %v", err)
	}
	_ = holderTx.Rollback(ctx)
	var parentCount int
	if err := store.DB.QueryRow(ctx, `SELECT count(*) FROM t_msg WHERE id=$1`, skipMsgID).Scan(&parentCount); err != nil || parentCount != 1 {
		t.Fatalf("parent t_msg was deleted despite locked recipient: count=%d err=%v", parentCount, err)
	}
	if err := msgs.CleanupHistory(ctx); err != nil {
		t.Fatalf("CleanupHistory after unlock: %v", err)
	}
	if err := store.DB.QueryRow(ctx, `SELECT count(*) FROM t_msg WHERE id=$1`, skipMsgID).Scan(&parentCount); err != nil || parentCount != 0 {
		t.Fatalf("parent t_msg remained after unlock cleanup: count=%d err=%v", parentCount, err)
	}

	// Part 2: concurrent user.Delete vs msg.CleanupHistory with inverted physical heap order
	// on t_msg_recipient and t_msg across multiple rounds.
	for round := range 8 {
		u, err := users.Create(ctx, user.CreateUserInput{Username: fmt.Sprintf("cleanup_race_%d", round), Password: "password123"})
		if err != nil {
			t.Fatal(err)
		}
		msgIDs := make([]int64, 0, 12)
		for i := range 12 {
			var id int64
			if err := store.DB.QueryRow(ctx, `INSERT INTO t_msg(created_at,updated_at,sender_id,published_at,expired_at,withdrawn_at,type,scope,title,content)
				VALUES($1,$1,$2,$1,$3,NULL,1,2,$4,'body') RETURNING id`, veryOld, u.ID, expiredAt, fmt.Sprintf("expired-%d-%d", round, i)).Scan(&id); err != nil {
				t.Fatal(err)
			}
			msgIDs = append(msgIDs, id)
			if _, err := store.DB.Exec(ctx, `INSERT INTO t_msg_recipient(msg_id,user_id) VALUES($1,$2)`, id, u.ID); err != nil {
				t.Fatal(err)
			}
		}
		// Update earlier rows to move their tuple versions later in the heap (invert physical ctid order).
		for i := range 6 {
			if _, err := store.DB.Exec(ctx, `UPDATE t_msg_recipient SET read_at=$1, updated_at=$1 WHERE msg_id=$2 AND user_id=$3`, now, msgIDs[i], u.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := store.DB.Exec(ctx, `UPDATE t_msg SET updated_at=$1 WHERE id=$2`, now, msgIDs[i]); err != nil {
				t.Fatal(err)
			}
		}

		start := make(chan struct{})
		var wg sync.WaitGroup
		var delErr, cleanErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			delErr = users.Delete(ctx, u.ID)
		}()
		go func() {
			defer wg.Done()
			<-start
			cleanErr = msgs.CleanupHistory(ctx)
		}()
		close(start)
		wg.Wait()

		assertNoDeadlock(t, fmt.Sprintf("round %d user.Delete", round), delErr)
		assertNoDeadlock(t, fmt.Sprintf("round %d msg.CleanupHistory", round), cleanErr)
	}
}

func TestBatchUserDeleteConcurrentWithBroadcastDeleteSentNoDeadlock(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	ctx := t.Context()
	limits, err := pagination.New(100, 100)
	if err != nil {
		t.Fatal(err)
	}
	catalog := testLocalization(t, store)
	actions := action.New(store, limits, catalog)
	users := user.New(store, limits, nil, nil, actions, role.New(store, limits, actions))
	msgs := msg.New(store, limits)

	for round := range 8 {
		userIDs := make([]int64, 0, 6)
		for i := range 6 {
			u, err := users.Create(ctx, user.CreateUserInput{Username: fmt.Sprintf("bc_race_%d_%d", round, i), Password: "password123"})
			if err != nil {
				t.Fatal(err)
			}
			userIDs = append(userIDs, u.ID)
		}
		// Update the lower-ID users so physical heap order in t_user diverges from ascending id order.
		for i := range 3 {
			if _, err := store.DB.Exec(ctx, `UPDATE t_user SET metadata = jsonb_set(metadata, '{round}', to_jsonb($1::int)) WHERE id=$2`, round, userIDs[i]); err != nil {
				t.Fatal(err)
			}
		}
		bc, err := msgs.Create(ctx, 1, msg.CreateInput{Title: fmt.Sprintf("bc-%d", round), Content: "body", Type: "system", Scope: "all"})
		if err != nil {
			t.Fatal(err)
		}
		for _, uid := range userIDs {
			if err := msgs.Read(ctx, uid, bc.ID); err != nil {
				t.Fatal(err)
			}
		}

		start := make(chan struct{})
		var wg sync.WaitGroup
		var delErr, withdrawErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			delErr = users.Delete(ctx, userIDs...)
		}()
		go func() {
			defer wg.Done()
			<-start
			withdrawErr = msgs.DeleteSent(ctx, bc.ID)
		}()
		close(start)
		wg.Wait()

		assertNoDeadlock(t, fmt.Sprintf("round %d batch user.Delete", round), delErr)
		assertNoDeadlock(t, fmt.Sprintf("round %d broadcast msg.DeleteSent", round), withdrawErr)

		var remaining int
		if err := store.DB.QueryRow(ctx, `SELECT count(*) FROM t_msg_recipient WHERE msg_id=$1`, bc.ID).Scan(&remaining); err != nil || remaining != 0 {
			t.Fatalf("round %d left %d t_msg_recipient rows: %v", round, remaining, err)
		}
	}
}

func TestUserDeleteConcurrentWithMailTemplateDeleteNoDeadlock(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	ctx := t.Context()
	limits, err := pagination.New(100, 100)
	if err != nil {
		t.Fatal(err)
	}
	catalog := testLocalization(t, store)
	actions := action.New(store, limits, catalog)
	users := user.New(store, limits, nil, nil, actions, role.New(store, limits, actions))
	templates := mailtemplate.New(store, limits)
	manager, err := authn.New("test", strings.Repeat("a", 32), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	authCtxFor := func(u *user.User) context.Context {
		t.Helper()
		token, _, err := manager.Issue(authn.Identity{
			UserID:            u.ID,
			Username:          u.Username,
			Code:              u.Code,
			CredentialVersion: 1,
			Methods:           authn.Methods{Primary: authn.Password},
		})
		if err != nil {
			t.Fatal(err)
		}
		authed, err := manager.AuthenticateBearer(ctx, "Bearer "+token)
		if err != nil {
			t.Fatal(err)
		}
		return authed
	}

	content := mailtemplate.Content{
		"zh-CN": {Subject: "通知", HTML: "<p>\x7b\x7bcode\x7d\x7d</p>", Text: "通知", PreviewValues: map[string]string{"code": "123456"}},
		"en-US": {Subject: "Notice", HTML: "<p>\x7b\x7bcode\x7d\x7d</p>", Text: "Notice"},
	}

	for round := range 8 {
		u1, err := users.Create(ctx, user.CreateUserInput{Username: fmt.Sprintf("tpl_pub1_%d", round), Password: "password123"})
		if err != nil {
			t.Fatal(err)
		}
		u2, err := users.Create(ctx, user.CreateUserInput{Username: fmt.Sprintf("tpl_pub2_%d", round), Password: "password123"})
		if err != nil {
			t.Fatal(err)
		}
		// Invert heap order of u1 relative to u2.
		if _, err := store.DB.Exec(ctx, `UPDATE t_user SET metadata = jsonb_set(metadata, '{round}', to_jsonb($1::int)) WHERE id=$2`, round, u1.ID); err != nil {
			t.Fatal(err)
		}
		rec, err := templates.Create(ctx, mailtemplate.CreateInput{
			TemplateID: fmt.Sprintf("lock.race.%d", round),
			Names:      mailtemplate.Names{"zh-CN": "并发模板", "en-US": "Concurrent Template"},
			Category:   "notification",
			Content:    content,
		})
		if err != nil {
			t.Fatal(err)
		}
		pub1, err := templates.Publish(authCtxFor(u1), rec.ID, mailtemplate.PublishInput{Revision: rec.Revision})
		if err != nil {
			t.Fatal(err)
		}
		editedNames := mailtemplate.Names{"zh-CN": "并发模板2", "en-US": "Concurrent Template 2"}
		draft2, err := templates.Update(ctx, rec.ID, mailtemplate.UpdateInput{Revision: pub1.Revision, Names: &editedNames})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := templates.Publish(authCtxFor(u2), rec.ID, mailtemplate.PublishInput{Revision: draft2.Revision}); err != nil {
			t.Fatal(err)
		}

		start := make(chan struct{})
		var wg sync.WaitGroup
		var userDelErr, tplDelErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			userDelErr = users.Delete(ctx, u1.ID, u2.ID)
		}()
		go func() {
			defer wg.Done()
			<-start
			tplDelErr = templates.Delete(ctx, rec.ID)
		}()
		close(start)
		wg.Wait()

		assertNoDeadlock(t, fmt.Sprintf("round %d user.Delete", round), userDelErr)
		assertNoDeadlock(t, fmt.Sprintf("round %d mailtemplate.Delete", round), tplDelErr)
	}
}

func TestEmailCodeSendConcurrentSameUserNoDeadlock(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	ctx := t.Context()
	limits, err := pagination.New(100, 100)
	if err != nil {
		t.Fatal(err)
	}
	catalog := testLocalization(t, store)
	actions := action.New(store, limits, catalog)
	users := user.New(store, limits, nil, nil, actions, role.New(store, limits, actions))
	u, err := users.Create(ctx, user.CreateUserInput{Username: "email_send_race", Password: "password123"})
	if err != nil {
		t.Fatal(err)
	}
	now, err := store.NowMS(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(ctx, `UPDATE t_user SET email='origin@example.test', email_verified_at=$1 WHERE id=$2`, now, u.ID); err != nil {
		t.Fatal(err)
	}
	codes, err := auth.NewEmailCodes(store, noopReadySender{}, auth.EmailConfig{
		CodeTTL:        5 * time.Minute,
		ResendInterval: time.Second,
		SendLimit:      3,
		MaxAttempts:    3,
	}, strings.Repeat("k", 64))
	if err != nil {
		t.Fatal(err)
	}

	for round := range 6 {
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make([]error, 3)
		for i := range 3 {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				browserUUID := fmt.Sprintf("00000000-0000-4000-8000-%04d%08d", round, idx+1)
				ip := fmt.Sprintf("10.0.%d.%d", round, idx+1)
				recipient := fmt.Sprintf("next-%d-%d@example.test", round, idx)
				_, errs[idx] = codes.Send(ctx, browserUUID, ip, "email_change", recipient, recipient, u.ID, 1)
			}(i)
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			assertNoDeadlock(t, fmt.Sprintf("round %d worker %d EmailCodes.Send", round, i), err)
		}
		// Because per-user Send serializes on t_user FOR NO KEY UPDATE, exactly one unconsumed
		// email_change challenge must remain for this user after the concurrent burst.
		var activeCount int
		if err := store.DB.QueryRow(ctx, `SELECT count(*) FROM t_auth_email_challenge WHERE user_id=$1 AND purpose=3 AND NOT consumed`, u.ID).Scan(&activeCount); err != nil || activeCount != 1 {
			t.Fatalf("round %d active email_change challenges = %d want 1 (err=%v)", round, activeCount, err)
		}
	}
}

type noopReadySender struct{}

func (noopReadySender) Ready() bool { return true }

func (noopReadySender) SendHTML(context.Context, string, string, string, string) error { return nil }
