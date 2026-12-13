package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/config"
	"{{ .Computed.module_name_final }}/internal/common/server"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestLoginRefreshAndLogoutHTTP(t *testing.T) {
	t.Parallel()
	m, _, store, _, request := newAuthHTTPTest(t)

	request(http.MethodPost, "/pub/refresh", `{`, "", http.StatusBadRequest)
	request(http.MethodPost, "/pub/refresh", `{}`, "", http.StatusBadRequest)
	request(http.MethodPost, "/pub/refresh", `{"refresh_token":"token","extra":true}`, "", http.StatusBadRequest)
	request(http.MethodPost, "/pub/logout", `{}`, "", http.StatusBadRequest)
	request(http.MethodPost, "/pub/login", `{`, "", http.StatusBadRequest)
	request(http.MethodPost, "/pub/login", `{} {}`, "", http.StatusBadRequest)
	request(http.MethodPost, "/pub/login", `{"challenge_id":"id","credential":"value","extra":true}`, "", http.StatusBadRequest)
	request(http.MethodPost, "/pub/login", `{}`, "", http.StatusBadRequest)
	request(http.MethodPost, "/pub/login", `{"challenge_id":"missing","credential":"invalid"}`, "", http.StatusBadRequest)

	loginBody := func(username, password string, rememberMe ...bool) string {
		t.Helper()
		input := encryptedLoginInputWithProof(t, m.credentials, username, password, validSliderProof(t, m.sliderCaptcha, sliderCaptchaPurposeLogin, username), rememberMe...)
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	missingLoginProof, err := json.Marshal(encryptedLoginInput(t, m.credentials, "readonly", authTestPassword))
	if err != nil {
		t.Fatal(err)
	}
	request(http.MethodPost, "/pub/login", string(missingLoginProof), "", http.StatusBadRequest)

	request(http.MethodPost, "/pub/login", loginBody("readonly", "wrong"), "", http.StatusUnauthorized)

	dbtest.Exec(t, store, `UPDATE t_user_security SET password_fail_count=4 WHERE user_id=3`)
	captchaRecorder := request(http.MethodPost, "/pub/login", loginBody("readonly", "wrong"), "", http.StatusUnauthorized)
	var captchaFailure LoginFailureResponse
	if err := json.Unmarshal(captchaRecorder.Body.Bytes(), &captchaFailure); err != nil || !captchaFailure.CaptchaRequired || captchaFailure.Captcha == nil || captchaFailure.Captcha.CaptchaID == "" || captchaFailure.Msg != ErrLoginFailed.Error() {
		t.Fatalf("captcha login failure: %s %v", captchaRecorder.Body.String(), err)
	}

	invalidCaptchaBody, err := json.Marshal(encryptedLoginInput(t, m.credentials, "readonly", authTestPassword))
	if err != nil {
		t.Fatal(err)
	}
	invalidCaptchaRecorder := request(http.MethodPost, "/pub/login", string(invalidCaptchaBody), "", http.StatusUnauthorized)
	var invalidCaptchaFailure LoginFailureResponse
	if err := json.Unmarshal(invalidCaptchaRecorder.Body.Bytes(), &invalidCaptchaFailure); err != nil || invalidCaptchaFailure.Msg != ErrPointCaptchaRequired.Error() || !invalidCaptchaFailure.CaptchaRequired || invalidCaptchaFailure.Captcha == nil {
		t.Fatalf("invalid captcha failure: %s %v", invalidCaptchaRecorder.Body.String(), err)
	}

	dbtest.Exec(t, store, `UPDATE t_user_security SET password_fail_count=0 WHERE user_id=3`)
	dbtest.Exec(t, store, `UPDATE t_user SET status=$1 WHERE id=3`, userStatusPending)
	request(http.MethodPost, "/pub/login", loginBody("readonly", authTestPassword), "", http.StatusForbidden)
	dbtest.Exec(t, store, `UPDATE t_user SET status=$1, lock_expired_at=$2 WHERE id=3`, userStatusLocked, time.Now().Add(time.Hour).UnixMilli())
	request(http.MethodPost, "/pub/login", loginBody("readonly", authTestPassword), "", http.StatusForbidden)

	dbtest.Exec(t, store, `UPDATE t_user SET status=$1, lock_expired_at=NULL WHERE id=3`, userStatusActive)
	recorder := request(http.MethodPost, "/pub/login", loginBody("readonly", authTestPassword, true), "", http.StatusOK)
	if recorder.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("login cache control = %q", recorder.Header().Get("Cache-Control"))
	}
	var login LoginResult
	if err := json.Unmarshal(recorder.Body.Bytes(), &login); err != nil || login.AccessToken == "" || login.RefreshToken == "" {
		t.Fatalf("login response: %s %v", recorder.Body.String(), err)
	}
	if cookies := recorder.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("login unexpectedly set cookies: %#v", cookies)
	}
	oldRefreshToken := login.RefreshToken

	sessionRefreshBody, err := json.Marshal(RefreshTokenInput{RefreshToken: oldRefreshToken})
	if err != nil {
		t.Fatal(err)
	}
	refreshRecorder := request(http.MethodPost, "/pub/refresh", string(sessionRefreshBody), "", http.StatusOK)
	var refreshed LoginResult
	if err := json.Unmarshal(refreshRecorder.Body.Bytes(), &refreshed); err != nil || refreshed.AccessToken == "" || refreshed.RefreshToken == "" || refreshed.RefreshToken == oldRefreshToken {
		t.Fatalf("refresh response: %s %v", refreshRecorder.Body.String(), err)
	}
	if cookies := refreshRecorder.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("refresh unexpectedly set cookies: %#v", cookies)
	}
	retryRecorder := request(http.MethodPost, "/pub/refresh", string(sessionRefreshBody), "", http.StatusOK)
	var retried LoginResult
	if err := json.Unmarshal(retryRecorder.Body.Bytes(), &retried); err != nil || retried.RefreshToken != refreshed.RefreshToken {
		t.Fatalf("refresh retry did not return the committed token: %s %v", retryRecorder.Body.String(), err)
	}

	logoutBody, err := json.Marshal(RefreshTokenInput{RefreshToken: refreshed.RefreshToken})
	if err != nil {
		t.Fatal(err)
	}
	logoutRecorder := request(http.MethodPost, "/pub/logout", string(logoutBody), "", http.StatusOK)
	if cookies := logoutRecorder.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("logout unexpectedly set cookies: %#v", cookies)
	}
	request(http.MethodGet, "/info", "", refreshed.AccessToken, http.StatusUnauthorized)
	request(http.MethodGet, "/info", "", "invalid", http.StatusUnauthorized)
}

// Localizing errors must preserve the captcha challenge and the machine-readable code.
func TestLocalizedAuthFailures(t *testing.T) {
	t.Parallel()
	m, authenticator, store := newAuthTestModule(t)
	handler, err := server.NewRouter(&config.Config{}, authenticator, nil, m)
	if err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, store, `UPDATE t_user_security SET password_fail_count=5 WHERE user_id=3`)
	for _, tc := range []struct{ locale, message string }{
		{"en-US", "invalid captcha"}, {"zh-CN", "验证码无效，请重新验证"},
	} {
		body, err := json.Marshal(encryptedLoginInputWithProof(t, m.credentials, "readonly", authTestPassword, validSliderProof(t, m.sliderCaptcha, sliderCaptchaPurposeLogin, "readonly")))
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "/pub/login", strings.NewReader(string(body)))
		req.Header.Set("Accept-Language", tc.locale)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)
		var failure LoginFailureResponse
		if err := json.Unmarshal(recorder.Body.Bytes(), &failure); err != nil {
			t.Fatal(err)
		}
		if recorder.Code != 401 || failure.Msg != tc.message || failure.ErrorCode != "AUTH_POINT_CAPTCHA_REQUIRED" || !failure.CaptchaRequired || failure.Captcha == nil || failure.Captcha.CaptchaID == "" {
			t.Fatalf("captcha response: %d %s", recorder.Code, recorder.Body.String())
		}
	}
	req := httptest.NewRequest("GET", "/info", nil)
	req.Header.Set("Accept-Language", "zh-CN")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	var body server.ErrorResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if recorder.Code != 401 || body.ErrorCode != "HTTP_UNAUTHORIZED" || body.Msg != "登录状态无效或已过期，请重新登录" {
		t.Fatal(recorder.Body.String())
	}
}

func TestLoginMFAUsesOriginalEndpointAndHeaders(t *testing.T) {
	t.Parallel()
	m, store, _, _, _ := newVerificationTest(t)
	secret, err := newTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	setUserTOTP(t, store, m, 3, secret, true, -1)
	handler := totpTestHTTP(m)
	input := encryptedLoginInputWithProof(t, m.credentials, "readonly", authTestPassword, validSliderProof(t, m.sliderCaptcha, sliderCaptchaPurposeLogin, "readonly"))
	body, _ := json.Marshal(input)
	out := httptest.NewRecorder()
	handler.ServeHTTP(out, httptest.NewRequest("POST", "/pub/login", strings.NewReader(string(body))))
	ticket := out.Header().Get(authn.MFATicketHeader)
	if out.Code != 403 || out.Header().Get(authn.VerificationRequiredHeader) != "true" || len(ticket) < 32 || out.Header().Get(authn.MFAExpiresAtHeader) == "" {
		t.Fatal("missing Verification handshake headers", out.Code)
	}
	var payload map[string]any
	if err := json.Unmarshal(out.Body.Bytes(), &payload); err != nil || len(payload) != 2 || payload["error_code"] != "AUTH_LOGIN_MFA_REQUIRED" {
		t.Fatal("Verification changed the error JSON contract", err)
	}
	retry := func(code string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/pub/login", strings.NewReader(`{}`))
		r.Header.Set(authn.MFATicketHeader, ticket)
		r.Header.Set(authn.TOTPCodeHeader, code)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if w := retry(""); w.Code != 403 || w.Header().Get(authn.VerificationRequiredHeader) != "true" {
		t.Fatal("missing code bypass", w.Code)
	}
	code, _ := totpCode(secret, time.Now().Unix()/30)
	out = retry(code)
	if out.Code != 200 || out.Header().Get(authn.VerificationRequiredHeader) != "" {
		t.Fatal("same-endpoint verification failed", out.Code)
	}
	payload = nil
	if err := json.Unmarshal(out.Body.Bytes(), &payload); err != nil || len(payload) != 3 || payload["access_token"] == "" {
		t.Fatal("login JSON changed", err)
	}
	for _, field := range []string{"mfa_required", "mfa_ticket", "totp_enrollment_required", "password_reset_required"} {
		if _, ok := payload[field]; ok {
			t.Fatal("authentication metadata leaked into JSON", field)
		}
	}
	if w := retry(code); w.Code != 400 {
		t.Fatal("ticket replay accepted", w.Code)
	}
}

func TestLoginRestrictionHeaders(t *testing.T) {
	t.Parallel()
	response := httptest.NewRecorder()
	writeLoginHeaders(response)
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("session response must not be cached")
	}
	if response.Header().Get("X-Password-Reset-Required") != "" || response.Header().Get(authn.VerificationRequiredHeader) != "" || response.Header().Get("X-MFA-Enrollment-Required") != "" {
		t.Fatal("session restrictions must be queried through onboarding status")
	}
}

func TestLoginAndRefreshPasswordResetHeaders(t *testing.T) {
	t.Parallel()
	m, manager, store := newAuthTestModule(t)
	handler, err := server.NewRouter(&config.Config{}, manager, nil, m)
	if err != nil {
		t.Fatal(err)
	}
	for _, loginCount := range []int64{0, 2} {
		dbtest.Exec(t, store, `UPDATE t_user_security SET login_count=$1 WHERE user_id=3`, loginCount)
		input := encryptedLoginInputWithProof(t, m.credentials, "readonly", authTestPassword, validSliderProof(t, m.sliderCaptcha, sliderCaptchaPurposeLogin, "readonly"))
		body, _ := json.Marshal(input)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/pub/login", strings.NewReader(string(body))))
		if response.Code != http.StatusOK || response.Header().Get("X-Password-Reset-Required") != "" {
			t.Fatal("login restriction header mismatch", response.Code)
		}
		var result LoginResult
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		assertNoPasswordResetPayload(t, response.Body.Bytes())
		body, _ = json.Marshal(RefreshTokenInput{RefreshToken: result.RefreshToken})
		response = httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/pub/refresh", strings.NewReader(string(body))))
		if response.Code != http.StatusOK || response.Header().Get("X-Password-Reset-Required") != "" {
			t.Fatal("refresh restriction header mismatch", response.Code)
		}
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		assertNoPasswordResetPayload(t, response.Body.Bytes())
	}
}

func assertNoPasswordResetPayload(t *testing.T, body []byte) {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if _, exists := payload["password_reset_required"]; exists {
		t.Fatal("password reset requirement must be queried through onboarding status")
	}
}

func TestEnrollmentMetadataDoesNotChangeLoginJSON(t *testing.T) {
	t.Parallel()
	result := &LoginResult{AccessToken: "token", RefreshToken: "refresh"}
	out := httptest.NewRecorder()
	writeLoginHeaders(out)
	if out.Header().Get(authn.VerificationRequiredHeader) != "" || out.Header().Get("X-MFA-Enrollment-Required") != "" || out.Header().Get("X-Password-Reset-Required") != "" {
		t.Fatal("enrollment headers present")
	}
	raw, err := json.Marshal(result)
	if err != nil || strings.Contains(string(raw), "mfa_") {
		t.Fatal("Verification enrollment changed login JSON", err)
	}
	assertNoPasswordResetPayload(t, raw)
}
