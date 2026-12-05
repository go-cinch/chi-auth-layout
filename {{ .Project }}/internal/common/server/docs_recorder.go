//go:build docsrecord

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/modules"
)

const docsRecordMaxBody = 1 << 20

type docsRecord struct {
	Kind           string              `json:"kind,omitempty"`
	Tag            string              `json:"tag"`
	Module         string              `json:"module"`
	PathConfigKey  string              `json:"path_config_key,omitempty"`
	Public         bool                `json:"public,omitempty"`
	Idempotent     bool                `json:"idempotent,omitempty"`
	Method         string              `json:"method"`
	Path           string              `json:"path"`
	HandlerFunc    string              `json:"handler_func,omitempty"`
	HandlerFile    string              `json:"handler_file,omitempty"`
	HandlerLine    int                 `json:"handler_line,omitempty"`
	PathParams     map[string]string   `json:"path_params,omitempty"`
	Query          map[string][]string `json:"query,omitempty"`
	ReqHeaders     map[string]string   `json:"req_headers,omitempty"`
	HasBearer      bool                `json:"has_bearer,omitempty"`
	ReqCT          string              `json:"req_ct,omitempty"`
	ReqBody        string              `json:"req_body,omitempty"`
	ReqTypeSchema  map[string]any      `json:"req_type_schema,omitempty"`
	Status         int                 `json:"status,omitempty"`
	RespCT         string              `json:"resp_ct,omitempty"`
	RespHeaders    map[string]string   `json:"resp_headers,omitempty"`
	RespBody       string              `json:"resp_body,omitempty"`
	RespTypeSchema map[string]any      `json:"resp_type_schema,omitempty"`
}

type recordedMountKey struct{}
type responseCaptureKey struct{}

var (
	recordMu   sync.Mutex
	recordFile *os.File
	recordPath string
)

func docsRecordDir() string {
	return strings.TrimSpace(os.Getenv("DOCS_RECORD_DIR"))
}

func isTestingRoute(p string) bool {
	return strings.Contains(p, "/testing/") || strings.HasSuffix(p, "/testing")
}

func isPublicRoute(p string) bool {
	return strings.Contains(p, "/pub/") || strings.HasSuffix(p, "/pub") || p == "/healthz"
}

func appendDocsRecord(rec docsRecord) {
	dir := docsRecordDir()
	if dir == "" {
		return
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return
	}
	line = append(line, '\n')

	recordMu.Lock()
	defer recordMu.Unlock()

	target := filepath.Join(dir, fmt.Sprintf("rec-%d.jsonl", os.Getpid()))
	if recordFile == nil || recordPath != target {
		if recordFile != nil {
			_ = recordFile.Close()
			recordFile = nil
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return
		}
		f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return
		}
		recordFile = f
		recordPath = target
	}
	_, _ = recordFile.Write(line)
}

func wrapRecordedMount(prefix string, m modules.HTTPModule, next http.Handler) http.Handler {
	if docsRecordDir() == "" || m == nil {
		return next
	}
	pkgPath := modulePkgPath(m)
	if !strings.Contains(pkgPath, "/internal/modules/") {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := context.WithValue(r.Context(), recordedMountKey{}, prefix)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
	tag := pkgPath[strings.LastIndex(pkgPath, "/")+1:]
	pathConfigKey := modulePathConfigKey(m)
	public := isPublicModule(m)
	idempotent := isIdempotentModule(m)

	var (
		walkOnce    sync.Once
		innerRoutes chi.Routes
	)

	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		walkOnce.Do(func() {
			if routes, ok := m.HTTP().(chi.Routes); ok {
				innerRoutes = routes
				walkAndRecordRoutes(routes, m.Name(), tag, pathConfigKey, public, idempotent, nil)
			}
		})

		reqBody, reqCT := peekRequestBody(req)
		hasBearer := hasBearerHeader(req.Header)
		query := cloneQuery(req.URL.Query())

		rec := findResponseCapture(w, req)
		if rec == nil {
			rec = &responseCapture{ResponseWriter: w}
		}
		ctx := context.WithValue(req.Context(), recordedMountKey{}, prefix)
		ctx = context.WithValue(ctx, responseCaptureKey{}, rec)
		next.ServeHTTP(rec, req.WithContext(ctx))

		if rec.recorded || innerRoutes == nil {
			return
		}

		subPath := req.URL.Path
		if prefix != "" && prefix != "/" && strings.HasPrefix(subPath, prefix) {
			subPath = strings.TrimPrefix(subPath, prefix)
			if subPath == "" {
				subPath = "/"
			}
		}
		rctx := chi.NewRouteContext()
		if !innerRoutes.Match(rctx, req.Method, subPath) {
			return
		}
		pattern := rctx.RoutePattern()
		if pattern == "" || strings.Contains(pattern, "*") {
			return
		}
		fullPath := pattern
		if pathConfigKey == "" {
			fullPath = joinRecordedPath(m.Name(), pattern)
		}
		if fullPath == "" || isTestingRoute(fullPath) {
			return
		}
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		rec.recorded = true
		appendDocsRecord(docsRecord{
			Kind:           "traffic",
			Tag:            tag,
			Module:         m.Name(),
			PathConfigKey:  pathConfigKey,
			Public:         public,
			Idempotent:     idempotent,
			Method:         req.Method,
			Path:           fullPath,
			PathParams:     extractPathParams(rctx),
			Query:          query,
			HasBearer:      hasBearer,
			ReqCT:          reqCT,
			ReqBody:        reqBody,
			ReqTypeSchema:  rec.reqTypeSchema,
			Status:         status,
			RespCT:         mediaType(rec.Header().Get("Content-Type")),
			RespHeaders:    collectResponseHeaders(rec.Header()),
			RespBody:       rec.body.String(),
			RespTypeSchema: rec.respTypeSchema,
		})
	})
}

func recordedMountPrefix(ctx context.Context) (string, bool) {
	prefix, ok := ctx.Value(recordedMountKey{}).(string)
	return prefix, ok
}

// RecordModuleCatalog walks every module's chi router to guarantee 100% route discovery.
func RecordModuleCatalog(mounted ...modules.HTTPModule) {
	if docsRecordDir() == "" {
		return
	}
	var sensitive modules.HTTPSensitiveTargetPolicy
	for _, m := range mounted {
		if detector, ok := m.(modules.HTTPSensitiveTargetPolicy); ok {
			sensitive = detector
			break
		}
	}
	for _, m := range mounted {
		if m == nil {
			continue
		}
{{- if .Computed.enable_health_check_final }}
		if _, isHealth := m.(*Health); isHealth {
			appendDocsRecord(docsRecord{
				Kind:   "route",
				Tag:    "server",
				Module: "/healthz",
				Public: true,
				Method: http.MethodGet,
				Path:   "/healthz",
			})
			continue
		}
{{- end }}
		pkgPath := modulePkgPath(m)
		if !strings.Contains(pkgPath, "/internal/modules/") {
			continue
		}
		tag := pkgPath[strings.LastIndex(pkgPath, "/")+1:]
		pathConfigKey := modulePathConfigKey(m)
		public := isPublicModule(m)
		idempotent := isIdempotentModule(m)
		h := m.HTTP()
		if routes, ok := h.(chi.Routes); ok {
			walkAndRecordRoutes(routes, m.Name(), tag, pathConfigKey, public, idempotent, sensitive)
		}
	}
}

func walkAndRecordRoutes(routes chi.Routes, moduleName, tag, pathConfigKey string, public, idempotent bool, sensitive modules.HTTPSensitiveTargetPolicy) {
	_ = chi.Walk(routes, func(method, route string, handler http.Handler, _ ...func(http.Handler) http.Handler) error {
		if route == "" || strings.Contains(route, "*") {
			return nil
		}
		fullPath := route
		if pathConfigKey == "" {
			fullPath = joinRecordedPath(moduleName, route)
		}
		if isTestingRoute(fullPath) {
			return nil
		}
		handlerFunc, handlerFile, handlerLine := resolveHandlerLocation(handler)
		headers := routePolicyHeaders(method, fullPath, public, idempotent, sensitive)
		appendDocsRecord(docsRecord{
			Kind:          "route",
			Tag:           tag,
			Module:        moduleName,
			PathConfigKey: pathConfigKey,
			Public:        public,
			Idempotent:    idempotent,
			Method:        method,
			Path:          fullPath,
			HandlerFunc:   handlerFunc,
			HandlerFile:   handlerFile,
			HandlerLine:   handlerLine,
			ReqHeaders:    headers,
		})
		return nil
	})
}

func resolveHandlerLocation(h http.Handler) (string, string, int) {
	if h == nil {
		return "", "", 0
	}
	v := reflect.ValueOf(h)
	if v.Kind() != reflect.Func {
		return "", "", 0
	}
	fn := runtime.FuncForPC(v.Pointer())
	if fn == nil {
		return "", "", 0
	}
	file, line := fn.FileLine(fn.Entry())
	return fn.Name(), file, line
}

func routePolicyHeaders(method, fullPath string, public, idempotent bool, sensitive modules.HTTPSensitiveTargetPolicy) map[string]string {
	var headers map[string]string
	add := func(k, v string) {
		if headers == nil {
			headers = make(map[string]string)
		}
		headers[k] = v
	}
	if !public && !isPublicRoute(fullPath) {
		add(authn.PermissionScopeHeader, authn.DefaultPermissionScope)
	}
	if idempotent && method == http.MethodPost {
		add(IdempotencyHeader, "1")
	}
	if sensitive != nil && sensitive.SensitiveHTTPTarget(method, fullPath) {
		add(authn.TOTPCodeHeader, "1")
		add(authn.StepUpChallengeHeader, "1")
		add(authn.StepUpCredentialHeader, "1")
	}
	return headers
}

// RecordHTTP attaches the docs traffic and type recorder when compiled with -tags=docsrecord.
func RecordHTTP(r chi.Router, m modules.HTTPModule) {
	if docsRecordDir() == "" || r == nil || m == nil {
		return
	}
	pkgPath := modulePkgPath(m)
	if !strings.Contains(pkgPath, "/internal/modules/") {
		return
	}
	tag := pkgPath[strings.LastIndex(pkgPath, "/")+1:]
	pathConfigKey := modulePathConfigKey(m)
	public := isPublicModule(m)
	idempotent := isIdempotentModule(m)

	var walkOnce sync.Once

	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			walkOnce.Do(func() {
				if routes, ok := r.(chi.Routes); ok {
					walkAndRecordRoutes(routes, m.Name(), tag, pathConfigKey, public, idempotent, nil)
				}
			})

			reqBody, reqCT := peekRequestBody(req)
			hasBearer := hasBearerHeader(req.Header)
			query := cloneQuery(req.URL.Query())

			rec := findResponseCapture(w, req)
			if rec == nil {
				rec = &responseCapture{ResponseWriter: w}
			}
			reqWithRec := req.WithContext(context.WithValue(req.Context(), responseCaptureKey{}, rec))
			next.ServeHTTP(rec, reqWithRec)

			rctx := chi.RouteContext(reqWithRec.Context())
			if rctx == nil {
				return
			}
			pattern := rctx.RoutePattern()
			if pattern == "" || strings.Contains(pattern, "*") {
				return
			}

			fullPath := resolveRecordedPath(reqWithRec.Context(), m.Name(), pattern, pathConfigKey != "")
			if fullPath == "" || isTestingRoute(fullPath) {
				return
			}

			pathParams := extractPathParams(rctx)
			status := rec.status
			if status == 0 {
				status = http.StatusOK
			}
			rec.recorded = true

			appendDocsRecord(docsRecord{
				Kind:           "traffic",
				Tag:            tag,
				Module:         m.Name(),
				PathConfigKey:  pathConfigKey,
				Public:         public,
				Idempotent:     idempotent,
				Method:         req.Method,
				Path:           fullPath,
				PathParams:     pathParams,
				Query:          query,
				HasBearer:      hasBearer,
				ReqCT:          reqCT,
				ReqBody:        reqBody,
				ReqTypeSchema:  rec.reqTypeSchema,
				Status:         status,
				RespCT:         mediaType(rec.Header().Get("Content-Type")),
				RespHeaders:    collectResponseHeaders(rec.Header()),
				RespBody:       rec.body.String(),
				RespTypeSchema: rec.respTypeSchema,
			})
		})
	})
}

{{- if .Computed.enable_health_check_final }}
func wrapRecordedHealth(next http.Handler) http.Handler {
	if docsRecordDir() == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rec := &responseCapture{ResponseWriter: w}
		next.ServeHTTP(rec, req)
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		if req.Method != http.MethodGet {
			return
		}
		appendDocsRecord(docsRecord{
			Kind:           "traffic",
			Tag:            "server",
			Module:         "/healthz",
			Public:         true,
			Method:         req.Method,
			Path:           "/healthz",
			Status:         status,
			RespCT:         mediaType(rec.Header().Get("Content-Type")),
			RespHeaders:    collectResponseHeaders(rec.Header()),
			RespBody:       rec.body.String(),
			RespTypeSchema: rec.respTypeSchema,
		})
	})
}
{{- end }}

func recordDecodedType(w http.ResponseWriter, r *http.Request, input any) {
	if docsRecordDir() == "" || input == nil {
		return
	}
	rec := findResponseCapture(w, r)
	if rec == nil || rec.reqTypeSchema != nil {
		return
	}
	t := derefType(reflect.TypeOf(input))
	if schema := reflectTypeSchema(t, map[reflect.Type]bool{}); schema != nil {
		rec.reqTypeSchema = schema
	}
}

func recordWrittenType(w http.ResponseWriter, status int, body any) {
	if docsRecordDir() == "" || body == nil {
		return
	}
	if _, isErr := body.(ErrorResponse); isErr {
		return
	}
	if _, isErrPtr := body.(*ErrorResponse); isErrPtr {
		return
	}
	rec := findResponseCapture(w, nil)
	if rec == nil {
		return
	}
	t := derefType(reflect.TypeOf(body))
	if schema := reflectTypeSchema(t, map[reflect.Type]bool{}); schema != nil {
		rec.respTypeSchema = schema
	}
}

func derefType(t reflect.Type) reflect.Type {
	for t != nil && t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	return t
}

func findResponseCapture(w http.ResponseWriter, r *http.Request) *responseCapture {
	for cur := w; cur != nil; {
		if rec, ok := cur.(*responseCapture); ok {
			return rec
		}
		if unwrapper, ok := cur.(interface{ Unwrap() http.ResponseWriter }); ok {
			cur = unwrapper.Unwrap()
			continue
		}
		break
	}
	if r != nil {
		if rec, ok := r.Context().Value(responseCaptureKey{}).(*responseCapture); ok {
			return rec
		}
	}
	return nil
}

var (
	timeType       = reflect.TypeOf(time.Time{})
	rawMessageType = reflect.TypeOf(json.RawMessage{})
)

func reflectTypeSchema(t reflect.Type, visiting map[reflect.Type]bool) map[string]any {
	if t == nil {
		return nil
	}
	nullable := false
	for t.Kind() == reflect.Ptr {
		nullable = true
		t = t.Elem()
	}

	if t == timeType {
		return withNullable(map[string]any{"type": "string", "format": "date-time"}, nullable)
	}
	if t == rawMessageType {
		return nil
	}

	switch t.Kind() {
	case reflect.Bool:
		return withNullable(map[string]any{"type": "boolean"}, nullable)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		format := "int64"
		if t.Kind() == reflect.Int32 || t.Kind() == reflect.Uint32 {
			format = "int32"
		}
		return withNullable(map[string]any{"type": "integer", "format": format}, nullable)
	case reflect.Float32, reflect.Float64:
		return withNullable(map[string]any{"type": "number"}, nullable)
	case reflect.String:
		return withNullable(map[string]any{"type": "string"}, nullable)
	case reflect.Slice, reflect.Array:
		if t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8 {
			return withNullable(map[string]any{"type": "string", "format": "byte"}, nullable)
		}
		elemSchema := reflectTypeSchema(t.Elem(), visiting)
		if elemSchema == nil {
			elemSchema = map[string]any{}
		}
		return withNullable(map[string]any{"type": "array", "items": elemSchema}, nullable)
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return nil
		}
		if t.Elem().Kind() == reflect.Interface {
			// Untyped map[string]any (e.g. sparse field projections): defer to runtime JSON capture.
			return nil
		}
		valSchema := reflectTypeSchema(t.Elem(), visiting)
		if valSchema == nil {
			return withNullable(map[string]any{"type": "object"}, nullable)
		}
		return withNullable(map[string]any{"type": "object", "additionalProperties": valSchema}, nullable)
	case reflect.Struct:
		if visiting[t] {
			return map[string]any{"type": "object"}
		}
		visiting[t] = true
		defer delete(visiting, t)

		props := make(map[string]any)
		collectStructFields(t, props, visiting)
		if len(props) == 0 {
			return nil
		}
		return withNullable(map[string]any{"type": "object", "properties": props}, nullable)
	default:
		return nil
	}
}

func collectStructFields(t reflect.Type, props map[string]any, visiting map[reflect.Type]bool) {
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, _, _ := strings.Cut(tag, ",")
		if f.Anonymous && name == "" {
			ft := f.Type
			for ft.Kind() == reflect.Ptr {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct && ft != timeType {
				if !visiting[ft] {
					visiting[ft] = true
					collectStructFields(ft, props, visiting)
					delete(visiting, ft)
				}
				continue
			}
		}
		if name == "" {
			name = f.Name
		}
		fieldSchema := reflectTypeSchema(f.Type, visiting)
		if fieldSchema == nil {
			fieldSchema = map[string]any{}
		}
		props[name] = fieldSchema
	}
}

func withNullable(schema map[string]any, nullable bool) map[string]any {
	if nullable {
		schema["nullable"] = true
	}
	return schema
}

func modulePkgPath(m modules.HTTPModule) string {
	t := reflect.TypeOf(m)
	if t == nil {
		return ""
	}
	if t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	return t.PkgPath()
}

func modulePathConfigKey(m modules.HTTPModule) string {
	if configured, ok := m.(modules.ConfigurableHTTPModule); ok {
		return strings.TrimSpace(configured.HTTPPathConfig())
	}
	return ""
}

func resolveRecordedPath(ctx context.Context, moduleName, routePattern string, configurable bool) string {
	if mounted, ok := recordedMountPrefix(ctx); ok {
		if configurable {
			if mounted != "" && mounted != "/" && strings.HasPrefix(routePattern, mounted) {
				trimmed := strings.TrimPrefix(routePattern, mounted)
				if trimmed == "" {
					return "/"
				}
				return trimmed
			}
			return routePattern
		}
		return routePattern
	}
	if configurable {
		return routePattern
	}
	return joinRecordedPath(moduleName, routePattern)
}

func joinRecordedPath(base, child string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	child = strings.TrimSpace(child)
	if base == "" {
		if child == "" {
			return "/"
		}
		return child
	}
	if child == "" || child == "/" {
		return base
	}
	if child == base || strings.HasPrefix(child, base+"/") {
		return child
	}
	return base + "/" + strings.TrimLeft(child, "/")
}

func peekRequestBody(r *http.Request) (string, string) {
	ct := mediaType(r.Header.Get("Content-Type"))
	if r.Body == nil || r.Body == http.NoBody {
		return "", ct
	}
	orig := r.Body
	buf, err := io.ReadAll(io.LimitReader(orig, docsRecordMaxBody+1))
	if err != nil {
		r.Body = io.NopCloser(bytes.NewReader(buf))
		return "", ct
	}
	if len(buf) > docsRecordMaxBody {
		r.Body = struct {
			io.Reader
			io.Closer
		}{
			Reader: io.MultiReader(bytes.NewReader(buf), orig),
			Closer: orig,
		}
		return "", ct
	}
	_ = orig.Close()
	r.Body = io.NopCloser(bytes.NewReader(buf))
	if ct == "" && len(bytes.TrimSpace(buf)) > 0 && json.Valid(buf) {
		ct = "application/json"
	}
	return string(buf), ct
}

func hasBearerHeader(h http.Header) bool {
	for k, vals := range h {
		if len(vals) == 0 {
			continue
		}
		if strings.EqualFold(k, "authorization") && strings.HasPrefix(strings.ToLower(strings.TrimSpace(vals[0])), "bearer ") {
			return true
		}
	}
	return false
}

func collectResponseHeaders(h http.Header) map[string]string {
	var out map[string]string
	for k, vals := range h {
		if len(vals) == 0 {
			continue
		}
		lower := strings.ToLower(k)
		if strings.HasPrefix(lower, "x-") || lower == "content-disposition" || lower == "cache-control" || lower == "retry-after" {
			if out == nil {
				out = make(map[string]string)
			}
			out[k] = vals[0]
		}
	}
	return out
}

func extractPathParams(rctx *chi.Context) map[string]string {
	if len(rctx.URLParams.Keys) == 0 {
		return nil
	}
	out := make(map[string]string, len(rctx.URLParams.Keys))
	for i, k := range rctx.URLParams.Keys {
		if k == "*" || i >= len(rctx.URLParams.Values) {
			continue
		}
		out[k] = rctx.URLParams.Values[i]
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cloneQuery(q map[string][]string) map[string][]string {
	if len(q) == 0 {
		return nil
	}
	out := make(map[string][]string, len(q))
	for k, v := range q {
		cp := make([]string, len(v))
		copy(cp, v)
		out[k] = cp
	}
	return out
}

func mediaType(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	mt, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return raw
	}
	return mt
}

type responseCapture struct {
	http.ResponseWriter
	status         int
	body           bytes.Buffer
	reqTypeSchema  map[string]any
	respTypeSchema map[string]any
	recorded       bool
}

func (r *responseCapture) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *responseCapture) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	if r.body.Len() < docsRecordMaxBody {
		remain := docsRecordMaxBody - r.body.Len()
		if len(b) <= remain {
			_, _ = r.body.Write(b)
		} else {
			_, _ = r.body.Write(b[:remain])
		}
	}
	return r.ResponseWriter.Write(b)
}

func (r *responseCapture) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *responseCapture) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}
