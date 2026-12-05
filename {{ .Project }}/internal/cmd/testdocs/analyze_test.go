package main

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestAnalyzeHandlerControlFlowHelpersAndCrossPkgTypes(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"common/authn/headers.go": `package authn

const CustomHeader = "X-Custom-Token"
`,
		"modules/shared/types.go": `package shared

type Summary struct {
	Count int64 ` + "`json:\"count\"`" + `
}

type Service struct{}

func (s *Service) Fetch() (Summary, error) { return Summary{}, nil }
`,
		"modules/demo/http.go": `package demo

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"example.com/demo/internal/common/authn"
	"example.com/demo/internal/common/server"
	"example.com/demo/internal/modules/shared"
	"github.com/go-chi/chi/v5"
)

type ErrorBody struct {
	ErrorCode string ` + "`json:\"error_code\"`" + `
	Msg       string ` + "`json:\"msg\"`" + `
}

type Module struct {
	svc *shared.Service
}

func (m *Module) readFlag(mode string, q url.Values) {
	if mode == "active" {
		var v = strings.TrimSpace(q.Get("active_only"))
		if v != "" {
			_, _ = strconv.ParseBool(v)
		}
	} else {
		_ = q.Get("unused_branch")
	}
	if mode != "disabled" {
		if v := q.Get("limit"); v != "" {
			_, _ = strconv.Atoi(strings.TrimSpace(v))
		}
	}
	// Self-recursive call must terminate safely via visited guard.
	m.readFlag(mode, q)
}

func (m *Module) handle(w http.ResponseWriter, r *http.Request) {
	_ = r.Header.Get(authn.CustomHeader)
	_ = r.Header.Get("User-Agent")

	q := r.URL.Query()
	m.readFlag("active", q)

	var rawID = strings.TrimSpace(chi.URLParam(r, "id"))
	_, _ = strconv.ParseInt(rawID, 10, 64)

	var status int
	status = 422
	switch q.Get("view") {
	case "empty":
		server.WriteNoContent(w)
		return
	case "security":
		server.WriteHTTPSecurityError(w, r, nil)
		return
	case "conflict":
		server.WriteJSON(w, status, ErrorBody{})
		return
	}

	var raw any
	_ = server.DecodeJSON(w, r, new(any), 0)
	_ = raw

	for i := 0; i < 1; i++ {
		w.Header().Set("X-Trace-Meta", "ok")
	}
	summary, _ := m.svc.Fetch()
	server.WriteJSON(w, http.StatusCreated, summary)
}
`,
	}
	for rel, src := range files {
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	idx := loadSourceIndex(root)
	target := idx.findHandler("example.com/demo/internal/modules/demo.(*Module).handle-fm", "", 0)
	obs := idx.analyzeHandler(target)
	if obs == nil {
		t.Fatal("expected static analysis result")
	}

	// Const-condition pruning should include active_only and limit, but omit unused_branch.
	if obs.queryParams["active_only"]["type"] != "boolean" {
		t.Fatalf("expected active_only boolean, got %v", obs.queryParams["active_only"])
	}
	if obs.queryParams["limit"]["type"] != "integer" || obs.queryParams["limit"]["format"] != "int32" {
		t.Fatalf("expected limit int32, got %v", obs.queryParams["limit"])
	}
	if _, exists := obs.queryParams["unused_branch"]; exists {
		t.Fatalf("pruned branch query param leaked: %v", obs.queryParams)
	}
	if obs.queryParams["view"]["type"] != "string" {
		t.Fatalf("expected view string query param, got %v", obs.queryParams["view"])
	}

	if obs.pathParams["id"]["type"] != "integer" || obs.pathParams["id"]["format"] != "int64" {
		t.Fatalf("expected id int64 path param, got %v", obs.pathParams["id"])
	}

	if !obs.reqHeaders["X-Custom-Token"] || obs.reqHeaders["User-Agent"] {
		t.Fatalf("unexpected request headers: %v", obs.reqHeaders)
	}
	if len(obs.reqBodySchema) != 0 {
		t.Fatalf("DecodeJSON(new(any)) should not produce a static request schema, got %v", obs.reqBodySchema)
	}

	if _, ok := obs.responses[http.StatusNoContent]; !ok {
		t.Fatal("missing 204 response from WriteNoContent")
	}
	if r422 := obs.responses[http.StatusUnprocessableEntity]; r422 == nil || !r422.isError {
		t.Fatalf("expected 422 ErrorBody to be marked as error response, got %+v", r422)
	}
	for _, code := range []int{400, 401, 403, 429, 500, 503} {
		if r := obs.responses[code]; r == nil || !r.isError {
			t.Fatalf("expected security error status %d, got %+v", code, r)
		}
	}

	r201 := obs.responses[http.StatusCreated]
	if r201 == nil || r201.isError {
		t.Fatalf("unexpected 201 response: %+v", r201)
	}
	props, _ := r201.schema["properties"].(map[string]any)
	if props["count"] == nil {
		t.Fatalf("expected cross-package field call m.svc.Fetch() Summary.count schema, got %v", r201.schema)
	}
	if r200 := obs.responses[http.StatusOK]; r200 == nil || !r200.headers["X-Trace-Meta"] {
		t.Fatalf("expected X-Trace-Meta response header on 200, got %+v", r200)
	}
}

func TestIsErrorLikeSchema(t *testing.T) {
	if !isErrorLikeSchema(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"error_code": map[string]any{"type": "string"},
			"msg":        map[string]any{"type": "string"},
		},
	}) {
		t.Fatal("expected standard error schema to match")
	}
	if isErrorLikeSchema(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"error_code": map[string]any{"type": "string"},
			"msg":        map[string]any{"type": "string"},
			"retry_at":   map[string]any{"type": "integer"},
		},
	}) {
		t.Fatal("schema with extra fields should not match standard ErrorResponse")
	}
	if isErrorLikeSchema(map[string]any{"type": "string"}) {
		t.Fatal("non-object schema should not match")
	}
}
