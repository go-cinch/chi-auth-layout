package mailtemplate

import (
	"errors"
	"github.com/go-chi/chi/v5"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/auditctx"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/server"
	"{{ .Computed.module_name_final }}/internal/modules"
)

var _ modules.HTTPModule = (*Module)(nil)
var _ modules.IdempotentHTTPModule = (*Module)(nil)

func (*Module) Name() string { return "/mail-template" }

func (*Module) Idempotent() bool { return true }

func (m *Module) HTTP() http.Handler {
	r := chi.NewRouter()
	server.RecordHTTP(r, m)
	r.Get("/", m.list)
	r.Post("/", m.create)
	r.Get("/{id}", m.get)
	r.Patch("/{id}", m.update)
	r.Delete("/{id}", m.remove)
	r.Post("/{id}/publish", m.publish)
	r.Post("/{id}/test-send", m.testSend)
	r.Get("/{id}/version", m.versions)
	r.Get("/{id}/version/{version}", m.version)
	return r
}

func (m *Module) get(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	if err != nil || id <= 0 {
		server.WriteError(w, r, http.StatusBadRequest, ErrInvalid)
		return
	}
	value, err := m.Get(r.Context(), id)
	if writeFailure(w, r, err) {
		return
	}
	server.WriteOK(w, value)
}

func (m *Module) versions(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	if err != nil || id <= 0 {
		server.WriteError(w, r, http.StatusBadRequest, ErrInvalid)
		return
	}
	value, err := m.Versions(r.Context(), id)
	if writeFailure(w, r, err) {
		return
	}
	server.WriteOK(w, value)
}

func (m *Module) version(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	v, versionErr := strconv.ParseInt(chi.URLParam(r, "version"), 10, 64)

	if err != nil || id <= 0 {
		server.WriteError(w, r, http.StatusBadRequest, ErrInvalid)
		return
	}
	if versionErr != nil || v <= 0 {
		server.WriteError(w, r, http.StatusBadRequest, ErrInvalid)
		return
	}
	value, err := m.GetVersion(r.Context(), id, v)
	if writeFailure(w, r, err) {
		return
	}
	server.WriteOK(w, value)
}

func (m *Module) create(w http.ResponseWriter, r *http.Request) {
	var input CreateInput
	if err := server.DecodeJSON(w, r, &input, server.BodyBusiness); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, err)
		return
	}
	value, err := m.Create(r.Context(), input)
	if writeFailure(w, r, err) {
		return
	}
	auditctx.ResourceOperation(r.Context(), "create", strconv.FormatInt(value.ID, 10))
	server.WriteOK(w, value)
}

func (m *Module) update(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	if err != nil || id <= 0 {
		server.WriteError(w, r, http.StatusBadRequest, ErrInvalid)
		return
	}
	var input UpdateInput
	if err := server.DecodeJSON(w, r, &input, server.BodyBusiness); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, err)
		return
	}
	ctx := withStepUpHeaders(
		r.Context(),
		r.Header.Values(authn.TOTPCodeHeader),
		r.Header.Values(authn.StepUpChallengeHeader),
		r.Header.Values(authn.StepUpCredentialHeader),
	)
	value, err := m.Update(ctx, id, input)
	if writeFailure(w, r, err) {
		return
	}
	server.WriteOK(w, value)
}

func (m *Module) publish(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	if err != nil || id <= 0 {
		server.WriteError(w, r, http.StatusBadRequest, ErrInvalid)
		return
	}
	var input PublishInput
	if err := server.DecodeJSON(w, r, &input, server.BodyBusiness); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, err)
		return
	}
	value, err := m.Publish(r.Context(), id, input)
	if writeFailure(w, r, err) {
		return
	}
	server.WriteOK(w, value)
}

func (m *Module) remove(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	if err != nil || id <= 0 {
		server.WriteError(w, r, http.StatusBadRequest, ErrInvalid)
		return
	}
	if writeFailure(w, r, m.Delete(r.Context(), id)) {
		return
	}
	server.WriteOK(w)
}

func (m *Module) list(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidQuery)
		return
	}
	var input ListInput
	for key, target := range map[string]**int32{"p": &input.P, "s": &input.S} {
		if values, ok := query[key]; ok {
			if len(values) != 1 {
				server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidQuery)
				return
			}
			value, err := strconv.ParseInt(values[0], 10, 32)
			if err != nil {
				server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidQuery)
				return
			}
			parsed := int32(value)
			*target = &parsed
		}
	}
	for key, target := range map[string]*string{"q": &input.Q, "category": &input.Category} {
		if values, ok := query[key]; ok {
			if len(values) != 1 {
				server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidQuery)
				return
			}
			*target = values[0]
		}
	}
	value, err := m.List(r.Context(), input)
	if writeFailure(w, r, err) {
		return
	}
	server.WriteOK(w, value)
}

func (m *Module) testSend(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	if err != nil || id <= 0 {
		server.WriteError(w, r, http.StatusBadRequest, ErrInvalid)
		return
	}
	var input TestSendInput
	if err := server.DecodeJSON(w, r, &input, server.BodyBusiness); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, err)
		return
	}
	if writeFailure(w, r, m.TestSend(r.Context(), id, input)) {
		return
	}
	server.WriteOK(w)
}

func writeFailure(w http.ResponseWriter, r *http.Request, err error) bool {
	if err == nil {
		return false
	}
	switch {
	case errors.Is(err, authn.ErrUnauthorized):
		server.WriteError(w, r, http.StatusUnauthorized, apperror.Unauthorized)
	case errors.Is(err, authn.ErrPermissionAdministrationRequired), errors.Is(err, authn.ErrPermissionGrantRequired):
		server.WriteError(w, r, http.StatusForbidden, err)
	case server.IsHTTPSecurityError(err):
		server.WriteHTTPSecurityError(w, r, err)
	case errors.Is(err, ErrEmailRequired):
		server.WriteError(w, r, http.StatusForbidden, err)
	case errors.Is(err, ErrNotFound):
		server.WriteError(w, r, http.StatusNotFound, err)
	case errors.Is(err, ErrConflict), errors.Is(err, ErrDuplicate):
		server.WriteError(w, r, http.StatusConflict, err)
	case errors.Is(err, ErrDeliveryUnavailable):
		server.WriteError(w, r, http.StatusServiceUnavailable, err)
	case errors.Is(err, ErrInvalid):
		server.WriteError(w, r, http.StatusBadRequest, err)
	default:
		slog.ErrorContext(r.Context(), "email template operation failed: "+err.Error(), "operation", "mail_template", "outcome", "failure", "error", err)
		server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
	}
	return true
}
