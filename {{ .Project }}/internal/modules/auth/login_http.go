package auth

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/auditctx"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/server"
)

type RefreshTokenInput struct {
	RefreshToken string `json:"refresh_token"`
}

type LoginFailureResponse struct {
	ErrorCode       string                 `json:"error_code"`
	Msg             string                 `json:"msg"`
	CaptchaRequired bool                   `json:"captcha_required"`
	Captcha         *PointCaptchaChallenge `json:"captcha,omitempty"`
}

func (m *Module) loginVerification(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidQuery)
		return
	}
	usernames, provided := query["username"]
	if !provided || len(usernames) != 1 {
		server.WriteError(w, r, http.StatusBadRequest, apperror.UsernameQuery)
		return
	}
	verification, err := m.LoginVerification(r.Context(), usernames[0])
	if errors.Is(err, ErrInvalid) {
		server.WriteError(w, r, http.StatusBadRequest, ErrInvalid)
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "check login verification failed: "+err.Error(), "operation", "check_login_verification", "outcome", "failure", "error", err)
		server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
		return
	}
	server.WriteOK(w, verification)
}

func (m *Module) login(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ticket := strings.TrimSpace(r.Header.Get(authn.MFATicketHeader))
	recoveryHeaders := r.Header.Values(authn.RecoveryCodeHeader)
	if len(recoveryHeaders) > 0 {
		auditctx.AlsoRecordUserOperation(r.Context(), "recover_totp_recovery_code")
	}
	if len(recoveryHeaders) > 0 && (len(recoveryHeaders) != 1 || ticket == "" || len(r.Header.Values(authn.MFATicketHeader)) != 1 || len(r.Header.Values(authn.TOTPCodeHeader)) > 0) {
		writeVerificationError(w, r, ErrVerificationInvalid)
		return
	}
	if ticket != "" {
		m.continueMFALogin(w, r, ticket, recoveryHeaders)
		return
	}

	var encrypted EncryptedLoginInput
	if err := server.DecodeJSON(w, r, &encrypted, server.BodyAuth); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidBody)
		return
	}
	input, err := m.credentials.Open(r.Context(), encrypted)
	if errors.Is(err, ErrInvalidCredential) {
		server.WriteError(w, r, http.StatusBadRequest, ErrInvalidCredential)
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "decrypt login credential failed: "+err.Error(), "operation", "decrypt_login_credential", "outcome", "failure", "error", err)
		server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
		return
	}
	auditctx.Identity(r.Context(), 0, strings.TrimSpace(input.Username))
	loginResult, err := m.Login(r.Context(), input)
	if err != nil {
		auditctx.Error(r.Context(), apperror.Code(err))
		m.writeLoginError(w, r, input.Username, err)
		return
	}
	if loginResult.MFARequired {
		m.writeLoginMFAResponse(w, r, loginResult)
		return
	}
	writeLoginHeaders(w)
	server.WriteOK(w, loginResult)
}

func (m *Module) continueMFALogin(w http.ResponseWriter, r *http.Request, ticket string, recoveryHeaders []string) {
	var continuation *EncryptedLoginInput
	if err := server.DecodeJSON(w, r, &continuation, server.BodyAuth); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, err)
		return
	}
	if continuation == nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidBody)
		return
	}
	var (
		result *LoginResult
		err    error
	)
	if len(recoveryHeaders) > 0 {
		var password string
		if continuation.ChallengeID != "" || continuation.Credential != "" {
			credential, openErr := m.credentials.Open(r.Context(), *continuation)
			if openErr != nil || credential.Method == "email_code" {
				writeEmailError(w, r, ErrInvalidCredential, nil)
				return
			}
			password = credential.Password
		}
		result, err = m.RecoverTOTPLogin(r.Context(), ticket, recoveryHeaders[0], password)
	} else {
		if continuation.ChallengeID != "" || continuation.Credential != "" {
			writeEmailError(w, r, ErrInvalidCredential, nil)
			return
		}
		result, err = m.CompleteTOTPLogin(r.Context(), ticket, r.Header.Get(authn.TOTPCodeHeader))
	}
	if err != nil {
		writeVerificationError(w, r, err)
		return
	}
	writeLoginHeaders(w)
	server.WriteOK(w, result)
}

func (m *Module) writeLoginError(w http.ResponseWriter, r *http.Request, username string, err error) {
	switch {
	case errors.Is(err, ErrEmailInvalid), errors.Is(err, ErrEmailUnavailable):
		writeEmailError(w, r, err, nil)
	case errors.Is(err, ErrSliderCaptchaRequired):
		server.WriteError(w, r, http.StatusBadRequest, ErrSliderCaptchaRequired)
	case errors.Is(err, ErrInvalid):
		server.WriteError(w, r, http.StatusBadRequest, ErrInvalid)
	case errors.Is(err, ErrLoginFailed), errors.Is(err, ErrPointCaptchaRequired):
		if !requiresPointCaptcha(err) {
			server.WriteJSON(w, http.StatusUnauthorized, LoginFailureResponse{ErrorCode: apperror.Code(err), Msg: server.ErrorMessage(r, err)})
			return
		}
		captcha, challengeErr := m.captcha.NewChallenge(r.Context(), username)
		if challengeErr != nil {
			slog.ErrorContext(r.Context(), "create point captcha failed: "+challengeErr.Error(), "operation", "create_point_captcha", "outcome", "failure", "error", challengeErr)
			server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
			return
		}
		server.WriteJSON(w, http.StatusUnauthorized, LoginFailureResponse{
			ErrorCode: apperror.Code(err), Msg: server.ErrorMessage(r, err), CaptchaRequired: true, Captcha: captcha,
		})
	case errors.Is(err, ErrPendingApproval), errors.Is(err, ErrLocked):
		server.WriteError(w, r, http.StatusForbidden, err)
	default:
		slog.ErrorContext(r.Context(), "login failed: "+err.Error(), "operation", "login", "outcome", "failure", "error", err)
		server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
	}
}

func (m *Module) writeLoginMFAResponse(w http.ResponseWriter, r *http.Request, loginResult *LoginResult) {
	if code := strings.TrimSpace(r.Header.Get(authn.TOTPCodeHeader)); code != "" {
		verified, verifyErr := m.CompleteTOTPLogin(r.Context(), loginResult.MFATicket, code)
		if verifyErr == nil {
			writeLoginHeaders(w)
			server.WriteOK(w, verified)
			return
		}
		w.Header().Set(authn.MFATicketHeader, loginResult.MFATicket)
		w.Header().Set(authn.MFAExpiresAtHeader, strconv.FormatInt(loginResult.ExpiredAt, 10))
		writeVerificationError(w, r, verifyErr)
		return
	}
	w.Header().Set(authn.MFATicketHeader, loginResult.MFATicket)
	w.Header().Set(authn.MFAExpiresAtHeader, strconv.FormatInt(loginResult.ExpiredAt, 10))
	writeVerificationError(w, r, ErrLoginMFARequired)
}

func (m *Module) refresh(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input RefreshTokenInput
	if err := server.DecodeJSON(w, r, &input, server.BodyAuthVerification); err != nil || strings.TrimSpace(input.RefreshToken) == "" {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidBody)
		return
	}
	refreshResult, err := m.Refresh(r.Context(), input.RefreshToken)
	if errors.Is(err, ErrUnauthorized) {
		server.WriteError(w, r, http.StatusUnauthorized, ErrUnauthorized)
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "refresh login failed: "+err.Error(), "operation", "refresh_login", "outcome", "failure", "error", err)
		server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
		return
	}
	writeLoginHeaders(w)
	server.WriteOK(w, refreshResult)
}

func (m *Module) logout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input RefreshTokenInput
	if err := server.DecodeJSON(w, r, &input, server.BodyAuthVerification); err != nil || strings.TrimSpace(input.RefreshToken) == "" {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidBody)
		return
	}
	if err := m.Logout(r.Context(), input.RefreshToken); err != nil {
		slog.ErrorContext(r.Context(), "logout failed: "+err.Error(), "operation", "logout", "outcome", "failure", "error", err)
		server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
		return
	}
	server.WriteOK(w)
}

// Session restrictions are read through GET /status?purpose=onboarding&f=requirements.
// Session responses contain tokens only and are never cacheable.
func writeLoginHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
}
