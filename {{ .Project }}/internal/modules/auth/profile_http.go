package auth

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"

	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/common/server"
	"{{ .Computed.module_name_final }}/internal/modules/dictionary"
)

type SelfPreferences struct {
	OnboardingPreferences
	Language      *string                             `json:"language,omitempty"`
	Timezone      *string                             `json:"timezone,omitempty"`
	UIPreferences map[string]dictionary.UIPreferences `json:"ui_preferences,omitempty"`
}

func (p SelfPreferences) valid() bool {
	if p.UIPreferences != nil {
		return changedPreferenceClient(p.UIPreferences) != "" && p.Language == nil && p.Timezone == nil && !p.EmailBindingSkipped && !p.TOTPEnrollmentSkipped && !p.PasswordResetSkipped
	}
	if p.Language != nil || p.Timezone != nil {
		if p.EmailBindingSkipped || p.TOTPEnrollmentSkipped || p.PasswordResetSkipped {
			return false
		}
		return (p.Language != nil && *p.Language != "" && p.Timezone == nil) || (p.Timezone != nil && *p.Timezone != "" && p.Language == nil)
	}
	return p.OnboardingPreferences.valid()
}

type UpdateInfoInput struct {
	Metadata SelfPreferences `json:"metadata"`
}

func (m *Module) usernameAvailability(w http.ResponseWriter, r *http.Request) {
	if !m.registrationEnabled {
		server.WriteError(w, r, http.StatusNotFound, apperror.NotFound)
		return
	}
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
	availability, err := m.UsernameAvailability(r.Context(), usernames[0])
	if errors.Is(err, ErrInvalidRegistration) {
		server.WriteError(w, r, http.StatusBadRequest, ErrInvalidRegistration)
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "check username availability failed: "+err.Error(), "operation", "check_username_availability", "outcome", "failure", "error", err)
		server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
		return
	}
	server.WriteOK(w, availability)
}

func (m *Module) register(w http.ResponseWriter, r *http.Request) {
	if !m.registrationEnabled {
		server.WriteError(w, r, http.StatusNotFound, apperror.NotFound)
		return
	}
	var encrypted EncryptedRegisterInput
	if err := server.DecodeJSON(w, r, &encrypted, server.BodyAuth); err != nil {
		server.WriteJSON(w, http.StatusBadRequest, PasswordChangeFailureResponse{ErrorCode: apperror.Code(err), Msg: server.ErrorMessage(r, err)})
		return
	}
	input, err := m.credentials.OpenRegistration(r.Context(), encrypted)
	if errors.Is(err, ErrInvalidRegistrationCredential) {
		server.WriteError(w, r, http.StatusBadRequest, ErrInvalidRegistrationCredential)
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "decrypt registration credential failed: "+err.Error(), "operation", "decrypt_registration_credential", "outcome", "failure", "error", err)
		server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
		return
	}
	if err := m.sliderCaptcha.ConsumeProof(r.Context(), sliderCaptchaPurposeRegister, input.Username, input.SliderProof); errors.Is(err, ErrSliderCaptchaRequired) {
		server.WriteError(w, r, http.StatusBadRequest, ErrSliderCaptchaRequired)
		return
	} else if err != nil {
		slog.ErrorContext(r.Context(), "consume registration slider proof failed: "+err.Error(), "operation", "consume_registration_slider_proof", "outcome", "failure", "error", err)
		server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
		return
	}
	if err := m.Register(r.Context(), input); errors.Is(err, ErrInvalidRegistration) {
		server.WriteError(w, r, http.StatusBadRequest, ErrInvalidRegistration)
		return
	} else if errors.Is(err, ErrUsernameExists) {
		server.WriteError(w, r, http.StatusConflict, ErrUsernameExists)
		return
	} else if err != nil {
		slog.ErrorContext(r.Context(), "register user failed: "+err.Error(), "operation", "register_user", "outcome", "failure", "error", err)
		server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
		return
	}
	server.WriteOK(w)
}

func (m *Module) updateInfo(w http.ResponseWriter, r *http.Request) {
	var input UpdateInfoInput
	if err := server.DecodeJSON(w, r, &input, server.BodyBusiness); err != nil || !input.Metadata.valid() {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidBody)
		return
	}
	if input.Metadata.UIPreferences != nil {
		result, err := m.UpdateUIPreferences(r.Context(), input.Metadata.UIPreferences)
		if errors.Is(err, ErrInvalid) {
			server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidBody)
			return
		}
		if err != nil {
			writeEmailError(w, r, err, nil)
			return
		}
		server.WriteOK(w, result)
		return
	}
	var err error
	if input.Metadata.Language != nil {
		err = m.UpdateLanguage(r.Context(), *input.Metadata.Language)
	} else if input.Metadata.Timezone != nil {
		err = m.UpdateTimezone(r.Context(), *input.Metadata.Timezone)
	} else {
		err = m.SkipOnboarding(r.Context(), input.Metadata.OnboardingPreferences)
	}
	if errors.Is(err, ErrInvalid) {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidBody)
		return
	}
	if err != nil {
		writeEmailError(w, r, err, nil)
		return
	}
	server.WriteOK(w)
}

func (m *Module) info(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidQuery)
		return
	}
	for key := range query {
		if key != "f" && key != "ui" {
			server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidQuery)
			return
		}
	}
	fields, err := report.ParseFields(query, infoFields...)
	if err != nil {
		server.WriteError(w, r, http.StatusBadRequest, err)
		return
	}
	client, err := preferenceClient(query)
	if err != nil || (client != "" && (fields == nil || !fields.Has("ui_preferences"))) {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidQuery)
		return
	}
	info, err := m.InfoSelected(r.Context(), authn.PermissionScope(r.Context()), fields, client)
	if errors.Is(err, ErrInvalid) {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidQuery)
		return
	}
	if errors.Is(err, ErrInfoScopeInvalid) {
		server.WriteError(w, r, http.StatusBadRequest, err)
		return
	}
	if errors.Is(err, ErrUnauthorized) {
		server.WriteError(w, r, http.StatusUnauthorized, ErrUnauthorized)
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "get current user failed: "+err.Error(), "operation", "get_current_user", "outcome", "failure", "error", err)
		server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
		return
	}
	server.WriteOK(w, info)
}
