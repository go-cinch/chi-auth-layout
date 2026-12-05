package auth

import (
	"errors"
	"log/slog"
	"net/http"

	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/server"
)

const challengePurposePasswordChange = "password_change"

type PasswordChangeFailureResponse struct {
	ErrorCode       string                 `json:"error_code"`
	Msg             string                 `json:"msg"`
	CaptchaRequired bool                   `json:"captcha_required"`
	Captcha         *PointCaptchaChallenge `json:"captcha,omitempty"`
}

func (m *Module) passwordChangeChallenge(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input ChallengeInput
	if err := server.DecodeJSON(w, r, &input, server.BodyAuthChallenge); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidBody)
		return
	}
	challenge, err := m.AuthenticatedChallenge(r.Context(), input.Purpose)
	if err != nil {
		writeAuthenticatedChallengeError(w, r, err)
		return
	}
	server.WriteOK(w, challenge)
}

func writeAuthenticatedChallengeError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, apperror.PasswordPurpose):
		server.WriteError(w, r, http.StatusBadRequest, apperror.PasswordPurpose)
	case errors.Is(err, ErrUnauthorized):
		server.WriteError(w, r, http.StatusUnauthorized, ErrUnauthorized)
	case errors.Is(err, ErrTOTPEnrollmentRequired):
		server.WriteHTTPSecurityError(w, r, err)
	case errors.Is(err, authn.ErrPasswordResetRequired):
		server.WriteError(w, r, http.StatusForbidden, err)
	case errors.Is(err, ErrPasswordResetNotRequired):
		server.WriteError(w, r, http.StatusConflict, err)
	case errors.Is(err, ErrVerificationUnavailable):
		server.WriteError(w, r, http.StatusServiceUnavailable, err)
	default:
		slog.ErrorContext(r.Context(), "create password change challenge failed: "+err.Error(), "operation", "create_password_change_challenge", "outcome", "failure", "error", err)
		server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
	}
}

func (m *Module) changePassword(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var encrypted EncryptedPasswordChangeInput
	if err := server.DecodeJSON(w, r, &encrypted, server.BodyAuth); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidBody)
		return
	}
	input, err := m.OpenPasswordChange(r.Context(), encrypted)
	if errors.Is(err, ErrUnauthorized) {
		server.WriteError(w, r, http.StatusUnauthorized, ErrUnauthorized)
		return
	}
	if errors.Is(err, ErrInvalidPasswordCredential) {
		server.WriteJSON(w, http.StatusBadRequest, PasswordChangeFailureResponse{ErrorCode: apperror.Code(ErrInvalidPasswordCredential), Msg: server.ErrorMessage(r, ErrInvalidPasswordCredential)})
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "decrypt password change credential failed: "+err.Error(), "operation", "decrypt_password_change_credential", "outcome", "failure", "error", err)
		server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
		return
	}
	if err := m.ChangePassword(r.Context(), input); err != nil {
		m.writePasswordChangeError(w, r, err)
		return
	}
	server.WriteOK(w)
}

func (m *Module) writePasswordChangeError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrUnauthorized):
		server.WriteError(w, r, http.StatusUnauthorized, ErrUnauthorized)
	case errors.Is(err, ErrPasswordChangeLocked):
		server.WriteJSON(w, http.StatusForbidden, PasswordChangeFailureResponse{ErrorCode: apperror.Code(ErrPasswordChangeLocked), Msg: server.ErrorMessage(r, ErrPasswordChangeLocked)})
	case requiresPasswordChangeCaptcha(err):
		captcha, captchaErr := m.NewPasswordChangeCaptcha(r.Context())
		if captchaErr != nil {
			slog.ErrorContext(r.Context(), "create password change captcha failed: "+captchaErr.Error(), "operation", "create_password_change_captcha", "outcome", "failure", "error", captchaErr)
			server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
			return
		}
		server.WriteJSON(w, http.StatusBadRequest, PasswordChangeFailureResponse{
			ErrorCode: apperror.Code(err), Msg: server.ErrorMessage(r, err), CaptchaRequired: true, Captcha: captcha,
		})
	case errors.Is(err, ErrInvalidPasswordChange), errors.Is(err, ErrIncorrectPassword), errors.Is(err, ErrSamePassword), errors.Is(err, ErrPointCaptchaRequired):
		server.WriteJSON(w, http.StatusBadRequest, PasswordChangeFailureResponse{ErrorCode: apperror.Code(err), Msg: server.ErrorMessage(r, err)})
	default:
		slog.ErrorContext(r.Context(), "change current password failed: "+err.Error(), "operation", "change_current_password", "outcome", "failure", "error", err)
		server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
	}
}

func (m *Module) resetPassword(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var encrypted EncryptedPasswordResetInput
	if err := server.DecodeJSON(w, r, &encrypted, server.BodyAuth); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidBody)
		return
	}
	input, err := m.OpenPasswordReset(r.Context(), encrypted)
	var result *LoginResult
	if err == nil {
		result, err = m.ResetPassword(r.Context(), input)
	}
	switch {
	case errors.Is(err, ErrUnauthorized):
		server.WriteError(w, r, http.StatusUnauthorized, err)
	case errors.Is(err, ErrTOTPEnrollmentRequired):
		server.SetVerificationErrorHeaders(w, err)
		server.WriteError(w, r, http.StatusForbidden, err)
	case errors.Is(err, ErrPasswordResetNotRequired):
		server.WriteError(w, r, http.StatusConflict, err)
	case errors.Is(err, ErrInvalidPasswordCredential), errors.Is(err, ErrInvalidPasswordReset), errors.Is(err, ErrSamePassword):
		server.WriteError(w, r, http.StatusBadRequest, err)
	case err != nil:
		slog.ErrorContext(r.Context(), "reset current password failed: "+err.Error(), "operation", "reset_current_password", "outcome", "failure", "error", err)
		server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
	default:
		writeLoginHeaders(w)
		server.WriteOK(w, result)
	}
}
