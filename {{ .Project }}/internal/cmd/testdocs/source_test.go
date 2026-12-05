package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadSourceIndexSkipsNonProductionPackagesAndResolvesDeps(t *testing.T) {
	if idx := loadSourceIndex(""); len(idx.packages) != 0 {
		t.Fatalf("empty root loaded packages: %v", idx.packages)
	}
	if idx := loadSourceIndex(filepath.Join(t.TempDir(), "missing")); len(idx.packages) != 0 {
		t.Fatalf("missing root loaded packages: %v", idx.packages)
	}

	root := t.TempDir()
	files := map[string]string{
		"common/authn/headers.go": `package authn

const HeaderCode = "X-Code"
const MaxAttempts = 5
`,
		"modules/item/http.go": `package item

import (
	"net/http"

	a "example.com/demo/internal/common/authn"
)

type Module struct{}

const localHeader = "X-Local"

func (m *Module) Get(w http.ResponseWriter, r *http.Request) {
	_ = a.HeaderCode
	_ = localHeader
}

func (m *Module) Routes() http.HandlerFunc {
	outer := func(w http.ResponseWriter, r *http.Request) {
		inner := func() {
			_ = r.Method
		}
		inner()
	}
	return outer
}

func TopLevelHandler(w http.ResponseWriter, r *http.Request) {}
`,
		"modules/item/http_test.go": `package item

func IgnoredTestFunc() {}
`,
		"modules/item/item.pb.go": `package item

func IgnoredProtoFunc() {}
`,
		"cmd/tool/main.go": `package main

func main() {}
`,
		"docs/docs.go": `package docs

func IgnoredDocsFunc() {}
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
	if _, skipped := idx.byRel["cmd/tool"]; skipped {
		t.Fatal("cmd package should be skipped")
	}
	if _, skipped := idx.byRel["docs"]; skipped {
		t.Fatal("docs package should be skipped")
	}

	itemPkg := idx.byRel["modules/item"]
	if itemPkg == nil {
		t.Fatal("expected modules/item package")
	}
	if _, ok := itemPkg.funcs["IgnoredTestFunc"]; ok {
		t.Fatal("_test.go should be ignored")
	}
	if _, ok := itemPkg.funcs["IgnoredProtoFunc"]; ok {
		t.Fatal(".pb.go should be ignored")
	}

	authnPkg := idx.byRel["common/authn"]
	if authnPkg == nil || authnPkg.consts["HeaderCode"] != "X-Code" || authnPkg.consts["MaxAttempts"] != "5" {
		t.Fatalf("unexpected authn constants: %+v", authnPkg)
	}

	itemFile := itemPkg.funcs["TopLevelHandler"].file
	dep := idx.resolveDep(itemPkg, itemFile, "a")
	if dep != authnPkg {
		t.Fatalf("resolveDep(a) = %v, want authnPkg", dep)
	}
	if got := idx.resolveDep(nil, nil, "a"); got != nil {
		t.Fatalf("resolveDep(nil) = %v, want nil", got)
	}
}

func TestFindHandlerResolvesMethodsFuncsClosuresAndLineFallbacks(t *testing.T) {
	root := t.TempDir()
	modDir := filepath.Join(root, "modules", "item")
	if err := os.MkdirAll(modDir, 0o755); err != nil {
		t.Fatal(err)
	}
	handlerFile := filepath.Join(modDir, "http.go")
	src := `package item

import "net/http"

type Module struct{}

func (m *Module) Get(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
}

func (m *Module) MakeHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		nested := func() {
			w.WriteHeader(http.StatusAccepted)
		}
		nested()
	}
}

func Standalone(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}
`
	if err := os.WriteFile(handlerFile, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	idx := loadSourceIndex(root)

	// Method value resolved by symbol name even without handlerFile.
	methodTarget := idx.findHandler("example.com/demo/internal/modules/item.(*Module).Get-fm", "", 0)
	if methodTarget == nil || methodTarget.recvType != "Module" || methodTarget.recvName != "m" {
		t.Fatalf("unexpected method target: %+v", methodTarget)
	}

	// Top-level package function resolved by symbol name.
	funcTarget := idx.findHandler("example.com/demo/internal/modules/item.Standalone", "", 0)
	if funcTarget == nil || funcTarget.recvType != "" {
		t.Fatalf("unexpected standalone target: %+v", funcTarget)
	}

	// Nested closure picks the innermost enclosing closure containing the line.
	innerClosure := idx.findHandler("example.com/demo/internal/modules/item.(*Module).MakeHandler.func1.1", handlerFile, 14)
	if innerClosure == nil || innerClosure.recvType != "Module" || innerClosure.body == nil {
		t.Fatalf("unexpected inner closure target: %+v", innerClosure)
	}
	outerClosure := idx.findHandler("example.com/demo/internal/modules/item.(*Module).MakeHandler.func1", handlerFile, 12)
	if outerClosure == nil || outerClosure.body == innerClosure.body {
		t.Fatalf("expected distinct outer closure target, got %+v", outerClosure)
	}

	// Line-range fallback resolves methods and top-level functions when symbol name is absent.
	methodByLine := idx.findHandler("", handlerFile, 8)
	if methodByLine == nil || methodByLine.recvType != "Module" {
		t.Fatalf("expected method by line, got %+v", methodByLine)
	}
	funcByLine := idx.findHandler("", handlerFile, 21)
	if funcByLine == nil || funcByLine.recvType != "" {
		t.Fatalf("expected standalone func by line, got %+v", funcByLine)
	}

	if got := idx.findHandler("", filepath.Join(root, "modules", "unknown", "http.go"), 1); got != nil {
		t.Fatalf("expected nil for unknown package, got %+v", got)
	}
}
