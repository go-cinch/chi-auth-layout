package auth

import (
	"errors"
	"log/slog"
	"net/http"

	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/server"
)

const (
	challengePurposeLogin    = "login"
	challengePurposeRegister = "register"
)

type ChallengeInput struct {
	Purpose string `json:"purpose"`
}

type SliderChallengeInput struct {
	Purpose  string `json:"purpose"`
	Username string `json:"username"`
}

type LoginPointCaptchaInput struct {
	Username  string `json:"username,omitempty"`
	CaptchaID string `json:"captcha_id,omitempty"`
}

type RefreshPointCaptchaInput struct {
	CaptchaID string `json:"captcha_id"`
}

type VerifyPointCaptchaInput struct {
	CaptchaID     string         `json:"captcha_id"`
	CaptchaPoints []CaptchaPoint `json:"captcha_points"`
}

type VerifyLoginPointCaptchaInput struct {
	Username      string         `json:"username"`
	CaptchaID     string         `json:"captcha_id"`
	CaptchaPoints []CaptchaPoint `json:"captcha_points"`
}

func (m *Module) publicChallenge(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input ChallengeInput
	if err := server.DecodeJSON(w, r, &input, server.BodyAuthChallenge); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidBody)
		return
	}
	var (
		challenge *CredentialChallenge
		err       error
	)
	switch input.Purpose {
	case challengePurposeLogin:
		challenge, err = m.credentials.Challenge(r.Context())
	case challengePurposeRegister:
		challenge, err = m.credentials.RegistrationChallenge(r.Context())
	case challengePurposeEmailRecovery:
		challenge, err = m.credentials.EmailRecoveryChallenge(r.Context())
	default:
		server.WriteError(w, r, http.StatusBadRequest, apperror.PublicPurpose)
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "create "+input.Purpose+" credential challenge failed: "+err.Error(), "operation", "create_credential_challenge", "outcome", "failure", "error", err, "purpose", input.Purpose)
		server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
		return
	}
	server.WriteOK(w, challenge)
}

func (m *Module) sliderChallenge(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input SliderChallengeInput
	if err := server.DecodeJSON(w, r, &input, server.BodySliderChallenge); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidBody)
		return
	}
	sliderChallenge, err := m.sliderCaptcha.IssueSliderChallenge(r.Context(), input.Purpose, input.Username)
	if err != nil {
		writeSliderError(w, r, err, "create_slider_captcha_challenge", "create slider captcha challenge failed: ")
		return
	}
	server.WriteOK(w, sliderChallenge)
}

func (m *Module) verifySlider(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input SliderCaptchaVerification
	if err := server.DecodeJSON(w, r, &input, server.BodyAuth); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidBody)
		return
	}
	result, err := m.sliderCaptcha.VerifySlider(r.Context(), input)
	if err != nil {
		writeSliderError(w, r, err, "verify_slider_captcha", "verify slider captcha failed: ")
		return
	}
	server.WriteOK(w, result)
}

func writeSliderError(w http.ResponseWriter, r *http.Request, err error, operation, prefix string) {
	if errors.Is(err, ErrEmailInvalid) || errors.Is(err, ErrEmailUnavailable) {
		writeEmailError(w, r, err, nil)
		return
	}
	if errors.Is(err, ErrSliderCaptchaRequired) {
		server.WriteError(w, r, http.StatusBadRequest, ErrSliderCaptchaRequired)
		return
	}
	slog.ErrorContext(r.Context(), prefix+err.Error(), "operation", operation, "outcome", "failure", "error", err)
	server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
}

func (m *Module) verifyPasswordChangeCaptcha(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input VerifyPointCaptchaInput
	if err := server.DecodeJSON(w, r, &input, server.BodyAuthVerification); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidBody)
		return
	}
	result, err := m.VerifyPasswordChangeCaptcha(r.Context(), input.CaptchaID, input.CaptchaPoints)
	if errors.Is(err, ErrUnauthorized) {
		server.WriteError(w, r, http.StatusUnauthorized, ErrUnauthorized)
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "verify password change captcha failed: "+err.Error(), "operation", "verify_password_change_captcha", "outcome", "failure", "error", err)
		server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
		return
	}
	server.WriteOK(w, result)
}

func (m *Module) verifyLoginCaptcha(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input VerifyLoginPointCaptchaInput
	if err := server.DecodeJSON(w, r, &input, server.BodyAuthVerification); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidBody)
		return
	}
	result, err := m.VerifyLoginCaptcha(r.Context(), input.Username, input.CaptchaID, input.CaptchaPoints)
	if errors.Is(err, ErrInvalid) {
		server.WriteError(w, r, http.StatusBadRequest, ErrInvalid)
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "verify login captcha failed: "+err.Error(), "operation", "verify_login_captcha", "outcome", "failure", "error", err)
		server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
		return
	}
	server.WriteOK(w, result)
}

func (m *Module) refreshPasswordChangeCaptcha(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input RefreshPointCaptchaInput
	if err := server.DecodeJSON(w, r, &input, server.BodyAuthChallenge); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidBody)
		return
	}
	challenge, err := m.RefreshPasswordChangeCaptcha(r.Context(), input.CaptchaID)
	if errors.Is(err, ErrUnauthorized) {
		server.WriteError(w, r, http.StatusUnauthorized, ErrUnauthorized)
		return
	}
	if errors.Is(err, ErrPointCaptchaNotFound) {
		server.WriteError(w, r, http.StatusBadRequest, apperror.CaptchaExpired)
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "refresh password change captcha failed: "+err.Error(), "operation", "refresh_password_change_captcha", "outcome", "failure", "error", err)
		server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
		return
	}
	server.WriteOK(w, challenge)
}

func (m *Module) refreshLoginCaptcha(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input LoginPointCaptchaInput
	if err := server.DecodeJSON(w, r, &input, server.BodyAuthChallenge); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidBody)
		return
	}
	if input.Username != "" {
		if input.CaptchaID != "" {
			server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidBody)
			return
		}
		verification, err := m.LoginVerification(r.Context(), input.Username)
		if err != nil {
			writeEmailError(w, r, err, nil)
			return
		}
		server.WriteOK(w, verification)
		return
	}
	pointCaptchaChallenge, err := m.captcha.RefreshChallenge(r.Context(), input.CaptchaID)
	if errors.Is(err, ErrPointCaptchaNotFound) {
		server.WriteError(w, r, http.StatusBadRequest, apperror.CaptchaExpired)
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "refresh point captcha failed: "+err.Error(), "operation", "refresh_point_captcha", "outcome", "failure", "error", err)
		server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
		return
	}
	server.WriteOK(w, pointCaptchaChallenge)
}
