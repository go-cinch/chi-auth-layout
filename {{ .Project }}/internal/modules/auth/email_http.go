package auth

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"time"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/auditctx"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/server"
)

type SensitiveEmailRequest struct {
	BrowserUUID string `json:"browser_uuid"`
}

func (m *Module) sendSensitiveCode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	identity, ok := authn.FromContext(r.Context())
	if !ok {
		writeEmailError(w, r, ErrUnauthorized, nil)
		return
	}
	if err := m.allowEnrollmentSensitive(r.Context(), identity); err != nil {
		writeEmailError(w, r, err, nil)
		return
	}
	if !m.sensitiveEmailEnabled() {
		writeEmailError(w, r, ErrEmailUnavailable, nil)
		return
	}
	var input SensitiveEmailRequest
	if err := server.DecodeJSON(w, r, &input, server.BodyAuth); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, err)
		return
	}
	email, err := m.sensitiveEmail(r.Context(), identity, false)
	if err != nil {
		writeEmailError(w, r, err, nil)
		return
	}
	if email == "" {
		writeEmailError(w, r, ErrVerificationInvalid, nil)
		return
	}
	state, err := m.emailCodes.Send(r.Context(), input.BrowserUUID, m.emailCodes.clientIP(r), "sensitive", identity.SessionID, email, identity.UserID, identity.CredentialVersion)
	if err != nil {
		writeEmailError(w, r, err, state)
		return
	}
	server.WriteOK(w, state)
}

type EmailCodeError struct {
	ErrorCode string `json:"error_code"`
	Msg       string `json:"msg"`
	*EmailCodeStatus
}

func writeEmailError(w http.ResponseWriter, r *http.Request, err error, state *EmailCodeStatus) {
	status := http.StatusBadRequest
	switch {
	case errors.Is(err, ErrEmailCooldown):
		status = http.StatusTooManyRequests
		if state != nil {
			now := state.ServerTime
			if now <= 0 {
				now = time.Now().UnixMilli()
			}
			w.Header().Set("Retry-After", strconv.FormatInt(max(1, (state.RetryAt-now+999)/1000), 10))
		}
	case errors.Is(err, ErrUnlinkThrottled), errors.Is(err, ErrEmailChangeThrottled), errors.Is(err, ErrVerificationRateLimited):
		status = http.StatusTooManyRequests
	case errors.Is(err, ErrUnlinkFactor), errors.Is(err, ErrUnlinkInvalid), errors.Is(err, ErrEmailNotBound), errors.Is(err, ErrEmailChangeTokenInvalid), isEmailRecoveryConflictError(err):
		status = http.StatusConflict
	case errors.Is(err, ErrVerificationInvalid), errors.Is(err, ErrIncorrectPassword), errors.Is(err, ErrSamePassword), errors.Is(err, ErrEmailSame), errors.Is(err, ErrInvalidPasswordReset):
		status = http.StatusBadRequest
	case errors.Is(err, ErrVerificationUnavailable), errors.Is(err, ErrEmailUnavailable), errors.Is(err, ErrEmailRecoveryUnavailable):
		status = http.StatusServiceUnavailable
	case errors.Is(err, ErrEmailOccupied):
		status = http.StatusConflict
	case errors.Is(err, ErrUnauthorized):
		status = http.StatusUnauthorized
	case errors.Is(err, ErrEmailBindingRequired), errors.Is(err, ErrPasswordVerificationRequired), errors.Is(err, ErrEmailChangePasswordDisallowed), errors.Is(err, ErrEmailChangeFrozen):
		status = http.StatusForbidden
	case errors.Is(err, authn.ErrPasswordResetRequired):
		server.WriteError(w, r, http.StatusForbidden, err)
		return
	case errors.Is(err, ErrTOTPEnrollmentRequired), errors.Is(err, ErrStepUpRequired):
		server.WriteHTTPSecurityError(w, r, err)
		return
	case errors.Is(err, ErrEmailInvalid), errors.Is(err, ErrInvalid), errors.Is(err, ErrEmailAddress), errors.Is(err, ErrInvalidCredential), errors.Is(err, ErrSliderCaptchaRequired):
	default:
		slog.ErrorContext(r.Context(), "email authentication failed", "operation", "email_authentication", "outcome", "failure", "error", err)
		err = apperror.Internal
		status = http.StatusInternalServerError
	}
	auditctx.Error(r.Context(), apperror.Code(err))
	server.WriteJSON(w, status, EmailCodeError{ErrorCode: apperror.Code(err), Msg: server.ErrorMessage(r, err), EmailCodeStatus: state})
}

func (m *Module) sendLoginEmailCode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if m.emailCodes == nil {
		writeEmailError(w, r, ErrEmailUnavailable, nil)
		return
	}
	var input EmailCodeInput
	if err := server.DecodeJSON(w, r, &input, server.BodyAuth); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, err)
		return
	}
	state, captcha, err := m.SendLoginEmailCode(r.Context(), input, m.emailCodes.clientIP(r))
	if errors.Is(err, ErrPointCaptchaRequired) {
		server.WriteJSON(w, http.StatusBadRequest, LoginFailureResponse{ErrorCode: apperror.Code(err), Msg: server.ErrorMessage(r, err), CaptchaRequired: true, Captcha: captcha})
		return
	}
	if err != nil {
		writeEmailError(w, r, err, state)
		return
	}
	server.WriteOK(w, state)
}

func (m *Module) sendBindEmailCode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if m.emailCodes == nil {
		writeEmailError(w, r, ErrEmailUnavailable, nil)
		return
	}
	if _, ok := authn.FromContext(r.Context()); !ok {
		writeEmailError(w, r, ErrUnauthorized, nil)
		return
	}
	var input EmailCodeInput
	if err := server.DecodeJSON(w, r, &input, server.BodyAuth); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, err)
		return
	}
	state, err := m.SendBindEmailCode(r.Context(), input, m.emailCodes.clientIP(r))
	if err != nil {
		writeEmailError(w, r, err, state)
		return
	}
	server.WriteOK(w, state)
}

func (m *Module) bindEmail(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	identity, ok := authn.FromContext(r.Context())
	if !ok {
		writeEmailError(w, r, ErrUnauthorized, nil)
		return
	}
	var encrypted EncryptedLoginInput
	if err := server.DecodeJSON(w, r, &encrypted, server.BodyAuth); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, err)
		return
	}
	input, err := m.credentials.OpenEmailBind(r.Context(), identity.UserID, encrypted)
	if err != nil {
		writeEmailError(w, r, err, nil)
		return
	}
	result, err := m.BindEmail(r.Context(), input)
	if err != nil {
		writeEmailError(w, r, err, nil)
		return
	}
	writeLoginHeaders(w)
	server.WriteOK(w, result)
}

func (m *Module) verifyEmailChange(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if _, ok := authn.FromContext(r.Context()); !ok {
		writeEmailError(w, r, ErrUnauthorized, nil)
		return
	}
	var input *EmailChangeVerifyInput
	if err := server.DecodeJSON(w, r, &input, server.BodyAuth); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, err)
		return
	}
	if input == nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidBody)
		return
	}
	result, err := m.VerifyEmailChange(
		r.Context(),
		*input,
		r.Header.Values(authn.TOTPCodeHeader),
		r.Header.Values(authn.StepUpChallengeHeader),
		r.Header.Values(authn.StepUpCredentialHeader),
	)
	if err != nil {
		writeEmailError(w, r, err, nil)
		return
	}
	server.WriteOK(w, result)
}

func (m *Module) sendChangeEmailCode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if m.emailCodes == nil {
		writeEmailError(w, r, ErrEmailUnavailable, nil)
		return
	}
	if _, ok := authn.FromContext(r.Context()); !ok {
		writeEmailError(w, r, ErrUnauthorized, nil)
		return
	}
	var input EmailChangeCodeInput
	if err := server.DecodeJSON(w, r, &input, server.BodyAuth); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, err)
		return
	}
	state, err := m.SendChangeEmailCode(r.Context(), input, m.emailCodes.clientIP(r))
	if err != nil {
		writeEmailError(w, r, err, state)
		return
	}
	server.WriteOK(w, state)
}

func (m *Module) changeEmail(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	identity, ok := authn.FromContext(r.Context())
	if !ok {
		writeEmailError(w, r, ErrUnauthorized, nil)
		return
	}
	var encrypted EncryptedLoginInput
	if err := server.DecodeJSON(w, r, &encrypted, server.BodyAuth); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, err)
		return
	}
	input, err := m.credentials.OpenEmailChange(r.Context(), identity.UserID, encrypted)
	if err != nil {
		writeEmailError(w, r, err, nil)
		return
	}
	result, err := m.ChangeEmail(r.Context(), input)
	if err != nil {
		writeEmailError(w, r, err, nil)
		return
	}
	writeLoginHeaders(w)
	server.WriteOK(w, result)
}

func (m *Module) requestUnlink(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	identity, ok := authn.FromContext(r.Context())
	if !ok {
		writeEmailError(w, r, ErrUnauthorized, nil)
		return
	}
	var input EmailUnlinkRequest
	if err := server.DecodeJSON(w, r, &input, server.BodyAuth); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, err)
		return
	}
	e := m.emailCodes
	if e == nil || e.config.UnlinkURL == "" {
		writeEmailError(w, r, ErrEmailUnavailable, nil)
		return
	}
	a, err := m.unlinkAccount(r.Context(), identity, false)
	if err != nil {
		writeEmailError(w, r, err, nil)
		return
	}
	if a.email == "" {
		writeEmailError(w, r, ErrUnlinkInvalid, nil)
		return
	}
	if a.frozen {
		writeEmailError(w, r, ErrEmailChangeFrozen, nil)
		return
	}
	state, err := e.Send(r.Context(), input.BrowserUUID, e.clientIP(r), "unlink", a.email, a.email, identity.UserID, identity.CredentialVersion)
	if err != nil {
		writeEmailError(w, r, err, state)
		return
	}
	server.WriteOK(w, state)
}

func (m *Module) verifyUnlink(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	identity, ok := authn.FromContext(r.Context())
	if !ok {
		writeEmailError(w, r, ErrUnauthorized, nil)
		return
	}
	var input *EmailUnlinkVerificationInput
	if err := server.DecodeJSON(w, r, &input, server.BodyAuth); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, err)
		return
	}
	if input == nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidBody)
		return
	}
	proof, err := m.credentials.openUnlink(r.Context(), identity.UserID, *input, r.Header.Values(authn.TOTPCodeHeader))
	if err == nil {
		err = m.verifyUnlinkProof(r.Context(), identity, proof)
	}
	if err != nil {
		writeEmailError(w, r, err, nil)
		return
	}
	server.WriteOK(w)
}

func (m *Module) inspectUnlink(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if err := m.allowEmailRecoveryAttempt(r.Context(), server.RequestClientIP(r)); err != nil {
		writeEmailError(w, r, err, nil)
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidQuery)
		return
	}
	client, err := preferenceClient(query)
	if err != nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidQuery)
		return
	}
	var input EmailUnlinkConfirmation
	if err := server.DecodeJSON(w, r, &input, server.BodyAuth); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidBody)
		return
	}
	result, err := m.InspectEmailUnlink(r.Context(), input.Token, client)
	if err != nil {
		writeEmailError(w, r, err, nil)
		return
	}
	server.WriteOK(w, result)
}

func (m *Module) confirmUnlink(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input EmailUnlinkConfirmation
	if err := server.DecodeJSON(w, r, &input, server.BodyAuth); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, err)
		return
	}
	result, err := m.confirmUnlinkToken(r.Context(), input.Token)
	if err != nil {
		writeEmailError(w, r, err, nil)
		return
	}
	server.WriteOK(w, result)
}

type EmailUnlinkRequest struct {
	BrowserUUID string `json:"browser_uuid"`
}

type EmailUnlinkConfirmation struct {
	Token string `json:"token"`
}
