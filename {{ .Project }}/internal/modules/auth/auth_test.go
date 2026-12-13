package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/auditctx"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
	"{{ .Computed.module_name_final }}/internal/modules/metadata"
	"golang.org/x/crypto/bcrypt"
)

const authTestKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// authTestEncryptionKey is base64 for 32 bytes, separate from authTestKey.
const authTestEncryptionKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="

// Keep the branded fixture below bcrypt's 72-byte limit, even for long names.
const authTestPassword = "{{ printf "%.64s" (fromJSON .Computed.brand).slug }}123"

func TestNewRequiresExplicitVerification(t *testing.T) {
	t.Parallel()
	defer func() {
		if recover() == nil {
			t.Fatal("missing Verification dependency silently disabled enforcement")
		}
	}()
	New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
}

func loadTestLocalization(t *testing.T, store *db.Store) *localization.Module {
	t.Helper()
	localizer := localization.New(AuthHTTPPaths(""))
	metaModule, err := metadata.New(store, localizer)
	if err != nil {
		t.Fatal(err)
	}
	if err := metaModule.LoadLocalization(t.Context()); err != nil {
		t.Fatal(err)
	}
	return localizer
}

func newAuthTestModule(t *testing.T) (*Module, *authn.Manager, *db.Store) {
	t.Helper()
	return newAuthTestModuleWithVerification(t, func(*db.Store) *Verification { return &Verification{} })
}

func newAuthTestModuleWithVerification(t *testing.T, createVerification func(*db.Store) *Verification) (*Module, *authn.Manager, *db.Store) {
	t.Helper()
	store := dbtest.Open(t)
	dbtest.SeedParticipants(t, store)
	dbtest.Exec(t, store, `UPDATE t_user SET username='fixture_slot_' || id WHERE username='readonly' AND id<>3`)
	dbtest.Exec(t, store, `UPDATE t_user SET username='readonly', code='EXP78RGH', status=$1, lock_expired_at=NULL WHERE id=3`, userStatusActive)
	dbtest.Exec(t, store, `UPDATE t_user_security SET password_hash=$1, credential_version=1, login_count=1, password_fail_count=0, password_change_fail_count=0 WHERE user_id=3`, passwordHash(t, authTestPassword))
	localizer := loadTestLocalization(t, store)
	memorySessions := NewMemorySessionStore()
	t.Cleanup(func() { _ = memorySessions.Close() })
	sessions, sessionErr := NewSessions(memorySessions, SessionConfig{
		Issuer:           "test",
		Key:              authTestKey,
		SessionLifetime:  time.Hour,
		RememberLifetime: 30 * 24 * time.Hour,
		RetryWindow:      10 * time.Second,
	})
	if sessionErr != nil {
		t.Fatal(sessionErr)
	}
	authenticator, err := authn.New("test", authTestKey, time.Hour, sessions)
	if err != nil {
		t.Fatal(err)
	}
	credentials := newCredentialTestManager(t, time.Minute)
	captcha, captchaErr := NewPointCaptcha(NewMemoryPointCaptchaStore(), newPointCaptchaTestDictionary(), 5, 2*time.Minute, 300, 180, 22, false)
	if captchaErr != nil {
		t.Fatal(captchaErr)
	}
	passwordGuard, guardErr := NewPasswordChangeGuard(NewMemoryPasswordFailureStore(), captcha, 3, 6, 10*time.Minute)
	if guardErr != nil {
		t.Fatal(guardErr)
	}
	slider, sliderErr := NewSliderCaptcha(NewMemoryPointCaptchaStore(), SliderCaptchaConfig{TTL: time.Minute, MinimumDuration: 100 * time.Millisecond, SkipDuration: true})
	if sliderErr != nil {
		t.Fatal(sliderErr)
	}
	return New(store, authenticator, credentials, sessions, captcha, slider, passwordGuard, localizer, defaultPermissionsStub{}, createVerification(store)), authenticator, store
}

func passwordHash(t *testing.T, password string) string {
	t.Helper()
	value, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	return string(value)
}

func setUserEmail(t *testing.T, store *db.Store, userID int64, email string, verified bool) {
	t.Helper()
	if email == "" {
		dbtest.Exec(t, store, `UPDATE t_user SET email=NULL, email_verified_at=NULL WHERE id=$1`, userID)
		return
	}
	var verifiedAt any
	if verified {
		verifiedAt = time.Now().UnixMilli()
	}
	dbtest.Exec(t, store, `UPDATE t_user SET email=$1, email_verified_at=$2 WHERE id=$3`, email, verifiedAt, userID)
}

func setUserTOTP(t *testing.T, store *db.Store, m *Module, userID int64, secret string, enabled bool, lastStep int64, periodSeconds ...int) {
	t.Helper()
	period := 30
	if len(periodSeconds) == 1 {
		period = periodSeconds[0]
	}
	if !enabled {
		dbtest.Exec(t, store, `DELETE FROM t_user_totp WHERE user_id=$1`, userID)
		return
	}
	if lastStep < 0 {
		lastStep = 0
	}
	sealed, err := sealVerification(m.verification.cipher, secret, fmt.Sprintf("totp:%d", userID))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	dbtest.Exec(t, store, `
		INSERT INTO t_user_totp (user_id, secret_ciphertext, period_seconds, last_used_step, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $5)
		ON CONFLICT (user_id) DO UPDATE
		SET secret_ciphertext=EXCLUDED.secret_ciphertext, period_seconds=EXCLUDED.period_seconds, last_used_step=EXCLUDED.last_used_step, updated_at=EXCLUDED.updated_at
	`, userID, sealed, period, lastStep, now)
	dbtest.Exec(t, store, `UPDATE t_user_security SET totp_ever_bound=TRUE WHERE user_id=$1`, userID)
}

func setUserRecoveryCodes(t *testing.T, store *db.Store, userID int64, codes ...string) {
	t.Helper()
	dbtest.Exec(t, store, `DELETE FROM t_user_recovery_code WHERE user_id=$1`, userID)
	now := time.Now().UnixMilli()
	for _, code := range codes {
		dbtest.Exec(t, store, `INSERT INTO t_user_recovery_code (user_id, code_hash, created_at) VALUES ($1, $2, $3)`, userID, recoveryDigest(code), now)
	}
}

func clearUserPermissions(t *testing.T, store *db.Store, userID int64) {
	t.Helper()
	dbtest.Exec(t, store, `UPDATE t_user SET role_id=NULL WHERE id=$1`, userID)
	dbtest.Exec(t, store, `DELETE FROM t_user_action_relation WHERE user_id=$1`, userID)
	dbtest.Exec(t, store, `DELETE FROM t_user_user_group_relation WHERE user_id=$1`, userID)
}

func grantUserActionWord(t *testing.T, store *db.Store, userID int64, word string) {
	t.Helper()
	var actionID int64
	if err := store.DB.QueryRow(t.Context(), `SELECT id FROM t_action WHERE word=$1`, word).Scan(&actionID); err != nil {
		t.Fatalf("find action %q: %v", word, err)
	}
	dbtest.Exec(t, store, `INSERT INTO t_user_action_relation (user_id, action_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, userID, actionID)
}

func upsertTestAction(t *testing.T, store *db.Store, code, word, actionGroup, configJSON string) int64 {
	t.Helper()
	scope := "admin"
	if idx := strings.IndexByte(word, ':'); idx > 0 {
		scope = word[:idx]
	}
	if actionGroup == "" {
		parts := strings.SplitN(word, ":", 4)
		if len(parts) >= 4 {
			actionGroup = parts[0] + ":" + parts[2] + ":" + parts[3]
		} else {
			actionGroup = scope + ":system:test"
		}
	}
	dbtest.Exec(t, store, `INSERT INTO t_system_scope (scope_key) VALUES ($1) ON CONFLICT DO NOTHING`, scope)
	var id int64
	if err := store.DB.QueryRow(t.Context(), `
		INSERT INTO t_action (action_group, code, word, config)
		VALUES ($1, $2, $3, $4::jsonb)
		ON CONFLICT (word) DO UPDATE SET action_group=EXCLUDED.action_group, config=EXCLUDED.config
		RETURNING id
	`, actionGroup, code, word, configJSON).Scan(&id); err != nil {
		t.Fatalf("upsert action %q: %v", word, err)
	}
	return id
}

func grantCustomAction(t *testing.T, store *db.Store, userID int64, code, word, configJSON string) int64 {
	t.Helper()
	id := upsertTestAction(t, store, code, word, "", configJSON)
	dbtest.Exec(t, store, `INSERT INTO t_user_action_relation (user_id, action_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, userID, id)
	return id
}

func canceledContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	return ctx
}

func authenticatedContext(t *testing.T, authenticator *authn.Manager, sessions *Sessions) context.Context {
	t.Helper()
	return authenticatedIdentityContext(t, authenticator, sessions, authn.Identity{Methods: authn.Methods{Primary: authn.Password}, CredentialVersion: 1, UserID: 3, Username: "readonly", Code: "EXP78RGH"})
}

func authenticatedIdentityContext(t *testing.T, authenticator *authn.Manager, sessions *Sessions, identity authn.Identity) context.Context {
	t.Helper()
	session, err := sessions.Issue(t.Context(), identity, false)
	if err != nil {
		t.Fatal(err)
	}
	identity.SessionID = session.SessionID
	token, _, err := authenticator.Issue(identity)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest("GET", "/info", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	request, err = authenticator.AuthenticateRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	return request.Context()
}

func TestLogin(t *testing.T) {
	t.Parallel()
	m, authenticator, store := newAuthTestModule(t)
	ctx := t.Context()
	if _, err := m.LoginVerification(ctx, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty login verification: %v", err)
	}
	verification, err := m.LoginVerification(ctx, "missing")
	if err != nil || verification.CaptchaRequired || verification.Captcha != nil {
		t.Fatalf("missing login verification: %#v %v", verification, err)
	}
	dbtest.Exec(t, store, `UPDATE t_user_security SET password_fail_count=4 WHERE user_id=3`)
	verification, err = m.LoginVerification(ctx, "readonly")
	if err != nil || verification.CaptchaRequired || verification.Captcha != nil {
		t.Fatalf("slider login verification: %#v %v", verification, err)
	}
	dbtest.Exec(t, store, `UPDATE t_user_security SET password_fail_count=5 WHERE user_id=3`)
	verification, err = m.LoginVerification(ctx, " readonly ")
	if err != nil || !verification.CaptchaRequired || verification.Captcha == nil || verification.Captcha.CaptchaID == "" {
		t.Fatalf("point login verification: %#v %v", verification, err)
	}
	if _, err := m.Login(ctx, LoginInput{}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.Login(ctx, LoginInput{Username: "missing", Password: "secret"}); !errors.Is(err, ErrLoginFailed) {
		t.Fatal(err)
	}
	if _, err := m.Login(canceledContext(t), LoginInput{Username: "readonly", Password: "secret"}); err == nil || errors.Is(err, ErrLoginFailed) {
		t.Fatal(err)
	}
	dbtest.Exec(t, store, `UPDATE t_user_security SET password_fail_count=0 WHERE user_id=3`)
	if _, err := m.Login(ctx, LoginInput{Username: "readonly", Password: "wrong", SliderProof: validSliderProof(t, m.sliderCaptcha, sliderCaptchaPurposeLogin, "readonly")}); !errors.Is(err, ErrLoginFailed) {
		t.Fatal(err)
	}
	dbtest.Exec(t, store, `UPDATE t_user_security SET password_fail_count=5 WHERE user_id=3`)
	if _, err := m.Login(ctx, LoginInput{Username: "readonly", Password: authTestPassword}); !errors.Is(err, ErrPointCaptchaRequired) {
		t.Fatalf("captcha requirement: %v", err)
	}
	answer := storedPointCaptchaAnswer(t, m.captcha.store.(*memoryPointCaptchaStore), verification.Captcha.CaptchaID)
	if result, err := m.Login(ctx, LoginInput{
		Username: "readonly", Password: authTestPassword, CaptchaID: verification.Captcha.CaptchaID, CaptchaPoints: answer.Points,
	}); err != nil || result.AccessToken == "" {
		t.Fatalf("point captcha without slider: %#v %v", result, err)
	}
	dbtest.Exec(t, store, `UPDATE t_user SET status=$1 WHERE id=3`, userStatusPending)
	if _, err := m.Login(ctx, LoginInput{Username: "readonly", Password: authTestPassword}); !errors.Is(err, ErrPendingApproval) {
		t.Fatal(err)
	}
	dbtest.Exec(t, store, `UPDATE t_user SET status=$1, lock_expired_at=$2 WHERE id=3`, userStatusLocked, time.Now().Add(time.Hour).UnixMilli())
	if _, err := m.Login(ctx, LoginInput{Username: "readonly", Password: authTestPassword}); !errors.Is(err, ErrLocked) {
		t.Fatal(err)
	}
	// Expired lock unlocks automatically on login.
	dbtest.Exec(t, store, `UPDATE t_user SET status=$1, lock_expired_at=$2 WHERE id=3`, userStatusLocked, time.Now().Add(-time.Minute).UnixMilli())
	if result, err := m.Login(ctx, LoginInput{Username: "readonly", Password: authTestPassword, SliderProof: validSliderProof(t, m.sliderCaptcha, sliderCaptchaPurposeLogin, "readonly")}); err != nil || result.AccessToken == "" {
		t.Fatalf("expired lock login: %#v %v", result, err)
	}
	result, err := m.Login(ctx, LoginInput{Username: " readonly ", Password: authTestPassword, SliderProof: validSliderProof(t, m.sliderCaptcha, sliderCaptchaPurposeLogin, "readonly")})
	if err != nil || result.AccessToken == "" || result.ExpiredAt <= time.Now().UnixMilli() {
		t.Fatalf("login: %#v %v", result, err)
	}
	identity, err := authenticator.Parse(result.AccessToken)
	if err != nil || identity.UserID != 3 || identity.Username != "readonly" || identity.Methods != (authn.Methods{Primary: authn.Password}) {
		t.Fatalf("identity: %#v %v", identity, err)
	}
}

func TestCurrentUser(t *testing.T) {
	t.Parallel()
	m, authenticator, store := newAuthTestModule(t)
	if _, err := m.InfoSelected(context.Background(), "admin", nil); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	missingCtx := authenticatedIdentityContext(t, authenticator, m.sessions, authn.Identity{Methods: authn.Methods{Primary: authn.Password}, CredentialVersion: 1, UserID: 99999, Username: "ghost", Code: "MISSING1"})
	if _, err := m.InfoSelected(missingCtx, "admin", nil); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	ctx := authenticatedContext(t, authenticator, m.sessions)
	if _, err := m.InfoSelected(canceledContext(t), "admin", nil); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	// Attach a role and admin:read:system:user to user 3.
	var roleID int64
	if err := store.DB.QueryRow(t.Context(), `INSERT INTO t_role (name, word) VALUES ('Reader', 'reader') ON CONFLICT (word) DO UPDATE SET name=EXCLUDED.name RETURNING id`).Scan(&roleID); err != nil {
		t.Fatal(err)
	}
	clearUserPermissions(t, store, 3)
	dbtest.Exec(t, store, `UPDATE t_user SET role_id=$1 WHERE id=3`, roleID)
	grantUserActionWord(t, store, 3, "admin:read:system:user")
	value, err := m.InfoSelected(ctx, "admin", nil)
	if err != nil || value.Username != "readonly" || value.Role == nil || value.Role.Name != "Reader" || value.Role.Word != "reader" || len(value.Permission.Buttons) == 0 {
		t.Fatalf("info: %#v %v", value, err)
	}
	session, err := m.sessions.Issue(ctx, authn.Identity{Methods: authn.Methods{Primary: authn.Password}, CredentialVersion: 1, UserID: 3, Username: "readonly", Code: "EXP78RGH"}, false)
	if err != nil {
		t.Fatal(err)
	}
	auditCtx, state := auditctx.WithState(context.Background())
	if err := m.Logout(auditCtx, session.RefreshToken); err != nil {
		t.Fatal(err)
	}
	if event := state.Snapshot(); event.UserID != 3 || event.Username != "readonly" {
		t.Fatal("logout did not attribute the verified session owner")
	}
	if _, err := m.sessions.read(ctx, session.SessionID); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("session remained valid: %v", err)
	}
	dbtest.Exec(t, store, `UPDATE t_user SET status=$1, lock_expired_at=$2 WHERE id=3`, userStatusLocked, time.Now().Add(-time.Minute).UnixMilli())
	if identity, err := m.refreshIdentity(ctx, authn.Identity{Methods: authn.Methods{Primary: authn.Password}, CredentialVersion: 1, UserID: 3, Username: "readonly", Code: "EXP78RGH"}); err != nil || identity.Username != "readonly" {
		t.Fatalf("refresh expired lock: %#v %v", identity, err)
	}
	if err := m.Logout(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
}

func TestLogoutClearsOnlyItsSensitiveGrant(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"current", "rotated", "corrupt", "verification-disabled"} {
		t.Run(mode, func(t *testing.T) {
			m, _, ctx, identity, state := newVerificationTest(t)
			record, err := m.sessions.read(ctx, identity.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			token := m.sessions.token(record).RefreshToken
			other, err := m.sessions.Issue(ctx, identity, false)
			if err != nil {
				t.Fatal(err)
			}
			key := "sensitive:" + identity.SessionID
			otherKey := "sensitive:" + other.SessionID
			state.values[key], state.values[otherKey] = "current grant", "other grant"
			if _, err := state.Attempt(ctx, verificationAttemptKey(identity), time.Minute, 10); err != nil {
				t.Fatal(err)
			}
			deadline := state.attemptExpires[verificationAttemptKey(identity)]
			switch mode {
			case "rotated":
				refresh, err := m.sessions.ReadRefresh(ctx, token)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := m.sessions.Renew(ctx, refresh, identity); err != nil {
					t.Fatal(err)
				}
			case "corrupt":
				if changed, err := m.sessions.store.Rotate(ctx, m.sessions.storageID(identity.SessionID), record.raw, "corrupt", time.UnixMilli(record.ExpiredAt)); err != nil || !changed {
					t.Fatal("could not prepare corrupt record", err)
				}
			case "verification-disabled":
				m.verification.config.TOTPEnabled = false
			}
			if err := m.Logout(ctx, token+"!"); err != nil {
				t.Fatal(err)
			}
			if state.values[key] != "current grant" {
				t.Fatal("unverified token cleared a grant")
			}
			for range 2 {
				if err := m.Logout(context.Background(), token); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := m.sessions.read(ctx, identity.SessionID); !errors.Is(err, ErrSessionNotFound) {
				t.Fatal("logout left the session active", err)
			}
			if _, exists := state.values[key]; exists {
				t.Fatal("logout left the sensitive grant")
			}
			if state.values[otherKey] != "other grant" {
				t.Fatal("logout cleared another session's grant")
			}
			if _, err := m.sessions.read(ctx, other.SessionID); err != nil {
				t.Fatal("logout revoked another session", err)
			}
			if state.attempts[verificationAttemptKey(identity)] != 1 || state.attemptExpires[verificationAttemptKey(identity)] != deadline || len(state.resetAttempts) != 0 {
				t.Fatal("logout changed the shared Verification rate limit")
			}
		})
	}
}

type logoutFailSessionStore struct {
	SessionStore
	failure error
}

func (s *logoutFailSessionStore) Delete(ctx context.Context, key string) error {
	if s.failure != nil {
		return s.failure
	}
	return s.SessionStore.Delete(ctx, key)
}

func TestLogoutRetriesPartialCleanup(t *testing.T) {
	t.Parallel()
	for _, failed := range []string{"session", "grant", "both"} {
		t.Run(failed, func(t *testing.T) {
			m, _, ctx, identity, state := newVerificationTest(t)
			record, err := m.sessions.read(ctx, identity.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			token := m.sessions.token(record).RefreshToken
			key := "sensitive:" + identity.SessionID
			state.values[key] = "grant"
			sessionFailure, grantFailure := errors.New("session delete unavailable"), errors.New("grant delete unavailable")
			store := &logoutFailSessionStore{SessionStore: m.sessions.store}
			m.sessions.store = store
			if failed != "grant" {
				store.failure = sessionFailure
			}
			if failed != "session" {
				state.fail = grantFailure
			}
			err = m.Logout(ctx, token)
			if failed != "grant" && !errors.Is(err, sessionFailure) {
				t.Fatal("lost session revocation failure", err)
			}
			if failed != "session" && !errors.Is(err, grantFailure) {
				t.Fatal("lost grant cleanup failure", err)
			}
			if failed == "grant" {
				if _, err := m.sessions.read(ctx, identity.SessionID); !errors.Is(err, ErrSessionNotFound) {
					t.Fatal("grant error prevented session revocation", err)
				}
			}
			if failed == "session" {
				if _, exists := state.values[key]; exists {
					t.Fatal("session error prevented grant cleanup")
				}
			}
			store.failure, state.fail = nil, nil
			if err := m.Logout(ctx, token); err != nil {
				t.Fatal("cleanup retry failed", err)
			}
			if _, exists := state.values[key]; exists {
				t.Fatal("cleanup retry left grant")
			}
			if _, err := m.sessions.read(ctx, identity.SessionID); !errors.Is(err, ErrSessionNotFound) {
				t.Fatal("cleanup retry left session", err)
			}
		})
	}
}

type changingInfoCatalog struct {
	before       localization.Catalog
	after        localization.Catalog
	selectCalls  int
	currentCalls int
	fields       []string
}

func (c *changingInfoCatalog) Select(fields []string) localization.Catalog {
	c.selectCalls++
	c.fields = append([]string{}, fields...)
	if c.selectCalls == 1 {
		return c.before
	}
	return c.after
}

func (c *changingInfoCatalog) Current() localization.Catalog {
	c.currentCalls++
	return c.after
}

func (c *changingInfoCatalog) PublicCatalog(...string) localization.PublicCatalog {
	panic("public catalog requested during authenticated permission lookup")
}

func TestInfoUsesOnePermissionCatalogSnapshot(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	installAuthCatalog(t, m.catalogSource.(*localization.Module))
	ctx := authenticatedContext(t, manager, m.sessions)
	catalog := &changingInfoCatalog{before: m.catalogSource.Current(), after: m.catalogSource.Current()}
	resource := catalog.after.ResourceCatalog.Resources["admin:system:user"]
	entry := resource.Entries["admin:menu:system:user"]
	entry.Path = "/system/user-new"
	resource.Entries["admin:menu:system:user"] = entry
	catalog.after.ResourceCatalog.Resources["admin:system:user"] = resource
	m.catalogSource = catalog
	clearUserPermissions(t, store, 3)
	grantCustomAction(t, store, 3, "TSTUSRRD", "admin:read:system:user", userReadPermissionConfig)

	info, err := m.InfoSelected(ctx, "admin", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Permission.Menus) != 1 || info.Permission.Menus[0].MenuPath != "/system/user" {
		t.Fatalf("unexpected menus: %+v", info.Permission.Menus)
	}
	if len(info.Permission.Navigation) != 1 || info.Permission.Navigation[0].MenuPath != info.Permission.Menus[0].MenuPath {
		t.Fatalf("navigation used a different catalog snapshot: menus=%+v navigation=%+v", info.Permission.Menus, info.Permission.Navigation)
	}
	if catalog.selectCalls != 1 || catalog.currentCalls != 0 || len(catalog.fields) != 1 || catalog.fields[0] != "resource_catalog" {
		t.Fatalf("unnecessary catalog data loaded: Select=%d Current=%d fields=%v", catalog.selectCalls, catalog.currentCalls, catalog.fields)
	}
}

func TestRefreshRejectsStaleCredential(t *testing.T) {
	t.Parallel()
	m, _, store := newAuthTestModule(t)
	dbtest.Exec(t, store, `UPDATE t_user_security SET credential_version=2 WHERE user_id=3`)
	for range 2 {
		session, err := m.sessions.Issue(t.Context(), authn.Identity{Methods: authn.Methods{Primary: authn.Password}, UserID: 3, Username: "readonly", Code: "EXP78RGH", CredentialVersion: 1}, false)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.Refresh(t.Context(), session.RefreshToken); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("refreshed stale credential: %v", err)
		}
		if _, err := m.sessions.read(t.Context(), session.SessionID); !errors.Is(err, ErrSessionNotFound) {
			t.Fatalf("stale session not revoked: %v", err)
		}
	}
}

func TestLoginResolvesTOTPBinding(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		enabled, bound bool
	}{
		{"enrollment required", true, false},
		{"bound factor", true, true},
		{"Verification disabled", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, store, _, _, _ := newVerificationTest(t)
			m.verification.config.TOTPEnabled = tc.enabled
			if tc.bound {
				secret, err := newTOTPSecret()
				if err != nil {
					t.Fatal(err)
				}
				setUserTOTP(t, store, m, 3, secret, true, -1)
			}
			result, err := m.Login(t.Context(), LoginInput{Username: "readonly", Password: authTestPassword, SliderProof: validSliderProof(t, m.sliderCaptcha, sliderCaptchaPurposeLogin, "readonly")})
			if err != nil {
				t.Fatal(err)
			}
			if tc.enabled && tc.bound {
				if !result.MFARequired || result.MFATicket == "" || result.AccessToken != "" {
					t.Fatal("bound login skipped Verification")
				}
				return
			}
			if result.AccessToken == "" {
				t.Fatal("missing login access token")
			}
			identity, err := m.authenticator.Parse(result.AccessToken)
			if err != nil {
				t.Fatal(err)
			}
			allowed, err := m.canEnrollWithoutPassword(t.Context(), identity)
			if err != nil || allowed != tc.enabled {
				t.Fatal("incorrect enrollment grant", err)
			}
		})
	}
}

type defaultPermissionsStub struct{}

func (defaultPermissionsStub) DefaultUserCodes(_ context.Context, selected []string) ([]string, error) {
	return append([]string{}, selected...), nil
}

func TestRefreshTransientFailurePreservesSession(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"database", "rotation not committed", "rotation response lost"} {
		t.Run(scenario, func(t *testing.T) {
			m, manager, _ := newAuthTestModule(t)
			identity := authn.Identity{Methods: authn.Methods{Primary: authn.Password}, UserID: 3, Username: "readonly", Code: "EXP78RGH", CredentialVersion: 1}
			login, sessionID, err := m.issueLoginResult(t.Context(), identity, false)
			if err != nil {
				t.Fatal(err)
			}
			failure := errors.New("temporary backend failure")
			if scenario == "database" {
				if _, err := m.Refresh(canceledContext(t), login.RefreshToken); !errors.Is(err, context.Canceled) {
					t.Fatalf("first refresh = %v; want context.Canceled", err)
				}
			} else {
				m.sessions.store = &refreshRotationFailureStore{SessionStore: m.sessions.store, failure: failure, afterCommit: scenario == "rotation response lost"}
				if _, err := m.Refresh(t.Context(), login.RefreshToken); !errors.Is(err, failure) {
					t.Fatalf("first refresh = %v; want transient failure", err)
				}
			}
			request := httptest.NewRequest("GET", "/info", nil)
			request.Header.Set("Authorization", "Bearer "+login.AccessToken)
			if _, err := manager.AuthenticateRequest(request); err != nil {
				t.Fatalf("transient failure invalidated access token: %v", err)
			}
			var committedToken string
			if scenario == "rotation response lost" {
				record, err := m.sessions.read(t.Context(), sessionID)
				if err != nil {
					t.Fatal(err)
				}
				committedToken = m.sessions.token(record).RefreshToken
			}
			retried, err := m.Refresh(t.Context(), login.RefreshToken)
			if err != nil || retried.RefreshToken == login.RefreshToken {
				t.Fatalf("retry = %#v, %v", retried, err)
			}
			if committedToken != "" && retried.RefreshToken != committedToken {
				t.Fatal("response-loss retry did not recover the committed refresh token")
			}
		})
	}
}

type refreshRotationFailureStore struct {
	SessionStore
	failure     error
	afterCommit bool
}

func (s *refreshRotationFailureStore) Rotate(ctx context.Context, id, expected, value string, expiredAt time.Time) (bool, error) {
	if s.failure == nil {
		return s.SessionStore.Rotate(ctx, id, expected, value, expiredAt)
	}
	failure := s.failure
	s.failure = nil
	if s.afterCommit {
		if changed, err := s.SessionStore.Rotate(ctx, id, expected, value, expiredAt); err != nil || !changed {
			return changed, err
		}
	}
	return false, failure
}

func TestPasswordLoginBurstLimit(t *testing.T) {
	t.Parallel()
	m, _, store := newAuthTestModule(t)
	release, err := m.lockPasswordLogin(t.Context(), "alice")
	if err != nil {
		t.Fatalf("first lock failed: %v", err)
	}
	if _, err := m.lockPasswordLogin(canceledContext(t), "alice"); !errors.Is(err, context.Canceled) {
		t.Fatalf("contended canceled lock = %v, want context.Canceled", err)
	}
	release()
	release2, err := m.lockPasswordLogin(t.Context(), "alice")
	if err != nil {
		t.Fatalf("lock after release failed: %v", err)
	}
	release2()
	if allowed, err := m.reservePasswordLoginBurst(t.Context(), 42, 1); err != nil || !allowed {
		t.Fatalf("burst without redis = %v, %v", allowed, err)
	}

	state := &testVerificationStore{values: map[string]string{}}
	m.verification = &Verification{state: state}
	ctx := t.Context()

	for attempt := int64(0); attempt < 5; attempt++ {
		_, err := m.Login(ctx, LoginInput{
			Username:    "readonly",
			Password:    "wrong",
			SliderProof: validSliderProof(t, m.sliderCaptcha, sliderCaptchaPurposeLogin, "readonly"),
		})
		if !errors.Is(err, ErrLoginFailed) {
			t.Fatalf("attempt %d: got %v, want ErrLoginFailed", attempt+1, err)
		}
	}

	// Simulate a burst rejection while persisted password_fail_count is still below threshold (3 < 5).
	dbtest.Exec(t, store, `UPDATE t_user_security SET password_fail_count=3 WHERE user_id=3`)
	if required, err := m.loginCaptchaRequired(ctx, "readonly"); err != nil || !required {
		t.Fatalf("loginCaptchaRequired during burst overflow = %v, %v; want true", required, err)
	}
	if verification, err := m.LoginVerification(ctx, "readonly"); err != nil || !verification.CaptchaRequired || verification.Captcha == nil {
		t.Fatalf("LoginVerification during burst overflow = %#v, %v; want challenge", verification, err)
	}
	if _, err := m.Login(ctx, LoginInput{
		Username:    "readonly",
		Password:    authTestPassword,
		SliderProof: validSliderProof(t, m.sliderCaptcha, sliderCaptchaPurposeLogin, "readonly"),
	}); !errors.Is(err, ErrPointCaptchaRequired) || !requiresPointCaptcha(err) {
		t.Fatalf("burst overflow = %v, want ErrPointCaptchaRequired", err)
	}

	// Solving the point captcha must recover cleanly even while persisted wrong < threshold,
	// and must reset the burst counter so subsequent slider logins succeed.
	challenge, err := m.captcha.NewChallenge(ctx, "readonly")
	if err != nil {
		t.Fatal(err)
	}
	answer := storedPointCaptchaAnswer(t, m.captcha.store.(*memoryPointCaptchaStore), challenge.CaptchaID)
	result, err := m.Login(ctx, LoginInput{
		Username:      "readonly",
		Password:      authTestPassword,
		CaptchaID:     challenge.CaptchaID,
		CaptchaPoints: answer.Points,
	})
	if err != nil || result.AccessToken == "" {
		t.Fatalf("point captcha recovery after burst = %#v, %v", result, err)
	}
	if result, err := m.Login(ctx, LoginInput{
		Username:    "readonly",
		Password:    authTestPassword,
		SliderProof: validSliderProof(t, m.sliderCaptcha, sliderCaptchaPurposeLogin, "readonly"),
	}); err != nil || result.AccessToken == "" {
		t.Fatalf("slider login after burst reset = %#v, %v", result, err)
	}
}

func TestPasswordLoginBurstResetsAcrossCredentialVersionAndPasswordChange(t *testing.T) {
	t.Parallel()
	m, authenticator, store := newAuthTestModule(t)
	m.captcha.threshold = 1
	state := &testVerificationStore{values: map[string]string{}}
	m.verification = &Verification{state: state}
	ctx := t.Context()

	// With threshold=1, a single failed password login saturates the burst counter and DB count.
	if _, err := m.Login(ctx, LoginInput{
		Username:    "readonly",
		Password:    "wrong",
		SliderProof: validSliderProof(t, m.sliderCaptcha, sliderCaptchaPurposeLogin, "readonly"),
	}); !errors.Is(err, ErrLoginFailed) {
		t.Fatalf("wrong login = %v, want ErrLoginFailed", err)
	}
	if required, err := m.loginCaptchaRequired(ctx, "readonly"); err != nil || !required {
		t.Fatalf("loginCaptchaRequired after 1 failure = %v, %v; want true", required, err)
	}

	// Self-service password change resets password_fail_count and bumps credential_version;
	// subsequent status check and slider login with the new password must succeed.
	const newPassword = "New-Password-123!"
	authCtx := authenticatedContext(t, authenticator, m.sessions)
	if err := m.ChangePassword(authCtx, PasswordChangeInput{
		OldPassword: authTestPassword,
		NewPassword: newPassword,
	}); err != nil {
		t.Fatalf("ChangePassword failed: %v", err)
	}
	if required, err := m.loginCaptchaRequired(ctx, "readonly"); err != nil || required {
		t.Fatalf("loginCaptchaRequired after ChangePassword = %v, %v; want false", required, err)
	}
	if result, err := m.Login(ctx, LoginInput{
		Username:    "readonly",
		Password:    newPassword,
		SliderProof: validSliderProof(t, m.sliderCaptcha, sliderCaptchaPurposeLogin, "readonly"),
	}); err != nil || result.AccessToken == "" {
		t.Fatalf("slider login after ChangePassword = %#v, %v", result, err)
	}

	// Even if Redis cleanup is never invoked (e.g. administrator password reset from user module),
	// bumping credential_version isolates the new credential from the previous burst counter.
	if _, err := m.Login(ctx, LoginInput{
		Username:    "readonly",
		Password:    "wrong-again",
		SliderProof: validSliderProof(t, m.sliderCaptcha, sliderCaptchaPurposeLogin, "readonly"),
	}); !errors.Is(err, ErrLoginFailed) {
		t.Fatalf("second wrong login = %v, want ErrLoginFailed", err)
	}
	dbtest.Exec(t, store, `UPDATE t_user_security SET credential_version = credential_version + 1, password_fail_count = 0 WHERE user_id = 3`)
	if required, err := m.loginCaptchaRequired(ctx, "readonly"); err != nil || required {
		t.Fatalf("loginCaptchaRequired after credential_version bump = %v, %v; want false", required, err)
	}
	if result, err := m.Login(ctx, LoginInput{
		Username:    "readonly",
		Password:    newPassword,
		SliderProof: validSliderProof(t, m.sliderCaptcha, sliderCaptchaPurposeLogin, "readonly"),
	}); err != nil || result.AccessToken == "" {
		t.Fatalf("slider login after credential_version bump = %#v, %v", result, err)
	}
}

func TestRefreshIdentityEnforcesTOTPAfterExpiredLockUnlock(t *testing.T) {
	t.Parallel()
	m, store, _, _, _ := newVerificationTest(t)
	identity := authn.Identity{
		UserID:            3,
		Username:          "readonly",
		Code:              "EXP78RGH",
		CredentialVersion: 1,
		Methods:           authn.Methods{Primary: authn.Password},
	}
	secret, err := newTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	setUserTOTP(t, store, m, 3, secret, true, -1)
	dbtest.Exec(t, store, `UPDATE t_user SET status=$1, lock_expired_at=$2 WHERE id=3`, userStatusLocked, time.Now().Add(-time.Minute).UnixMilli())
	if _, err := m.refreshIdentity(t.Context(), identity); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("refreshIdentity after expired lock unlock for TOTP-bound user = %v, want ErrUnauthorized", err)
	}
}
