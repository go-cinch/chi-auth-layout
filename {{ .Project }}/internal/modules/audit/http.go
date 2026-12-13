package audit

import (
	"encoding/csv"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/auditctx"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/config"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/common/server"
	"{{ .Computed.module_name_final }}/internal/modules"
	"{{ .Computed.module_name_final }}/internal/modules/auth"

	"github.com/go-chi/chi/v5"
)

var _ modules.HTTPModule = (*Module)(nil)
var _ modules.HTTPAuditRecorder = (*Module)(nil)

func (*Module) Name() string { return "/audit" }

func (m *Module) HTTP() http.Handler {
	r := chi.NewRouter()
	server.RecordHTTP(r, m)
	r.Get("/login", m.list)
	r.Get("/login/summary", m.summary)
	r.Get("/login/option", m.options)
	r.Get("/login/export", m.export)
	r.Get("/login/detail/{id}", m.get)
	r.Get("/operation", m.list)
	r.Get("/operation/summary", m.summary)
	r.Get("/operation/option", m.options)
	r.Get("/operation/export", m.export)
	r.Get("/operation/detail/{id}", m.get)
	r.Get("/self/login", m.listSelf)
	r.Get("/self/operation", m.listSelf)
	return r

}

func kind(r *http.Request) string {
	if strings.HasPrefix(r.URL.Path, "/audit/login") || strings.HasPrefix(r.URL.Path, "/audit/self/login") {
		return "login"
	}
	return "operation"
}

func parse(r *http.Request, settings config.AuditConfig) (Filter, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return Filter{}, ErrFilter
	}
	return parseQuery(r, query, settings)
}

func parseCommonQuery(r *http.Request, q url.Values, keys []string) (Filter, error) {
	f := Filter{Kind: kind(r)}
	for _, key := range keys {
		if v, ok := q[key]; ok && (len(v) != 1 || v[0] == "") {
			return f, ErrFilter
		}
	}
	f.IP = q.Get("ip")
	f.Path = q.Get("path")
	f.Sort = q.Get("sort")
	f.Query = q.Get("q")
	f.Module = q.Get("module")
	f.Result = q.Get("result")
	f.Timezone = q.Get("time_zone")
	for key, target := range map[string]**int64{"from": &f.From, "to": &f.To} {
		if v, ok := q[key]; ok {
			n, e := strconv.ParseInt(v[0], 10, 64)
			if e != nil || n < 0 {
				return f, ErrFilter
			}
			*target = &n
		}
	}
	for key, target := range map[string]**int32{"p": &f.Page, "s": &f.Size, "weekday": &f.Weekday, "hour": &f.Hour} {
		if v, ok := q[key]; ok {
			n, e := strconv.ParseInt(v[0], 10, 32)
			if e != nil {
				return f, ErrFilter
			}
			i := int32(n)
			*target = &i
		}
	}
	return f, nil
}

func parseQuery(r *http.Request, q url.Values, settings config.AuditConfig) (Filter, error) {
	f, err := parseCommonQuery(r, q, []string{"q", "module", "result", "from", "to", "time_zone", "p", "s", "weekday", "hour", "username", "user_id", "ip", "path", "sort"})
	if err != nil {
		return f, err
	}
	f.Username = q.Get("username")
	if v, ok := q["user_id"]; ok {
		n, e := strconv.ParseInt(v[0], 10, 64)
		if e != nil || n < 0 {
			return f, ErrFilter
		}
		f.UserID = &n
	}
	return normalize(f, settings)
}

func parseSelfQuery(r *http.Request, q url.Values, settings config.AuditConfig) (Filter, error) {
	for key := range q {
		if key == "username" || key == "user_id" {
			return Filter{}, ErrFilter
		}
	}
	f, err := parseCommonQuery(r, q, []string{"q", "module", "result", "from", "to", "time_zone", "p", "s", "weekday", "hour", "ip", "path", "sort"})
	if err != nil {
		return f, err
	}
	return normalize(f, settings)
}

func replyError(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusInternalServerError
	var public error = apperror.Internal
	switch {
	case errors.Is(err, ErrFilter), errors.Is(err, ErrExportLimit):
		status = http.StatusBadRequest
		public = err
	case errors.Is(err, ErrNotFound):
		status = http.StatusNotFound
		public = err
	default:
		slog.ErrorContext(r.Context(), "query audit events failed: "+err.Error(), "operation", "query_audit_events", "outcome", "failure", "error", err)
	}
	server.WriteError(w, r, status, public)
}

func (m *Module) list(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		replyError(w, r, ErrFilter)
		return
	}
	f, err := parseQuery(r, query, m.settings)
	if err != nil {
		replyError(w, r, err)
		return
	}
	f.Fields, err = report.ParseFields(query, listFields...)
	if err != nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidQuery)
		return
	}
	result, err := m.List(r.Context(), f)
	if err != nil {
		replyError(w, r, err)
		return
	}
	server.WriteOK(w, result)
}

func (m *Module) listSelf(w http.ResponseWriter, r *http.Request) {
	identity, ok := authn.FromContext(r.Context())
	if !ok || identity.UserID <= 0 {
		server.WriteError(w, r, http.StatusUnauthorized, apperror.Unauthorized)
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		replyError(w, r, ErrFilter)
		return
	}
	f, err := parseSelfQuery(r, query, m.settings)
	if err != nil {
		replyError(w, r, err)
		return
	}
	f.Fields, err = report.ParseFields(query, listFields...)
	if err != nil {
		server.WriteError(w, r, http.StatusBadRequest, apperror.InvalidQuery)
		return
	}
	result, err := m.ListSelf(r.Context(), identity.UserID, f)
	if err != nil {
		replyError(w, r, err)
		return
	}
	server.WriteOK(w, result)
}

func (m *Module) summary(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		replyError(w, r, ErrFilter)
		return
	}
	fields, err := report.ParseFields(query, "metrics", "trend", "heatmap", "modules", "accounts", "sources", "repeated_failures")
	if err != nil {
		replyError(w, r, ErrFilter)
		return
	}
	f, err := parseQuery(r, query, m.settings)
	if err != nil {
		replyError(w, r, err)
		return
	}
	result, err := m.Summary(r.Context(), f, fields...)
	if err != nil {
		replyError(w, r, err)
		return
	}
	server.WriteOK(w, result)
}

func (m *Module) options(w http.ResponseWriter, r *http.Request) {
	f, err := parse(r, m.settings)
	if err != nil {
		replyError(w, r, err)
		return
	}
	result, err := m.Options(r.Context(), f)
	if err != nil {
		replyError(w, r, err)
		return
	}
	server.WriteOK(w, result)
}

func (m *Module) get(w http.ResponseWriter, r *http.Request) {
	raw := chi.URLParam(r, "id")

	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		replyError(w, r, ErrFilter)
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		replyError(w, r, ErrFilter)
		return
	}
	fields, err := report.ParseFields(query, detailFields...)
	if err != nil {
		server.WriteError(w, r, http.StatusBadRequest, err)
		return
	}
	result, err := m.GetSelected(r.Context(), kind(r), id, fields)
	if err != nil {
		replyError(w, r, err)
		return
	}
	server.WriteOK(w, result)
}

func csvSafe(value string) string {
	trimmed := strings.TrimLeftFunc(value, unicode.IsSpace)
	if strings.HasPrefix(trimmed, "=") || strings.HasPrefix(trimmed, "+") || strings.HasPrefix(trimmed, "-") || strings.HasPrefix(trimmed, "@") {
		return "'" + value
	}
	return value
}

func (m *Module) export(w http.ResponseWriter, r *http.Request) {
	f, err := parse(r, m.settings)
	if err != nil {
		replyError(w, r, err)
		return
	}
	items, err := m.Export(r.Context(), f)
	if err != nil {
		replyError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="audit-`+f.Kind+`.csv"`)
	writer := csv.NewWriter(w)
	columns := []string{"id", "occurred_at_unix_ms", "username", "user_id", "module", "method", "path", "ip", "status", "duration_ms", "error_code", "trace_id"}
	if f.Kind == "login" {
		columns = append(columns, "outcome")
	}
	_ = writer.Write(columns)
	for _, e := range items {
		record := []string{strconv.FormatInt(e.ID, 10), strconv.FormatInt(e.OccurredAt, 10), csvSafe(e.Username), strconv.FormatInt(e.UserID, 10), e.Module, e.Method, csvSafe(e.Path), csvSafe(e.IP), strconv.Itoa(e.Status), strconv.FormatInt(e.DurationMS, 10), e.ErrorCode, csvSafe(e.TraceID)}
		if f.Kind == "login" {
			record = append(record, e.Outcome)
		}
		_ = writer.Write(record)
	}
	writer.Flush()
}

// AuditTarget keeps business scope and operation semantics in the owning capability.
func (m *Module) AuditTarget(method, path string) auditctx.Target {
	relative, authEndpoint := auth.RelativeAuthHTTPPath(path, m.authHTTPPath)
	if authEndpoint {
		path = "/auth" + relative
	}
	target := auditctx.Target{}
	if method != http.MethodPost && method != http.MethodPatch && method != http.MethodPut && method != http.MethodDelete {
		return target
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	switch parts[0] {
	case "user", "role", "action", "user-group", "dictionary", "metadata", "msg", "mail-template":
		target = auditctx.Target{Kind: "operation", Module: parts[0], ResourceType: parts[0]}
	case "auth":
		if !authEndpoint {
			return target
		}
		switch path {
		case "/auth/pub/login":
			if method == http.MethodPost {
				return auditctx.Target{Kind: "login", Module: "auth", Operation: "login", ResourceType: "session"}
			}
		case "/auth/totp/recovery/confirm", "/auth/pub/totp/reset/confirm":
			if method == http.MethodPost {
				operation := "reset_totp"
				if relative == "/pub/totp/reset/confirm" {
					operation = "recover_totp_email"
				}
				return auditctx.Target{Kind: "operation", Module: "auth", Operation: operation, ResourceType: "user", OmitPayload: true}
			}
		case "/auth/pub/login/email-code", "/auth/email/code", "/auth/email/change/code", "/auth/email/sensitive-code", "/auth/totp/recovery/email-code", "/auth/pub/totp/reset/email-code":
			if method != http.MethodPost {
				return target
			}
			var operation string
			switch relative {
			case "/pub/login/email-code":
				operation = "send_login_email_code"
			case "/email/code":
				operation = "send_bind_email_code"
			case "/email/change/code":
				operation = "send_change_email_code"
			case "/email/sensitive-code":
				operation = "send_sensitive_email_code"
			case "/totp/recovery/email-code":
				operation = "send_totp_recovery_code"
			case "/pub/totp/reset/email-code":
				operation = "send_totp_reset_code"
			}
			return auditctx.Target{Kind: "operation", Module: "auth", Operation: operation, ResourceType: "user", OmitPayload: true}
		case "/auth/email/bind", "/auth/email/change", "/auth/email/unbind/request", "/auth/email/unbind", "/auth/pub/email/unbind", "/auth/pub/email/recovery/confirm":
			if method != http.MethodPost {
				return target
			}
			operation := "unlink_email"
			switch relative {
			case "/email/bind":
				operation = "bind_email"
			case "/email/change":
				operation = "change_email"
			case "/email/unbind/request":
				operation = "request_email_unlink"
			case "/pub/email/unbind":
				operation = "confirm_email_unlink"
			case "/pub/email/recovery/confirm":
				operation = "confirm_email_recovery"
			}
			return auditctx.Target{Kind: "operation", Module: "auth", Operation: operation, ResourceType: "user", OmitPayload: true}
		case "/auth/info":
			if method == http.MethodPatch {
				target = auditctx.Target{Kind: "operation", Module: "auth", Operation: "update_profile", ResourceType: "user"}
			}
		case "/auth/pub/register":
			target = auditctx.Target{Kind: "operation", Module: "auth", Operation: "register", ResourceType: "user"}
		case "/auth/change/pwd":
			target = auditctx.Target{Kind: "operation", Module: "auth", Operation: "change_password", ResourceType: "user"}
		case "/auth/reset/pwd":
			target = auditctx.Target{Kind: "operation", Module: "auth", Operation: "reset_password", ResourceType: "user"}
		case "/auth/totp/confirm":
			target = auditctx.Target{Kind: "operation", Module: "auth", Operation: "bind_totp", ResourceType: "user"}
		case "/auth/pub/logout":
			if method != http.MethodPost {
				return target
			}
			target = auditctx.Target{Kind: "login", Module: "auth", Operation: "logout", ResourceType: "session", OmitPayload: true}
		}
	}
	if authEndpoint && strings.HasPrefix(path, "/auth/totp/reset/") {
		target = auditctx.Target{Kind: "operation", Module: "auth", Operation: "reset_totp", ResourceType: "user"}
	}
	if target.Kind == "" {
		return target
	}
	if method == http.MethodPost && len(parts) == 3 && parts[0] == "user" {
		switch parts[2] {
		case "lock", "unlock", "reset-password":
			target.ResourceID = parts[1]
			target.Operation = strings.ReplaceAll(parts[2], "-", "_")
			target.OmitPayload = parts[2] == "reset-password"
		}
	}
	if method == http.MethodPost && len(parts) == 3 && parts[0] == "mail-template" {
		switch parts[2] {
		case "publish", "test-send":
			target.ResourceID = parts[1]
			target.Operation = strings.ReplaceAll(parts[2], "-", "_")
		}
	}
	if target.Operation == "" {
		switch method {
		case http.MethodPost:
			target.Operation = "create"
		case http.MethodPatch, http.MethodPut:
			target.Operation = "update"
		case http.MethodDelete:
			target.Operation = "delete"
		}
	}
	if len(parts) > 1 {
		last := parts[len(parts)-1]
		if _, err := strconv.ParseInt(strings.Split(last, ",")[0], 10, 64); err == nil {
			target.ResourceID = last
		}
	}
	if parts[0] == "msg" && len(parts) > 1 && parts[1] == "inbox" {
		if method == http.MethodPatch {
			target.Operation = "read"
		}
		if method == http.MethodDelete {
			target.Operation = "delete_personal"
		}
		if path == "/msg/inbox/read-all" {
			target.Operation = "read_all"
		}
	}
	return target
}

func (m *Module) SetAuthHTTPPath(prefix string) { m.authHTTPPath = prefix }
