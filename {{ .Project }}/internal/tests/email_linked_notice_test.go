package tests

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/modules/auth"
)

func TestEmailLinkedNoticeQueuePostgres(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	ctx := t.Context()
	key := strings.Repeat("k", 64)
	sink := &emailSink{}
	codes, err := newTemplateEmailCodes(store, sink, auth.EmailConfig{
		CodeTTL: time.Minute, ResendInterval: time.Second, SendLimit: 1, MaxAttempts: 3,
	}, key)
	if err != nil {
		t.Fatal(err)
	}
	memory := auth.NewMemorySessionStore()
	t.Cleanup(func() { _ = memory.Close() })
	sessions, err := auth.NewSessions(memory, auth.SessionConfig{
		Issuer: "test", Key: key, SessionLifetime: time.Hour, RememberLifetime: 24 * time.Hour, RetryWindow: time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	manager, err := authn.New("test", key, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	module := auth.New(store, manager, nil, sessions, nil, nil, nil, nil, nil, &auth.Verification{})
	module.SetEmailCodes(codes)

	if _, err := store.DB.Exec(ctx, `UPDATE t_user_security SET login_count = 1 WHERE user_id = 1`); err != nil {
		t.Fatal(err)
	}
	var userCode string
	if err := store.DB.QueryRow(ctx, `SELECT code FROM t_user WHERE id = 1`).Scan(&userCode); err != nil {
		t.Fatal(err)
	}
	const browserUUID = "c6eefc2b-1e8d-4446-9f69-3f2bd62d8a75"
	state, err := codes.Send(ctx, browserUUID, "127.0.0.1", "bind", "linked@example.test", "linked@example.test", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	stop, err := codes.StartWorkers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); {
		var delivered bool
		if err := store.DB.QueryRow(ctx, `SELECT status = 2 FROM t_auth_email_outbox WHERE ticket_id=$1`, state.VerificationID).Scan(&delivered); err != nil {
			t.Fatal(err)
		}
		if delivered {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	identity := authn.Identity{
		UserID: 1, Username: "super", Code: userCode, CredentialVersion: 1,
		Methods: authn.Methods{Primary: authn.Password},
	}
	issued, err := sessions.Issue(ctx, identity, false)
	if err != nil {
		t.Fatal(err)
	}
	identity.SessionID = issued.SessionID
	token, _, err := manager.Issue(identity)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/email/bind", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+token)
	authed, err := manager.AuthenticateRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := module.BindEmail(authed.Context(), auth.EmailBindInput{
		Email: "linked@example.test", BrowserUUID: browserUUID,
		VerificationID: state.VerificationID, VerificationCode: sink.latest(),
	}); err != nil {
		t.Fatal(err)
	}
	var ticketID, queue string
	if err := store.DB.QueryRow(ctx, `SELECT o.ticket_id, j.queue
		FROM t_auth_email_outbox o
		JOIN river_job j ON j.kind = 'auth_email_deliver' AND j.args->>'ticket_id' = o.ticket_id
		WHERE o.purpose = 11 AND o.user_id = 1 AND o.challenge_id IS NULL`).Scan(&ticketID, &queue); err != nil || queue != "auth_email_notice" {
		t.Fatal("binding notice must use the notice queue", ticketID, queue, err)
	}
}
