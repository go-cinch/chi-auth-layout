package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/auditctx"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestMemoryVerificationStoreLifecycleAndBounds(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		capacity int
		interval time.Duration
	}{
		{"zero_capacity", 0, time.Minute},
		{"zero_interval", 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			defer func() {
				if recover() == nil {
					t.Fatal("expected panic for invalid memoryVerificationStore parameters")
				}
			}()
			_ = newMemoryVerificationStore(tc.capacity, tc.interval)
		})
	}

	defaultStore := NewMemoryVerificationStore()
	if err := defaultStore.Close(); err != nil {
		t.Fatal(err)
	}

	store := newMemoryVerificationStore(2, 10*time.Millisecond)
	t.Cleanup(func() { _ = store.Close() })
	ctx := t.Context()

	if err := store.Put(ctx, "k", "v", 0); err == nil {
		t.Fatal("zero TTL accepted")
	}
	if _, err := store.Get(ctx, "missing"); !errors.Is(err, ErrVerificationInvalid) {
		t.Fatalf("missing Get = %v, want ErrVerificationInvalid", err)
	}
	if _, err := store.Take(ctx, "missing"); !errors.Is(err, ErrVerificationInvalid) {
		t.Fatalf("missing Take = %v, want ErrVerificationInvalid", err)
	}

	if err := store.Put(ctx, "k1", "v1", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := store.Put(ctx, "k1", "v1-updated", time.Minute); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Get(ctx, "k1"); err != nil || got != "v1-updated" {
		t.Fatalf("Get(k1) = (%q, %v)", got, err)
	}
	if err := store.Put(ctx, "k2", "v2", 15*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	// Updating an existing key at capacity must succeed.
	if err := store.Put(ctx, "k1", "v1-final", time.Minute); err != nil {
		t.Fatalf("overwrite at capacity failed: %v", err)
	}
	// Inserting a third live key at capacity fails closed with ErrVerificationUnavailable.
	if err := store.Put(ctx, "k3", "v3", time.Minute); !errors.Is(err, ErrVerificationUnavailable) {
		t.Fatalf("over-capacity Put = %v, want ErrVerificationUnavailable", err)
	}

	time.Sleep(30 * time.Millisecond)
	if _, err := store.Get(ctx, "k2"); !errors.Is(err, ErrVerificationInvalid) {
		t.Fatalf("expired Get(k2) = %v, want ErrVerificationInvalid", err)
	}
	if err := store.Put(ctx, "k3", "v3", time.Minute); err != nil {
		t.Fatalf("Put after expiry = %v", err)
	}
	if got, err := store.Take(ctx, "k3"); err != nil || got != "v3" {
		t.Fatalf("Take(k3) = (%q, %v)", got, err)
	}
	if _, err := store.Get(ctx, "k3"); !errors.Is(err, ErrVerificationInvalid) {
		t.Fatalf("Get after Take = %v, want ErrVerificationInvalid", err)
	}

	// Attempt rate limiting, validation, capacity, and ResetAttempts.
	if _, err := store.Attempt(ctx, "a1", 500*time.Microsecond, 2); err == nil {
		t.Fatal("sub-millisecond Attempt TTL accepted")
	}
	if _, err := store.Attempt(ctx, "a1", time.Minute, 0); err == nil {
		t.Fatal("zero maxAttempts accepted")
	}
	for i := 1; i <= 3; i++ {
		allowed, err := store.Attempt(ctx, "a1", time.Minute, 2)
		if err != nil || allowed != (i <= 2) {
			t.Fatalf("Attempt %d = (%v, %v)", i, allowed, err)
		}
	}
	if allowed, err := store.Attempt(ctx, "a2", 15*time.Millisecond, 2); err != nil || !allowed {
		t.Fatalf("Attempt(a2) = (%v, %v)", allowed, err)
	}
	if _, err := store.Attempt(ctx, "a3", time.Minute, 2); !errors.Is(err, ErrVerificationUnavailable) {
		t.Fatalf("over-capacity Attempt = %v, want ErrVerificationUnavailable", err)
	}
	time.Sleep(30 * time.Millisecond)
	if allowed, err := store.Attempt(ctx, "a3", time.Minute, 2); err != nil || !allowed {
		t.Fatalf("Attempt(a3) after expiry = (%v, %v)", allowed, err)
	}
	if err := store.ResetAttempts(ctx, "a1"); err != nil {
		t.Fatal(err)
	}
	if allowed, err := store.Attempt(ctx, "a1", time.Minute, 2); err != nil || !allowed {
		t.Fatalf("Attempt(a1) after reset = (%v, %v)", allowed, err)
	}

	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := store.Get(canceledCtx, "k1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Get = %v, want context.Canceled", err)
	}

	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.Put(ctx, "k4", "v4", time.Minute); !errors.Is(err, errVerificationStoreClosed) {
		t.Fatalf("closed Put = %v, want errVerificationStoreClosed", err)
	}
	if _, err := store.Take(ctx, "k1"); !errors.Is(err, errVerificationStoreClosed) {
		t.Fatalf("closed Take = %v, want errVerificationStoreClosed", err)
	}
	if _, err := store.Attempt(ctx, "a1", time.Minute, 2); !errors.Is(err, errVerificationStoreClosed) {
		t.Fatalf("closed Attempt = %v, want errVerificationStoreClosed", err)
	}
	if err := store.ResetAttempts(ctx, "a1"); !errors.Is(err, errVerificationStoreClosed) {
		t.Fatalf("closed ResetAttempts = %v, want errVerificationStoreClosed", err)
	}
}

func TestMemoryVerificationEmailStepUpAndStatusWithoutRedis(t *testing.T) {
	t.Parallel()

	// Explicitly disabled Verification (&Verification{}, cipher == nil) must not 503 on purpose=sensitive&f=grant.
	disabledMod, disabledMgr, disabledDB := newAuthTestModule(t)
	attachTestEmail(t, disabledMod)
	setUserEmail(t, disabledDB, 3, "disabled@example.com", true)
	disabledCtx := authenticatedContext(t, disabledMgr, disabledMod.sessions)
	disabledStatus := emailHTTP(t, disabledMod, disabledCtx, http.MethodGet, "/status?purpose=sensitive&f=methods,grant", nil)
	if disabledStatus.Code != http.StatusOK {
		t.Fatalf("disabled Verification status = %d %s", disabledStatus.Code, disabledStatus.Body.String())
	}

	// Real no-Redis runtime shape: MemoryVerificationStore + EmailEnabled=true + TOTPEnabled=false.
	memState := NewMemoryVerificationStore()
	t.Cleanup(func() { _ = memState.Close() })
	m, manager, store := newAuthTestModuleWithVerification(t, func(store *db.Store) *Verification {
		v, err := NewVerification(store, memState, VerificationConfig{
			TOTPEnabled:          false,
			EmailEnabled:         true,
			LoginTicketTTL:       5 * time.Minute,
			TOTPPeriod:           30 * time.Second,
			TOTPEnrollmentTTL:    5 * time.Minute,
			SensitiveLifetime:    time.Hour,
			RateLimitWindow:      5 * time.Minute,
			RateLimitMaxAttempts: 10,
			Issuer:               "test",
			EncryptionKey:        authTestEncryptionKey,
		})
		if err != nil {
			t.Fatal(err)
		}
		return v
	})
	attachTestEmail(t, m)
	setUserEmail(t, store, 3, "owner@example.com", true)
	identity := authn.Identity{Methods: authn.Methods{Primary: authn.Password}, CredentialVersion: 1, UserID: 3, Username: "readonly", Code: "EXP78RGH"}
	session, err := m.sessions.Issue(t.Context(), identity, false)
	if err != nil {
		t.Fatal(err)
	}
	identity.SessionID = session.SessionID
	accessToken, _, err := manager.Issue(identity)
	if err != nil {
		t.Fatal(err)
	}
	authReq := httptest.NewRequest(http.MethodGet, "/info", nil)
	authReq.Header.Set("Authorization", "Bearer "+accessToken)
	authReq, err = manager.AuthenticateRequest(authReq)
	if err != nil {
		t.Fatal(err)
	}
	ctx := authReq.Context()

	// Both sensitive and email_change status endpoints return 200 with empty grant before verification.
	for _, purpose := range []string{"sensitive", "email_change"} {
		res := emailHTTP(t, m, ctx, http.MethodGet, "/status?purpose="+purpose+"&f=methods,grant", nil)
		if res.Code != http.StatusOK {
			t.Fatalf("initial status(%s) = %d %s", purpose, res.Code, res.Body.String())
		}
		var out StatusResult
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.Methods == nil || !out.Methods.Email || out.Grant == nil || out.Grant.ExpiredAt != 0 {
			t.Fatalf("initial status(%s) payload = %#v %#v", purpose, out.Methods, out.Grant)
		}
	}

	// Empty-body email change verify returns 403 AUTH_STEP_UP_REQUIRED (not 503).
	verifyEmpty := emailHTTP(t, m, ctx, http.MethodPost, "/email/change/verify", map[string]any{})
	if verifyEmpty.Code != http.StatusForbidden {
		t.Fatalf("pre-grant /email/change/verify = %d %s, want 403", verifyEmpty.Code, verifyEmpty.Body.String())
	}

	// Sensitive mutations require step-up (ErrStepUpRequired, not ErrVerificationUnavailable).
	for _, target := range []struct{ method, path string }{
		{http.MethodPatch, "/change/pwd"},
		{http.MethodPost, "/user"},
	} {
		req := httptest.NewRequest(target.method, target.path, nil).WithContext(ctx)
		if err := m.CheckHTTPSecurity(req); !errors.Is(err, ErrStepUpRequired) {
			t.Fatalf("pre-grant CheckHTTPSecurity(%s %s) = %v, want ErrStepUpRequired", target.method, target.path, err)
		}
	}

	// Issue sensitive email code and complete step-up verification in-memory.
	codeRes := emailHTTP(t, m, ctx, http.MethodPost, "/email/sensitive-code", SensitiveEmailRequest{BrowserUUID: emailTestUUID})
	if codeRes.Code != http.StatusOK {
		t.Fatalf("POST /email/sensitive-code = %d %s", codeRes.Code, codeRes.Body.String())
	}
	var ticket EmailCodeStatus
	if err := json.Unmarshal(codeRes.Body.Bytes(), &ticket); err != nil || ticket.VerificationID == "" {
		t.Fatalf("unexpected sensitive code ticket: %#v %v", ticket, err)
	}
	dbtest.Exec(t, store, `UPDATE t_auth_email_outbox SET status=$1 WHERE ticket_id=$2`, emailOutboxStatusDelivered, ticket.VerificationID)
	code := m.emailCodes.verificationCode(ticket.VerificationID)

	chRes := emailHTTP(t, m, ctx, http.MethodPost, "/challenge", ChallengeInput{Purpose: "sensitive"})
	if chRes.Code != http.StatusOK {
		t.Fatalf("POST /challenge = %d %s", chRes.Code, chRes.Body.String())
	}
	var ch CredentialChallenge
	if err := json.Unmarshal(chRes.Body.Bytes(), &ch); err != nil {
		t.Fatal(err)
	}
	jwe := encryptTestEmailChangeJWE(t, &ch, sensitiveCredentialType, sensitiveCredential{
		ChallengeID:    ch.ChallengeID,
		Method:         "email",
		Code:           code,
		BrowserUUID:    emailTestUUID,
		VerificationID: ticket.VerificationID,
	})

	auditCtx, auditState := auditctx.WithState(ctx)
	stepUpReq := httptest.NewRequest(http.MethodPatch, "/change/pwd", nil).WithContext(auditCtx)
	stepUpReq.Header.Set(authn.StepUpChallengeHeader, jwe.ChallengeID)
	stepUpReq.Header.Set(authn.StepUpCredentialHeader, jwe.Credential)
	if err := m.CheckHTTPSecurity(stepUpReq); err != nil {
		t.Fatalf("step-up CheckHTTPSecurity failed: %v", err)
	}
	if snap := auditState.Snapshot(); snap.StepUpFingerprint == "" || snap.StepUpVerifiedAt == 0 {
		t.Fatalf("missing step-up audit metadata: %#v", snap)
	}

	// Subsequent sensitive requests reuse the session-scoped grant from MemoryVerificationStore.
	reuseReq := httptest.NewRequest(http.MethodPost, "/user", nil).WithContext(ctx)
	if err := m.CheckHTTPSecurity(reuseReq); err != nil {
		t.Fatalf("grant reuse CheckHTTPSecurity failed: %v", err)
	}

	for _, purpose := range []string{"sensitive", "email_change"} {
		res := emailHTTP(t, m, ctx, http.MethodGet, "/status?purpose="+purpose+"&f=grant", nil)
		if res.Code != http.StatusOK {
			t.Fatalf("post-grant status(%s) = %d %s", purpose, res.Code, res.Body.String())
		}
		var out StatusResult
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil || out.Grant == nil || out.Grant.ExpiredAt <= time.Now().UnixMilli() {
			t.Fatalf("post-grant status(%s) grant = %#v err=%v", purpose, out.Grant, err)
		}
	}

	// Email change verify reuses the active grant and issues a change_token.
	verifyGrant := emailHTTP(t, m, ctx, http.MethodPost, "/email/change/verify", map[string]any{})
	if verifyGrant.Code != http.StatusOK {
		t.Fatalf("grant reuse /email/change/verify = %d %s", verifyGrant.Code, verifyGrant.Body.String())
	}

	// Logout revokes the session and clears the sensitive grant from MemoryVerificationStore.
	if err := m.Logout(ctx, session.RefreshToken); err != nil {
		t.Fatalf("Logout failed: %v", err)
	}
	if _, err := memState.Get(ctx, "sensitive:"+identity.SessionID); !errors.Is(err, ErrVerificationInvalid) {
		t.Fatalf("grant remained after Logout: %v", err)
	}
}
