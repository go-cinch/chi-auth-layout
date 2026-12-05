package auth

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/pashagolub/pgxmock/v5"
)

func validSliderProof(t *testing.T, slider *SliderCaptcha, purpose, username string) string {
	t.Helper()
	challenge, err := slider.IssueSliderChallenge(t.Context(), purpose, username)
	if err != nil {
		t.Fatal(err)
	}
	result, err := slider.VerifySlider(t.Context(), SliderCaptchaVerification{
		CaptchaID: challenge.CaptchaID,
		Username:  username,
		Purpose:   purpose,
		Duration:  int((100 * time.Millisecond) / time.Millisecond),
		Distance:  200,
		Width:     200,
		Tracks: []SliderCaptchaTrack{
			{X: 0, T: 0},
			{X: 100, T: 50},
			{X: 200, T: 100},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return result.Proof
}

func TestPublicChallengeHTTP(t *testing.T) {
	m, _, _, _, request := newAuthHTTPTest(t)

	request(http.MethodPost, "/pub/challenge", `{`, "", http.StatusBadRequest)
	request(http.MethodPost, "/pub/challenge", `{} {}`, "", http.StatusBadRequest)
	request(http.MethodPost, "/pub/challenge", `{"purpose":"login","extra":true}`, "", http.StatusBadRequest)
	request(http.MethodPost, "/pub/challenge", `{"purpose":"password_change"}`, "", http.StatusBadRequest)

	registrationChallengeResponse := request(http.MethodPost, "/pub/challenge", `{"purpose":"register"}`, "", http.StatusOK)
	if registrationChallengeResponse.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("registration challenge cache control = %q", registrationChallengeResponse.Header().Get("Cache-Control"))
	}
	var registrationChallenge CredentialChallenge
	if err := json.Unmarshal(registrationChallengeResponse.Body.Bytes(), &registrationChallenge); err != nil {
		t.Fatalf("registration challenge response: %s %v", registrationChallengeResponse.Body.String(), err)
	}
	if err := m.credentials.consumeChallenge(t.Context(), registrationChallenge.ChallengeID, registerCredentialType, 0, ErrInvalidRegistrationCredential); err != nil {
		t.Fatalf("registration challenge purpose: %v", err)
	}

	challengeResponse := request(http.MethodPost, "/pub/challenge", `{"purpose":"login"}`, "", http.StatusOK)
	if challengeResponse.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("challenge cache control = %q", challengeResponse.Header().Get("Cache-Control"))
	}
	var loginChallenge CredentialChallenge
	if err := json.Unmarshal(challengeResponse.Body.Bytes(), &loginChallenge); err != nil {
		t.Fatalf("login challenge response: %s %v", challengeResponse.Body.String(), err)
	}
	if err := m.credentials.consumeChallenge(t.Context(), loginChallenge.ChallengeID, loginCredentialType, 0, ErrInvalidCredential); err != nil {
		t.Fatalf("login challenge purpose: %v", err)
	}
}

func TestSliderCaptchaHTTP(t *testing.T) {
	_, _, _, _, request := newAuthHTTPTest(t)

	request(http.MethodPost, "/pub/slider/challenge", `{`, "", http.StatusBadRequest)
	request(http.MethodPost, "/pub/slider/challenge", `{"purpose":"invalid","username":"readonly"}`, "", http.StatusBadRequest)

	challengeResp := request(http.MethodPost, "/pub/slider/challenge", `{"purpose":"login","username":"readonly"}`, "", http.StatusOK)
	if challengeResp.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("slider challenge cache control = %q", challengeResp.Header().Get("Cache-Control"))
	}
	var challenge SliderCaptchaChallenge
	if err := json.Unmarshal(challengeResp.Body.Bytes(), &challenge); err != nil || challenge.CaptchaID == "" {
		t.Fatalf("slider challenge response: %s %v", challengeResp.Body.String(), err)
	}

	request(http.MethodPost, "/pub/slider/verify", `{`, "", http.StatusBadRequest)
	verifyBody, err := json.Marshal(SliderCaptchaVerification{
		CaptchaID: challenge.CaptchaID,
		Username:  "readonly",
		Purpose:   sliderCaptchaPurposeLogin,
		Duration:  100,
		Distance:  200,
		Width:     200,
		Tracks: []SliderCaptchaTrack{
			{X: 0, T: 0},
			{X: 100, T: 50},
			{X: 200, T: 100},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	verifyResp := request(http.MethodPost, "/pub/slider/verify", string(verifyBody), "", http.StatusOK)
	var result SliderCaptchaVerificationResult
	if err := json.Unmarshal(verifyResp.Body.Bytes(), &result); err != nil || result.Proof == "" {
		t.Fatalf("slider verify response: %s %v", verifyResp.Body.String(), err)
	}
}

func TestPointCaptchaHTTP(t *testing.T) {
	m, authenticator, mock, _, request := newAuthHTTPTest(t)

	request(http.MethodPost, "/pub/captcha/verify", `{`, "", http.StatusBadRequest)

	loginBody, err := json.Marshal(encryptedLoginInputWithProof(t, m.credentials, "readonly", "wrong", validSliderProof(t, m.sliderCaptcha, sliderCaptchaPurposeLogin, "readonly")))
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectQuery("SELECT id, username, code, password, status, wrong").WithArgs("readonly").WillReturnRows(loginRows(t, userStatusActive, 4))
	mock.ExpectQuery("UPDATE t_user SET wrong").WithArgs(pgxmock.AnyArg(), int64(3)).WillReturnRows(pgxmock.NewRows([]string{"wrong"}).AddRow(int64(5)))
	captchaRecorder := request(http.MethodPost, "/pub/login", string(loginBody), "", http.StatusUnauthorized)
	var captchaFailure LoginFailureResponse
	if err := json.Unmarshal(captchaRecorder.Body.Bytes(), &captchaFailure); err != nil || !captchaFailure.CaptchaRequired || captchaFailure.Captcha == nil || captchaFailure.Captcha.CaptchaID == "" {
		t.Fatalf("captcha login failure: %s %v", captchaRecorder.Body.String(), err)
	}

	refreshBody, err := json.Marshal(RefreshPointCaptchaInput{CaptchaID: captchaFailure.Captcha.CaptchaID})
	if err != nil {
		t.Fatal(err)
	}
	refreshedCaptcha := request(http.MethodPost, "/pub/captcha", string(refreshBody), "", http.StatusOK)
	var refreshedChallenge PointCaptchaChallenge
	if err := json.Unmarshal(refreshedCaptcha.Body.Bytes(), &refreshedChallenge); err != nil || refreshedChallenge.CaptchaID == captchaFailure.Captcha.CaptchaID {
		t.Fatalf("refreshed captcha: %s %v", refreshedCaptcha.Body.String(), err)
	}
	request(http.MethodPost, "/pub/captcha", string(refreshBody), "", http.StatusBadRequest)

	refreshedAnswer := storedPointCaptchaAnswer(t, m.captcha.store.(*memoryPointCaptchaStore), refreshedChallenge.CaptchaID)
	wrongOrder := append([]CaptchaPoint(nil), refreshedAnswer.Points...)
	wrongOrder[0], wrongOrder[1] = wrongOrder[1], wrongOrder[0]
	verifyBody, err := json.Marshal(VerifyLoginPointCaptchaInput{
		Username: "readonly", CaptchaID: refreshedChallenge.CaptchaID, CaptchaPoints: wrongOrder,
	})
	if err != nil {
		t.Fatal(err)
	}
	wrongOrderRecorder := request(http.MethodPost, "/pub/captcha/verify", string(verifyBody), "", http.StatusOK)
	var captchaVerification PointCaptchaVerificationResult
	if err := json.Unmarshal(wrongOrderRecorder.Body.Bytes(), &captchaVerification); err != nil || captchaVerification.Verified || captchaVerification.Captcha == nil {
		t.Fatalf("wrong-order verification: %s %v", wrongOrderRecorder.Body.String(), err)
	}
	verifiedAnswer := storedPointCaptchaAnswer(t, m.captcha.store.(*memoryPointCaptchaStore), captchaVerification.Captcha.CaptchaID)
	verifyBody, err = json.Marshal(VerifyLoginPointCaptchaInput{
		Username: "readonly", CaptchaID: captchaVerification.Captcha.CaptchaID, CaptchaPoints: verifiedAnswer.Points,
	})
	if err != nil {
		t.Fatal(err)
	}
	verifiedRecorder := request(http.MethodPost, "/pub/captcha/verify", string(verifyBody), "", http.StatusOK)
	captchaVerification = PointCaptchaVerificationResult{}
	if err := json.Unmarshal(verifiedRecorder.Body.Bytes(), &captchaVerification); err != nil || !captchaVerification.Verified || captchaVerification.Captcha != nil {
		t.Fatalf("correct-order verification: %s %v", verifiedRecorder.Body.String(), err)
	}

	token := issueTestAccessToken(t, m, authenticator)
	passwordChallenge, err := m.passwordGuard.NewChallenge(t.Context(), 3)
	if err != nil {
		t.Fatal(err)
	}
	captchaRefreshBody, err := json.Marshal(RefreshPointCaptchaInput{CaptchaID: passwordChallenge.CaptchaID})
	if err != nil {
		t.Fatal(err)
	}
	refreshedPasswordCaptcha := request(http.MethodPost, "/captcha", string(captchaRefreshBody), token, http.StatusOK)
	var refreshedPasswordChallenge PointCaptchaChallenge
	if err := json.Unmarshal(refreshedPasswordCaptcha.Body.Bytes(), &refreshedPasswordChallenge); err != nil || refreshedPasswordChallenge.CaptchaID == passwordChallenge.CaptchaID {
		t.Fatalf("refreshed password captcha: %s %v", refreshedPasswordCaptcha.Body.String(), err)
	}
	answer := storedPointCaptchaAnswer(t, m.captcha.store.(*memoryPointCaptchaStore), refreshedPasswordChallenge.CaptchaID)
	passwordVerifyBody, err := json.Marshal(VerifyPointCaptchaInput{
		CaptchaID: refreshedPasswordChallenge.CaptchaID, CaptchaPoints: answer.Points,
	})
	if err != nil {
		t.Fatal(err)
	}
	passwordVerifyRecorder := request(http.MethodPost, "/captcha/verify", string(passwordVerifyBody), token, http.StatusOK)
	var passwordVerification PointCaptchaVerificationResult
	if err := json.Unmarshal(passwordVerifyRecorder.Body.Bytes(), &passwordVerification); err != nil || !passwordVerification.Verified {
		t.Fatalf("password captcha verification: %s %v", passwordVerifyRecorder.Body.String(), err)
	}
}
