package auth

import (
	"errors"
	"net/http"
	"net/url"

	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/server"
)

func (m *Module) inspectEmailRecovery(w http.ResponseWriter, r *http.Request) {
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
	var input EmailRecoveryInspectInput
	if err := server.DecodeJSON(w, r, &input, server.BodyAuth); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidBody)
		return
	}
	result, err := m.InspectEmailRecovery(r.Context(), input.Token, client)
	if err != nil {
		writeEmailError(w, r, err, nil)
		return
	}
	server.WriteOK(w, result)
}

func (m *Module) confirmEmailRecovery(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if err := m.allowEmailRecoveryAttempt(r.Context(), server.RequestClientIP(r)); err != nil {
		writeEmailError(w, r, err, nil)
		return
	}
	var encrypted EncryptedLoginInput
	if err := server.DecodeJSON(w, r, &encrypted, server.BodyAuth); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidBody)
		return
	}
	input, err := m.credentials.OpenEmailRecovery(r.Context(), encrypted)
	if err != nil {
		writeEmailError(w, r, err, nil)
		return
	}
	result, err := m.ConfirmEmailRecovery(r.Context(), input)
	if err != nil {
		writeEmailError(w, r, err, nil)
		return
	}
	server.WriteOK(w, result)
}

func isEmailRecoveryConflictError(err error) bool {
	return errors.Is(err, ErrEmailRecoveryInvalid) ||
		errors.Is(err, ErrEmailRecoveryConflict) ||
		errors.Is(err, ErrEmailRecoveryAccountUnavailable)
}
