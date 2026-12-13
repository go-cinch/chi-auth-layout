package tests

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/crypto/bcrypt"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/modules/action"
	"{{ .Computed.module_name_final }}/internal/modules/auth"
	"{{ .Computed.module_name_final }}/internal/modules/dictionary"
	"{{ .Computed.module_name_final }}/internal/modules/role"
	"{{ .Computed.module_name_final }}/internal/modules/user"
)

func sliderLoginInput(ctx context.Context, slider *auth.SliderCaptcha, username, password string, rememberMe bool) (auth.LoginInput, error) {
	challenge, err := slider.IssueSliderChallenge(ctx, "login", username)
	if err != nil {
		return auth.LoginInput{}, err
	}
	verification, err := slider.VerifySlider(ctx, auth.SliderCaptchaVerification{
		CaptchaID: challenge.CaptchaID, Username: username, Purpose: "login", Duration: 100, Distance: 200, Width: 200,
		Tracks: []auth.SliderCaptchaTrack{
			{X: 0, T: 0},
			{X: 100, T: 50},
			{X: 200, T: 100},
		},
	})
	if err != nil {
		return auth.LoginInput{}, err
	}
	return auth.LoginInput{Username: username, Password: password, RememberMe: rememberMe, SliderProof: verification.Proof}, nil
}

func TestFirstLoginPasswordReset(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	localizer := testLocalization(t, store)
	ctx := t.Context()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := store.DB.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("old-secret"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO t_user (id,username,code,status) VALUES (101,'tester','TEST0001',1)`)
	exec(`INSERT INTO t_user_security (user_id,password_hash) VALUES (101,$1)`, string(hash))
	limits, _ := pagination.New(100, 100)
	dictionaryModule, err := dictionary.New(store, dictionary.NewMemoryValueCache(), testDictionaryCacheTTL, limits)
	if err != nil {
		t.Fatal(err)
	}
	captcha, err := auth.NewPointCaptcha(auth.NewMemoryPointCaptchaStore(), dictionaryModule, 5, time.Minute, 300, 180, 22, false)
	if err != nil {
		t.Fatal(err)
	}
	guard, err := auth.NewPasswordChangeGuard(auth.NewMemoryPasswordFailureStore(), captcha, 3, 6, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	memorySessions := auth.NewMemorySessionStore()
	t.Cleanup(func() { _ = memorySessions.Close() })
	sessions, err := auth.NewSessions(memorySessions, auth.SessionConfig{
		Issuer:           "test",
		Key:              "session-test-signing-key-0123456789abcdef",
		SessionLifetime:  time.Hour,
		RememberLifetime: 24 * time.Hour,
		RetryWindow:      10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	manager, err := authn.New("test", strings.Repeat("k", 64), time.Hour, auth.NewIdentityValidator(store, sessions))
	if err != nil {
		t.Fatal(err)
	}
	slider, err := auth.NewSliderCaptcha(auth.NewMemoryPointCaptchaStore(), auth.SliderCaptchaConfig{TTL: time.Minute, MinimumDuration: 100 * time.Millisecond, SkipDuration: true})
	if err != nil {
		t.Fatal(err)
	}
	m := auth.New(store, manager, nil, sessions, captcha, slider, guard, localizer, nil, &auth.Verification{})
	actions := action.New(store, limits, localizer)
	users := user.New(store, limits, nil, guard, actions, role.New(store, limits, actions))

	login := func(password string) *auth.LoginResult {
		t.Helper()
		input, err := sliderLoginInput(ctx, slider, "tester", password, true)
		if err != nil {
			t.Fatal(err)
		}
		result, err := m.Login(ctx, input)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	authenticate := func(token, path string) (context.Context, error) {
		r := httptest.NewRequest("PATCH", path, nil).WithContext(ctx)
		r.Header.Set("Authorization", "Bearer "+token)
		verified, err := manager.AuthenticateRequest(r)
		if err != nil {
			return nil, err
		}
		return verified.Context(), nil
	}
	state := func(count, version int64, logged bool) {
		t.Helper()
		var gotCount, gotVersion int64
		var last pgtype.Int8
		if err := store.DB.QueryRow(ctx, `SELECT s.login_count,s.credential_version,u.last_logged_in_at FROM t_user AS u JOIN t_user_security AS s ON s.user_id=u.id WHERE u.id=101`).Scan(&gotCount, &gotVersion, &last); err != nil {
			t.Fatal(err)
		}
		if gotCount != count || gotVersion != version || last.Valid != logged {
			t.Fatalf("state = %d/%d/%v, want %d/%d/%v", gotCount, gotVersion, last.Valid, count, version, logged)
		}
	}
	state(0, 1, false)
	abandoned := login("old-secret")
	if _, err := authenticate(abandoned.AccessToken, "/user"); !errors.Is(err, authn.ErrPasswordResetRequired) {
		t.Fatal("first login unrestricted")
	}
	state(0, 1, false)
	refreshed, err := m.Refresh(ctx, abandoned.RefreshToken)
	if err != nil {
		t.Fatalf("refresh: %#v %v", refreshed, err)
	}
	if _, err := authenticate(refreshed.AccessToken, "/user"); !errors.Is(err, authn.ErrPasswordResetRequired) {
		t.Fatal("refreshed first login unrestricted")
	}
	state(0, 1, false)
	if err := m.Logout(ctx, refreshed.RefreshToken); err != nil {
		t.Fatal(err)
	}
	state(0, 1, false)
	a, b := login("old-secret"), login("old-secret")
	for _, token := range []*auth.LoginResult{a, b} {
		if _, err := authenticate(token.AccessToken, "/user"); !errors.Is(err, authn.ErrPasswordResetRequired) {
			t.Fatalf("business bypass: %v", err)
		}
	}
	aCtx, err := authenticate(a.AccessToken, "/reset/pwd")
	if err != nil {
		t.Fatal(err)
	}
	bCtx, err := authenticate(b.AccessToken, "/reset/pwd")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.ResetPassword(aCtx, auth.PasswordResetInput{NewPassword: "old-secret"}); !errors.Is(err, auth.ErrSamePassword) {
		t.Fatalf("same password: %v", err)
	}
	state(0, 1, false)
	// Both requests have authenticated with version 1 before either reset commits.
	type outcome struct {
		result *auth.LoginResult
		err    error
	}
	outcomes := make(chan outcome, 2)
	start := make(chan struct{})
	for _, requestCtx := range []context.Context{aCtx, bCtx} {
		go func() {
			<-start
			result, err := m.ResetPassword(requestCtx, auth.PasswordResetInput{NewPassword: "new-secret"})
			outcomes <- outcome{result, err}
		}()
	}
	close(start)
	var winner *auth.LoginResult
	successes := 0
	for range 2 {
		o := <-outcomes
		if o.err == nil {
			successes++
			winner = o.result
		} else if !errors.Is(o.err, auth.ErrUnauthorized) {
			t.Fatal(o.err)
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent successes: %d", successes)
	}
	state(1, 2, true)
	for _, token := range []*auth.LoginResult{a, b} {
		if _, err := authenticate(token.AccessToken, "/reset/pwd"); !errors.Is(err, authn.ErrUnauthorized) {
			t.Fatalf("old access accepted: %v", err)
		}
		if _, err := m.Refresh(ctx, token.RefreshToken); !errors.Is(err, auth.ErrUnauthorized) {
			t.Fatalf("old refresh accepted: %v", err)
		}
	}
	winnerCtx, err := authenticate(winner.AccessToken, "/info")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.ResetPassword(winnerCtx, auth.PasswordResetInput{NewPassword: "another-secret"}); !errors.Is(err, auth.ErrPasswordResetNotRequired) {
		t.Fatalf("repeat reset: %v", err)
	}
	if _, err := m.Refresh(ctx, winner.RefreshToken); err != nil {
		t.Fatal(err)
	}
	state(1, 2, true)
	// Parallel normal logins must not lose increments.
	var wg sync.WaitGroup
	failures := make(chan error, 8)
	for range 8 {
		wg.Go(func() {
			input, err := sliderLoginInput(ctx, slider, "tester", "new-secret", false)
			if err == nil {
				_, err = m.Login(ctx, input)
			}
			if err != nil {
				failures <- err
			}
		})
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatal(err)
	}
	state(9, 2, true)
	adminPassword := "admin-secret"
	if _, err := users.ResetPassword(ctx, 101, adminPassword); err != nil {
		t.Fatal(err)
	}
	state(0, 3, true)
	if _, err := authenticate(winner.AccessToken, "/info"); !errors.Is(err, authn.ErrUnauthorized) {
		t.Fatalf("admin reset left old access valid: %v", err)
	}
	again := login(adminPassword)
	if _, err := authenticate(again.AccessToken, "/user"); !errors.Is(err, authn.ErrPasswordResetRequired) {
		t.Fatal("admin reset bypassed")
	}
	state(0, 3, true)
	againCtx, err := authenticate(again.AccessToken, "/reset/pwd")
	if err != nil {
		t.Fatal(err)
	}
	m.SetPasswordResetPolicy(false, true)
	skip := auth.OnboardingPreferences{PasswordResetSkipped: true}
	if err := m.SkipOnboarding(againCtx, skip); !errors.Is(err, authn.ErrPasswordResetRequired) {
		t.Fatalf("mandatory administrator reset accepted a skip: %v", err)
	}
	state(0, 3, true)
	// A deferred commit failure must roll back the password, count, version and time together.
	exec(`CREATE FUNCTION reject_reset_commit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'forced reset rollback'; END $$`)
	exec(`CREATE CONSTRAINT TRIGGER reject_reset_commit AFTER UPDATE ON t_user_security DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (OLD.credential_version <> NEW.credential_version) EXECUTE FUNCTION reject_reset_commit()`)
	if _, err := m.ResetPassword(againCtx, auth.PasswordResetInput{NewPassword: "failed-secret"}); err == nil {
		t.Fatal("commit failure ignored")
	}
	state(0, 3, true)
	var storedHash string
	if err := store.DB.QueryRow(ctx, `SELECT password_hash FROM t_user_security WHERE user_id=101`).Scan(&storedHash); err != nil {
		t.Fatal(err)
	}
	if bcrypt.CompareHashAndPassword([]byte(storedHash), []byte(adminPassword)) != nil {
		t.Fatal("password not rolled back")
	}
	if _, err := authenticate(again.AccessToken, "/reset/pwd"); err != nil {
		t.Fatal(err)
	}
	// The failed password change must leave the administrator-reset gate intact.
	m.SetPasswordResetPolicy(true, false)
	if err := m.SkipOnboarding(againCtx, skip); err != nil {
		t.Fatal(err)
	}
	state(1, 3, true)
	if result := login(adminPassword); func() bool {
		_, err := authenticate(result.AccessToken, "/user")
		return errors.Is(err, authn.ErrPasswordResetRequired)
	}() {
		t.Fatal("optional administrator reset was requested again after skipping")
	}
}
