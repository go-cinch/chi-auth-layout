//go:build docsrecord

package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/modules"
)

type stubSensitivePolicy struct {
	targets map[string]bool
}

var (
	_ modules.HTTPSensitiveTargetPolicy = stubSensitivePolicy{}
	_ modules.ConfigurableHTTPModule    = (*stubConfigurableModule)(nil)
)

func (s stubSensitivePolicy) Name() string { return "/sensitive" }

func (s stubSensitivePolicy) HTTP() http.Handler { return http.NotFoundHandler() }

func (s stubSensitivePolicy) SensitiveHTTPTarget(method, target string) bool {
	return s.targets[method+" "+target]
}

type stubConfigurableModule struct {
	name      string
	configKey string
	handler   http.Handler
}

func (m *stubConfigurableModule) Name() string { return m.name }

func (m *stubConfigurableModule) HTTP() http.Handler { return m.handler }

func (m *stubConfigurableModule) HTTPPathConfig() string { return m.configKey }

func readRecordedLines(t *testing.T, dir string) []docsRecord {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []docsRecord
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		f, err := os.Open(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			var rec docsRecord
			if err := json.Unmarshal(scanner.Bytes(), &rec); err != nil {
				_ = f.Close()
				t.Fatal(err)
			}
			out = append(out, rec)
		}
		if err := scanner.Err(); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		_ = f.Close()
	}
	return out
}

func setupDocsRecordDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("DOCS_RECORD_DIR", dir)
	t.Cleanup(func() {
		recordMu.Lock()
		defer recordMu.Unlock()
		if recordFile != nil {
			_ = recordFile.Close()
			recordFile = nil
		}
		recordPath = ""
	})
	return dir
}

func TestWalkAndRecordRoutesAndPolicyHeaders(t *testing.T) {
	dir := setupDocsRecordDir(t)

	r := chi.NewRouter()
	r.Post("/", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	r.Get("/pub/info", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	r.Get("/pub/testing/queue", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	r.Delete("/testing/reset", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	r.Handle("/files/*", http.NotFoundHandler())

	policy := stubSensitivePolicy{targets: map[string]bool{"POST /item": true}}
	walkAndRecordRoutes(r, "/item", "item", "", false, true, policy)

	records := readRecordedLines(t, dir)
	if len(records) != 2 {
		t.Fatalf("recorded %d routes, want 2: %+v", len(records), records)
	}

	byPath := map[string]docsRecord{}
	for _, rec := range records {
		byPath[rec.Method+" "+rec.Path] = rec
	}

	postRec, ok := byPath["POST /item"]
	if !ok {
		t.Fatalf("missing POST /item in %+v", byPath)
	}
	if postRec.HandlerFunc == "" || postRec.HandlerFile == "" || postRec.HandlerLine <= 0 {
		t.Fatalf("missing handler location: %+v", postRec)
	}
	for _, hdr := range []string{authn.PermissionScopeHeader, IdempotencyHeader, authn.TOTPCodeHeader, authn.StepUpChallengeHeader, authn.StepUpCredentialHeader} {
		if postRec.ReqHeaders[hdr] == "" {
			t.Fatalf("missing policy header %s in %v", hdr, postRec.ReqHeaders)
		}
	}

	pubRec, ok := byPath["GET /item/pub/info"]
	if !ok {
		t.Fatalf("missing GET /item/pub/info in %+v", byPath)
	}
	if len(pubRec.ReqHeaders) != 0 {
		t.Fatalf("public route should not receive protected headers: %v", pubRec.ReqHeaders)
	}
}

{{- if .Computed.enable_health_check_final }}

func TestRecordModuleCatalogAndHealthTraffic(t *testing.T) {
	dir := setupDocsRecordDir(t)

	health := NewHealth()
	RecordModuleCatalog(nil, health)

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	health.HTTP().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("health status = %d", rec.Code)
	}

	// Non-GET health requests must not emit healthz traffic records.
	postRec := httptest.NewRecorder()
	health.HTTP().ServeHTTP(postRec, httptest.NewRequest(http.MethodPost, "/healthz", nil))
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /healthz status = %d", postRec.Code)
	}

	records := readRecordedLines(t, dir)
	if len(records) != 2 {
		t.Fatalf("expected 1 catalog + 1 GET traffic record, got %d: %+v", len(records), records)
	}
	if records[0].Kind != "route" || records[0].Path != "/healthz" || !records[0].Public {
		t.Fatalf("unexpected catalog record: %+v", records[0])
	}
	if records[1].Kind != "traffic" || records[1].Path != "/healthz" || records[1].Status != http.StatusOK {
		t.Fatalf("unexpected traffic record: %+v", records[1])
	}
}
{{- end }}

func TestRecordDecodedAndWrittenTypesAndReflectionSchema(t *testing.T) {
	_ = setupDocsRecordDir(t)

	type Embedded struct {
		ID int64 `json:"id"`
	}
	type recursive struct {
		Embedded
		Name    string            `json:"name"`
		Count   *int32            `json:"count,omitempty"`
		Ratio   float64           `json:"ratio"`
		Active  bool              `json:"active"`
		Raw     json.RawMessage   `json:"raw"`
		Blob    []byte            `json:"blob"`
		Tags    []string          `json:"tags"`
		Labels  map[string]string `json:"labels"`
		Dynamic map[string]any    `json:"dynamic"`
		When    *time.Time        `json:"when,omitempty"`
		Next    *recursive        `json:"next,omitempty"`
		Ignored string            `json:"-"`
		hidden  string
	}

	baseRec := httptest.NewRecorder()
	capWriter := &responseCapture{ResponseWriter: baseRec}
	req := httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(`{"name":"a"}`))
	req = req.WithContext(context.WithValue(req.Context(), responseCaptureKey{}, capWriter))

	var input recursive
	recordDecodedType(baseRec, req, &input)
	if capWriter.reqTypeSchema == nil {
		t.Fatal("expected decoded request type schema")
	}
	props := capWriter.reqTypeSchema["properties"].(map[string]any)
	if props["id"] == nil || props["name"] == nil || props["count"].(map[string]any)["format"] != "int32" {
		t.Fatalf("unexpected reflected properties: %v", props)
	}
	if props["blob"].(map[string]any)["format"] != "byte" || props["when"].(map[string]any)["format"] != "date-time" {
		t.Fatalf("unexpected byte/time properties: %v", props)
	}
	if props["labels"].(map[string]any)["additionalProperties"].(map[string]any)["type"] != "string" {
		t.Fatalf("unexpected map property: %v", props["labels"])
	}
	if _, leaked := props["Ignored"]; leaked {
		t.Fatal("json:\"-\" field leaked")
	}
	if _, leaked := props["hidden"]; leaked {
		t.Fatal("unexported field leaked")
	}
	if props["next"].(map[string]any)["type"] != "object" {
		t.Fatalf("recursive field schema = %v", props["next"])
	}

	// ErrorResponse payloads are ignored by recordWrittenType.
	recordWrittenType(capWriter, http.StatusBadRequest, ErrorResponse{ErrorCode: "BAD", Msg: "bad"})
	recordWrittenType(capWriter, http.StatusBadRequest, &ErrorResponse{ErrorCode: "BAD", Msg: "bad"})
	if capWriter.respTypeSchema != nil {
		t.Fatalf("error response should not set respTypeSchema: %v", capWriter.respTypeSchema)
	}

	// Normal struct payload is captured via WriteJSON / recordWrittenType.
	recordWrittenType(capWriter, http.StatusOK, struct {
		OK bool `json:"ok"`
	}{OK: true})
	if capWriter.respTypeSchema == nil {
		t.Fatal("expected written response type schema")
	}

	if got := reflectTypeSchema(reflect.TypeOf(map[int]string{}), map[reflect.Type]bool{}); got != nil {
		t.Fatalf("non-string map should return nil schema, got %v", got)
	}
}

func TestDocsRecorderHelpersAndResponseCapture(t *testing.T) {
	// Path helpers and mount prefix resolution.
	mod := &stubConfigurableModule{name: "/auth", configKey: " auth.path ", handler: http.NotFoundHandler()}
	if got := modulePathConfigKey(mod); got != "auth.path" {
		t.Fatalf("modulePathConfigKey = %q", got)
	}
	if got := joinRecordedPath("/item", "/"); got != "/item" {
		t.Fatalf("joinRecordedPath root = %q", got)
	}
	if got := joinRecordedPath("/item", "/item/1"); got != "/item/1" {
		t.Fatalf("joinRecordedPath prefixed = %q", got)
	}
	if got := joinRecordedPath("", "/login"); got != "/login" {
		t.Fatalf("joinRecordedPath empty base = %q", got)
	}

	ctx := context.WithValue(t.Context(), recordedMountKey{}, "/auth")
	if got := resolveRecordedPath(ctx, "/auth", "/auth/login", true); got != "/login" {
		t.Fatalf("resolveRecordedPath trimmed = %q", got)
	}
	if got := resolveRecordedPath(ctx, "/auth", "/auth", true); got != "/" {
		t.Fatalf("resolveRecordedPath root = %q", got)
	}
	if got := resolveRecordedPath(t.Context(), "/item", "/{id}", false); got != "/item/{id}" {
		t.Fatalf("resolveRecordedPath joined = %q", got)
	}

	// peekRequestBody preserves body for downstream readers and infers JSON content type.
	req := httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(`{"k":"v"}`))
	body, ct := peekRequestBody(req)
	if body != `{"k":"v"}` || ct != "application/json" {
		t.Fatalf("peekRequestBody = (%q, %q)", body, ct)
	}
	restored, err := io.ReadAll(req.Body)
	if err != nil || string(restored) != `{"k":"v"}` {
		t.Fatalf("restored body = %q, err = %v", restored, err)
	}

	// Oversized request bodies are skipped without truncating the stream for downstream handlers.
	oversized := bytes.Repeat([]byte("a"), docsRecordMaxBody+16)
	bigReq := httptest.NewRequest(http.MethodPost, "/items", bytes.NewReader(oversized))
	bigBody, _ := peekRequestBody(bigReq)
	if bigBody != "" {
		t.Fatalf("expected oversized body to be skipped, got len=%d", len(bigBody))
	}
	bigRestored, err := io.ReadAll(bigReq.Body)
	if err != nil || len(bigRestored) != len(oversized) {
		t.Fatalf("oversized restored len = %d, want %d (err=%v)", len(bigRestored), len(oversized), err)
	}

	// Headers, query, path params, media type, and responseCapture.
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer tok")
	hdr.Set("X-Custom", "1")
	hdr.Set("Cache-Control", "no-store")
	hdr.Set("Content-Type", "application/json; charset=utf-8")
	if !hasBearerHeader(hdr) {
		t.Fatal("expected bearer detection")
	}
	collected := collectResponseHeaders(hdr)
	if collected["X-Custom"] != "1" || collected["Cache-Control"] != "no-store" || collected["Authorization"] != "" {
		t.Fatalf("unexpected collected headers: %v", collected)
	}
	if mt := mediaType("application/json; charset=utf-8"); mt != "application/json" {
		t.Fatalf("mediaType = %q", mt)
	}

	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", "42")
	rctx.URLParams.Add("*", "ignored")
	params := extractPathParams(rctx)
	if len(params) != 1 || params["id"] != "42" {
		t.Fatalf("extractPathParams = %v", params)
	}

	q := cloneQuery(map[string][]string{"p": {"1"}})
	q["p"][0] = "9"
	if got := cloneQuery(nil); got != nil {
		t.Fatalf("cloneQuery(nil) = %v", got)
	}

	rec := httptest.NewRecorder()
	capW := &responseCapture{ResponseWriter: rec}
	capW.WriteHeader(http.StatusCreated)
	capW.WriteHeader(http.StatusAccepted)
	_, _ = capW.Write([]byte("ok"))
	capW.Flush()
	if capW.status != http.StatusCreated || capW.body.String() != "ok" || capW.Unwrap() != rec {
		t.Fatalf("unexpected responseCapture state: status=%d body=%q", capW.status, capW.body.String())
	}

	// Non-module mounts still propagate recordedMountKey in context.
	_ = setupDocsRecordDir(t)
	var seenPrefix string
	wrapped := wrapRecordedMount("/custom", mod, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		seenPrefix, _ = recordedMountPrefix(r.Context())
	}))
	wrapped.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/custom", nil))
	if seenPrefix != "/custom" {
		t.Fatalf("recordedMountPrefix = %q, want /custom", seenPrefix)
	}
}
