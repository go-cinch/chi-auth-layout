package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/knadh/koanf/parsers/yaml"
)

func TestRunGeneratesOpenAPIFromCatalogTrafficAndHandlerSource(t *testing.T) {
	dir := t.TempDir()
	confDir := filepath.Join(dir, "conf")
	recDir := filepath.Join(dir, "rec")
	srcDir := filepath.Join(dir, "internal")
	modDir := filepath.Join(srcDir, "modules", "audit")
	authnDir := filepath.Join(srcDir, "common", "authn")
	outPath := filepath.Join(dir, "openapi.yaml")

	for _, d := range []string{confDir, recDir, modDir, authnDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	httpYAML := `http:
  docs:
    servers:
      - url: "http://127.0.0.1:8080"
        description: "local"
`
	if err := os.WriteFile(filepath.Join(confDir, "http.yml"), []byte(httpYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(confDir, "auth.yml"), []byte("auth:\n  path: \"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(confDir, "pagination.yml"), []byte("pagination:\n  maxP: 500\n  maxS: 200\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	authnGo := `package authn
const RecoveryCodeHeader = "X-Recovery-Code"
`
	if err := os.WriteFile(filepath.Join(authnDir, "headers.go"), []byte(authnGo), 0o600); err != nil {
		t.Fatal(err)
	}

	handlerFile := filepath.Join(modDir, "http.go")
	auditGo := `package audit

import (
	"net/http"
	"net/url"
	"strconv"

	"example.com/demo/internal/common/authn"
	"example.com/demo/internal/common/report"
	"example.com/demo/internal/common/server"
	"github.com/go-chi/chi/v5"
)

type Module struct{}

type PublishInput struct {
	Name string  ` + "`json:\"name\"`" + `
	Note *string ` + "`json:\"note,omitempty\"`" + `
}

type AuditItem struct {
	ID   int64  ` + "`json:\"id\"`" + `
	Kind string ` + "`json:\"kind\"`" + `
}

type ListResult struct {
	Items []AuditItem ` + "`json:\"items\"`" + `
	Total int64       ` + "`json:\"t\"`" + `
}

func (m *Module) List() (ListResult, error) { return ListResult{}, nil }

func parseQuery(q url.Values) {
	for _, key := range []string{"q", "module"} {
		_ = q[key]
	}
	for key := range map[string]*int64{"from": nil, "to": nil} {
		if v, ok := q[key]; ok {
			_, _ = strconv.ParseInt(v[0], 10, 64)
		}
	}
	if v, ok := q["p"]; ok {
		_, _ = strconv.ParseInt(v[0], 10, 32)
	}
	if v, ok := q["s"]; ok {
		_, _ = strconv.ParseInt(v[0], 10, 32)
	}
	if v, ok := q["enabled"]; ok {
		_, _ = strconv.ParseBool(v[0])
	}
}

func (m *Module) list(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		server.WriteError(w, r, http.StatusBadRequest, err)
		return
	}
	parseQuery(query)
	_, _ = report.ParseFields(query, "id", "kind")
	res, _ := m.List()
	server.WriteOK(w, res)
}

func (m *Module) publish(w http.ResponseWriter, r *http.Request) {
	_ = r.Header.Values(authn.RecoveryCodeHeader)
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		server.WriteError(w, r, http.StatusBadRequest, err)
		return
	}
	var input PublishInput
	if err := server.DecodeJSON(w, r, &input, 0); err != nil {
		server.WriteError(w, r, http.StatusBadRequest, err)
		return
	}
	server.WriteOK(w, AuditItem{ID: id, Kind: input.Name})
}

func (m *Module) exportCSV(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\"audit.csv\"")
}
`
	if err := os.WriteFile(handlerFile, []byte(auditGo), 0o600); err != nil {
		t.Fatal(err)
	}

	lines := strings.Join([]string{
		fmt.Sprintf(`{"kind":"route","tag":"audit","module":"/audit","idempotent":true,"method":"GET","path":"/audit/operation","handler_func":"example.com/demo/internal/modules/audit.(*Module).list-fm","handler_file":%q,"handler_line":61,"req_headers":{"X-Auth-Scope":"admin"}}`, handlerFile),
		fmt.Sprintf(`{"kind":"route","tag":"audit","module":"/audit","idempotent":true,"method":"POST","path":"/audit/{id}/publish","handler_func":"example.com/demo/internal/modules/audit.(*Module).publish-fm","handler_file":%q,"handler_line":74,"req_headers":{"X-Auth-Scope":"admin","X-Idempotent":"1"}}`, handlerFile),
		fmt.Sprintf(`{"kind":"route","tag":"audit","module":"/audit","method":"GET","path":"/audit/export","handler_func":"example.com/demo/internal/modules/audit.(*Module).exportCSV-fm","handler_file":%q,"handler_line":90}`, handlerFile),
		`{"kind":"route","tag":"auth","module":"","path_config_key":"auth.path","public":true,"method":"GET","path":"/pub/testing/email-queue"}`,
		`{"kind":"traffic","tag":"auth","module":"","path_config_key":"auth.path","public":true,"method":"GET","path":"/pub/testing/email-queue","status":200,"resp_ct":"application/json","resp_body":"{\"items\":[]}"}`,
		`{"kind":"route","tag":"auth","module":"","path_config_key":"auth.path","method":"POST","path":"/testing/reset"}`,
		`{"kind":"traffic","tag":"auth","module":"","path_config_key":"auth.path","method":"POST","path":"/testing/reset","status":200}`,
		`{"kind":"route","tag":"docs","module":"/docs","public":true,"method":"GET","path":"/docs/openapi.yaml"}`,
		`{"kind":"traffic","tag":"role","module":"/role","idempotent":true,"method":"GET","path":"/role/{id}","path_params":{"id":"12"},"query":{"f":["id,name"]},"status":200,"resp_ct":"application/json","resp_body":"{\"id\":12,\"name\":\"Admin\",\"created_at\":1767225600000,\"tags\":[\"a\"]}"}`,
		`{"kind":"traffic","tag":"role","module":"/role","idempotent":true,"method":"PATCH","path":"/role/{id}","path_params":{"id":"1"},"req_ct":"application/json","req_body":"{\"name\":\"Updated\"}","req_type_schema":{"type":"object","properties":{"name":{"type":"string","nullable":true},"word":{"type":"string","nullable":true}}},"status":200,"resp_ct":"application/json","resp_body":"{\"id\":1,\"name\":\"Updated\"}"}`,
		`{"kind":"traffic","tag":"server","module":"/healthz","public":true,"method":"GET","path":"/healthz","status":200}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(recDir, "rec-1.jsonl"), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := run(recDir, srcDir, confDir, outPath, "demo API"); err != nil {
		t.Fatalf("run: %v", err)
	}
	// Verify idempotent rerun leaves output intact.
	if err := run(recDir, srcDir, confDir, outPath, "demo API"); err != nil {
		t.Fatalf("second run: %v", err)
	}

	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := yaml.Parser().Unmarshal(raw)
	if err != nil {
		t.Fatalf("unmarshal generated yaml: %v", err)
	}
	paths := doc["paths"].(map[string]any)
	if _, leaked := paths["/pub/testing/email-queue"]; leaked {
		t.Fatalf("testing endpoint leaked into OpenAPI paths: %v", paths)
	}
	if _, leaked := paths["/testing/reset"]; leaked {
		t.Fatalf("authenticated testing endpoint leaked into OpenAPI paths: %v", paths)
	}
	if _, leaked := paths["/docs/openapi.yaml"]; leaked {
		t.Fatalf("docs endpoint leaked into OpenAPI paths: %v", paths)
	}
	for _, want := range []string{"/audit/export", "/audit/operation", "/audit/{id}/publish", "/healthz", "/role/{id}"} {
		if _, ok := paths[want]; !ok {
			t.Fatalf("missing path %s in %v", want, paths)
		}
	}

	auditOp := paths["/audit/operation"].(map[string]any)["get"].(map[string]any)
	qNames := map[string]map[string]any{}
	for _, item := range auditOp["parameters"].([]any) {
		pm := item.(map[string]any)
		if pm["in"] == "query" {
			qNames[pm["name"].(string)] = pm["schema"].(map[string]any)
		}
	}
	for _, wantQ := range []string{"enabled", "f", "from", "module", "p", "q", "s", "to"} {
		if _, ok := qNames[wantQ]; !ok {
			t.Fatalf("missing static query param %q in %v", wantQ, qNames)
		}
	}
	if qNames["p"]["x-pagination"] != "p" || qNames["enabled"]["type"] != "boolean" {
		t.Fatalf("unexpected query param schemas: %v", qNames)
	}
	resp200 := auditOp["responses"].(map[string]any)["200"].(map[string]any)
	respProps := resp200["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)["properties"].(map[string]any)
	if _, ok := respProps["items"]; !ok {
		t.Fatalf("missing static 200 ListResult schema properties: %v", respProps)
	}

	pubOp := paths["/audit/{id}/publish"].(map[string]any)["post"].(map[string]any)
	hdrs := map[string]bool{}
	for _, item := range pubOp["parameters"].([]any) {
		pm := item.(map[string]any)
		if pm["in"] == "header" {
			hdrs[pm["name"].(string)] = true
		}
	}
	for _, wantH := range []string{"X-Auth-Scope", "X-Idempotent", "X-Recovery-Code"} {
		if !hdrs[wantH] {
			t.Fatalf("missing header %q in %v", wantH, hdrs)
		}
	}
	reqProps := pubOp["requestBody"].(map[string]any)["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)["properties"].(map[string]any)
	if _, ok := reqProps["note"]; !ok {
		t.Fatalf("missing static DecodeJSON PublishInput field note: %v", reqProps)
	}

	csvOp := paths["/audit/export"].(map[string]any)["get"].(map[string]any)
	csv200 := csvOp["responses"].(map[string]any)["200"].(map[string]any)
	if _, ok := csv200["content"].(map[string]any)["text/csv"]; !ok {
		t.Fatalf("expected text/csv response content, got %v", csv200)
	}
}

func TestRunUsesConfigLoadValuesForEnvOverridesAndGenericModulePaths(t *testing.T) {
	dir := t.TempDir()
	confDir := filepath.Join(dir, "conf")
	recDir := filepath.Join(dir, "rec")
	srcDir := filepath.Join(dir, "internal")
	outPath := filepath.Join(dir, "openapi.yaml")

	for _, d := range []string{confDir, recDir, srcDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.WriteFile(filepath.Join(confDir, "http.yml"), []byte("http:\n  docs:\n    servers:\n      - url: \"http://127.0.0.1:8080\"\n        description: \"local\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(confDir, "pagination.yml"), []byte("pagination:\n  maxP: 500\n  maxS: 200\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(confDir, "billing.yml"), []byte("billing:\n  path: \"/billing\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("SERVICE_HTTP_DOCS_SERVERS_0_URL", "https://override.example/api")
	t.Setenv("SERVICE_HTTP_DOCS_SERVERS_0_DESCRIPTION", "override")
	t.Setenv("SERVICE_PAGINATION_MAXP", "321")
	t.Setenv("SERVICE_PAGINATION_MAXS", "123")
	t.Setenv("SERVICE_BILLING_PATH", "/v2/billing")

	lines := strings.Join([]string{
		`{"kind":"route","tag":"billing","module":"/billing","path_config_key":"billing.path","method":"GET","path":"/invoices"}`,
		`{"kind":"traffic","tag":"billing","module":"/billing","path_config_key":"billing.path","method":"GET","path":"/invoices","query":{"p":["1"],"s":["20"]},"status":200,"resp_ct":"application/json","resp_body":"{\"items\":[],\"t\":0}"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(recDir, "rec-1.jsonl"), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := run(recDir, srcDir, confDir, outPath, "billing API"); err != nil {
		t.Fatalf("run: %v", err)
	}

	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := yaml.Parser().Unmarshal(raw)
	if err != nil {
		t.Fatalf("unmarshal generated yaml: %v", err)
	}

	servers := doc["servers"].([]any)
	firstServer := servers[0].(map[string]any)
	if firstServer["url"] != "https://override.example/api" || firstServer["description"] != "override" {
		t.Fatalf("unexpected servers: %v", servers)
	}

	paths := doc["paths"].(map[string]any)
	opItem, ok := paths["/v2/billing/invoices"].(map[string]any)
	if !ok {
		t.Fatalf("expected /v2/billing/invoices in paths, got %v", paths)
	}
	getOp := opItem["get"].(map[string]any)
	descs := map[string]string{}
	for _, item := range getOp["parameters"].([]any) {
		pm := item.(map[string]any)
		if pm["in"] == "query" {
			if d, ok := pm["schema"].(map[string]any)["description"].(string); ok {
				descs[pm["name"].(string)] = d
			}
		}
	}
	if descs["p"] != "Values outside 1..321 return an empty list." || descs["s"] != "Values outside 1..123 return an empty list." {
		t.Fatalf("unexpected pagination descriptions: %v", descs)
	}
}

func TestRunRejectsInvalidConfiguredModulePath(t *testing.T) {
	for _, tc := range []struct {
		name string
		yaml string
	}{
		{name: "non_string", yaml: "billing:\n  path: 123\n"},
		{name: "trailing_slash", yaml: "billing:\n  path: \"/billing/\"\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			confDir := filepath.Join(dir, "conf")
			recDir := filepath.Join(dir, "rec")
			srcDir := filepath.Join(dir, "internal")
			outPath := filepath.Join(dir, "openapi.yaml")

			for _, d := range []string{confDir, recDir, srcDir} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(confDir, "billing.yml"), []byte(tc.yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			line := `{"kind":"route","tag":"billing","module":"/billing","path_config_key":"billing.path","method":"GET","path":"/invoices"}` + "\n"
			if err := os.WriteFile(filepath.Join(recDir, "rec-1.jsonl"), []byte(line), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := run(recDir, srcDir, confDir, outPath, "billing API"); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestRunErrorsAndPathHelpers(t *testing.T) {
	dir := t.TempDir()
	if err := run(filepath.Join(dir, "missing-rec"), dir, dir, filepath.Join(dir, "openapi.yaml"), "API"); err == nil {
		t.Fatal("expected error for missing input directory")
	}

	if got := joinPath("", "/items"); got != "/items" {
		t.Fatalf("joinPath empty base = %q", got)
	}
	if got := joinPath("/auth", "/"); got != "/auth" {
		t.Fatalf("joinPath root child = %q", got)
	}
	if got := joinPath("/auth", "/auth/login"); got != "/auth/login" {
		t.Fatalf("joinPath already prefixed = %q", got)
	}
	if got := joinPath("/auth", "/login"); got != "/auth/login" {
		t.Fatalf("joinPath prefixed = %q", got)
	}
}
