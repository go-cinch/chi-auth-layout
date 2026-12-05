package auth

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/go-chi/chi/v5"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/server"
	"{{ .Computed.module_name_final }}/internal/modules"
	"{{ .Computed.module_name_final }}/internal/modules/dictionary"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

var _ modules.HTTPAuthenticationPolicy = (*Module)(nil)
var _ modules.HTTPSensitiveTargetPolicy = (*Module)(nil)
var _ modules.HTTPModule = (*Module)(nil)
var _ modules.ConfigurableHTTPModule = (*Module)(nil)
var _ modules.HTTPPermissionAuthorizer = (*Module)(nil)
var _ modules.AnonymousHTTPModule = (*Module)(nil)

func (m *Module) Name() string { return m.httpPath }

func (*Module) HTTPPathConfig() string { return "auth.path" }

func (*Module) PermissionEndpoint() string { return "/permission" }

const (
	permissionHeaderMethod   = "X-Original-Method"
	permissionHeaderURI      = "X-Original-URI"
	permissionHeaderPath     = "X-Permission-URI"
	permissionHeaderResource = "X-Original-Resource"
	permissionResponseCode   = "X-Code"
)

// SystemProperties contains deployment settings that anonymous clients may display.
type SystemProperties struct {
	RegistrationEnabled bool                                `json:"registration_enabled"`
	UIPreferences       map[string]dictionary.UIPreferences `json:"ui_preferences,omitempty"`
	DefaultLocale       string                              `json:"default_locale"`
	Locales             []localization.Language             `json:"locales"`
	EmailEnabled        bool                                `json:"email_enabled"`
	TOTPEnabled         bool                                `json:"totp_enabled"`
}

func (m *Module) systemProperties(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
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
	var ui map[string]dictionary.UIPreferences
	if client != "" {
		defaults, err := m.uiDefaults(r.Context(), client)
		if err != nil {
			server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
			return
		}
		ui = map[string]dictionary.UIPreferences{client: defaults}
	}
	catalog := m.catalogSource.PublicCatalog("default_locale", "locales")
	locales := make([]localization.Language, 0, len(catalog.Locales))
	for _, locale := range catalog.Locales {
		if locale.Enabled {
			locales = append(locales, locale)
		}
	}
	server.WriteOK(w, SystemProperties{
		RegistrationEnabled: m.registrationEnabled,
		UIPreferences:       ui,
		DefaultLocale:       catalog.DefaultLocale, Locales: locales,
		EmailEnabled: m.emailCodes != nil && m.emailCodes.sender.Ready(),
		TOTPEnabled:  m.totpEnabled(),
	})
}

func (m *Module) timezoneOptions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	value, err := m.TimezoneOptions(r.Context())
	if err != nil {
		server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
		return
	}
	server.WriteOK(w, value)
}

func PermissionTargetFromRequest(r *http.Request) PermissionTarget {
	requestPath := strings.TrimSpace(r.Header.Get(permissionHeaderPath))
	if requestPath == "" {
		requestPath = strings.TrimSpace(r.Header.Get(permissionHeaderURI))
	}
	return normalizePermissionTarget(PermissionTarget{
		Method:   r.Header.Get(permissionHeaderMethod),
		Path:     requestPath,
		Resource: r.Header.Get(permissionHeaderResource),
	})
}

func (m *Module) AllowAnonymousHTTP(r *http.Request) bool {
	if r.Method != http.MethodGet || r.URL.Path != m.Name()+m.PermissionEndpoint() {
		return false
	}
	target := PermissionTargetFromRequest(r)
	if target.Resource != "" || target.Method == "" || !strings.HasPrefix(target.Path, "/") || strings.HasPrefix(target.Path, "//") {
		return false
	}
	parsed, err := url.ParseRequestURI(target.Path)
	if err != nil {
		return false
	}
	requestPath := path.Clean(parsed.Path)
	return target.Method == http.MethodHead || target.Method == http.MethodOptions ||
		strings.Contains(requestPath, "/pub/") || strings.HasSuffix(requestPath, "/pub")
}

func (m *Module) HTTP() http.Handler {
	r := chi.NewRouter()
	server.RecordHTTP(r, m)
	if m.emailCodes != nil && m.emailCodes.sentQueue != nil {
		r.Get("/pub/testing/email-queue", m.sentEmails)
	}
	r.Get("/pub/i18n", m.localization)
	r.Get("/pub/opt", m.systemProperties)
	r.Get("/pub/timezones", m.timezoneOptions)
	r.Get("/pub/status", m.publicStatus)
	r.Get("/status", m.status)
	r.Get("/pub/register/username", m.usernameAvailability)
	r.Post("/pub/challenge", m.publicChallenge)
	r.Post("/pub/register", m.register)
	r.Post("/pub/slider/challenge", m.sliderChallenge)
	r.Post("/pub/slider/verify", m.verifySlider)
	r.Get("/pub/login/verification", m.loginVerification)
	r.Post("/pub/captcha", m.refreshLoginCaptcha)
	r.Post("/pub/captcha/verify", m.verifyLoginCaptcha)
	r.Post("/pub/login/email-code", m.sendLoginEmailCode)
	r.Post("/pub/totp/reset/email-code", m.sendResetCode)
	r.Post("/pub/totp/reset/confirm", m.confirmEmailReset)
	r.Post("/email/code", m.sendBindEmailCode)
	r.Post("/email/sensitive-code", m.sendSensitiveCode)
	r.Post("/email/bind", m.bindEmail)
	r.Get("/email/unbind/status", m.unlinkStatus)
	r.Post("/email/unbind/request", m.requestUnlink)
	r.Post("/email/unbind", m.verifyUnlink)
	r.Post("/pub/email/unbind", m.confirmUnlink)
	r.Post("/pub/login", m.login)
	r.Post("/pub/refresh", m.refresh)
	r.Post("/pub/logout", m.logout)
	r.Get("/permission", m.checkPermission)
	r.Post("/logout", m.logout)
	r.Post("/challenge", m.passwordChangeChallenge)
	r.Post("/captcha", m.refreshPasswordChangeCaptcha)
	r.Post("/captcha/verify", m.verifyPasswordChangeCaptcha)
	r.Patch("/change/pwd", m.changePassword)
	r.Patch("/reset/pwd", m.resetPassword)
	r.Get("/totp", m.totpStatus)
	r.Post("/totp/challenge", m.totpChallenge)
	r.Post("/totp/setup", m.totpSetup)
	r.Post("/totp/confirm", m.totpConfirm)
	r.Post("/totp/test", m.totpTest)
	r.Post("/totp/recovery/email-code", m.sendAccountResetCode)
	r.Post("/totp/recovery/confirm", m.confirmAccountReset)
	r.Post("/totp/reset/{id}", m.totpReset)
	r.Get("/pub/login/email-code/status", m.loginEmailCodeStatus)
	r.Get("/email/code/status", m.bindEmailCodeStatus)
	r.Get("/info", m.info)
	r.Patch("/info", m.updateInfo)
	return r
}

func (m *Module) checkPermission(w http.ResponseWriter, r *http.Request) {
	if m.AllowAnonymousHTTP(r) {
		server.WriteOK(w)
		return
	}
	identity, allowed, err := m.CheckPermission(r.Context(), PermissionTargetFromRequest(r))
	if errors.Is(err, ErrEmailBindingRequired) || errors.Is(err, ErrTOTPEnrollmentRequired) {
		server.WriteHTTPSecurityError(w, r, err)
		return
	}
	if errors.Is(err, authn.ErrPasswordResetRequired) {
		server.WriteError(w, r, http.StatusForbidden, err)
		return
	}
	if errors.Is(err, ErrUnauthorized) {
		server.WriteError(w, r, http.StatusUnauthorized, ErrUnauthorized)
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "check permission failed: "+err.Error(), "operation", "check_permission", "outcome", "failure", "error", err)
		server.WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
		return
	}
	if !allowed {
		server.WriteError(w, r, http.StatusForbidden, apperror.Forbidden)
		return
	}
	target := PermissionTargetFromRequest(r)
	if err := m.checkEmailTarget(r.Context(), target.Method, target.Path); err != nil {
		server.WriteHTTPSecurityError(w, r, err)
		return
	}
	if target.Resource == "" {
		if err := m.checkSensitiveRequest(r, target.Method, target.Path); err != nil {
			server.WriteHTTPSecurityError(w, r, err)
			return
		}
	}
	w.Header().Set(permissionResponseCode, identity.Code)
	server.WriteOK(w)
}
