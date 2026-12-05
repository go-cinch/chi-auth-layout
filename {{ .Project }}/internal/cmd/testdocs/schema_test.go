package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSchemaNodeObserveAndToOpenAPI(t *testing.T) {
	// Empty / null-only node preserves nullable without inventing a type.
	nullOnly := newSchemaNode()
	nullOnly.observe(nil)
	gotNull := nullOnly.toOpenAPI()
	if gotNull["nullable"] != true || len(gotNull) != 1 {
		t.Fatalf("null-only schema = %v", gotNull)
	}

	// Integer and floating-point numbers widen cleanly to number without oneOf.
	numNode := newSchemaNode()
	numNode.observe(json.Number("10"))
	numNode.observe(json.Number("10.5"))
	gotNum := numNode.toOpenAPI()
	if gotNum["type"] != "number" {
		t.Fatalf("widened number schema = %v", gotNum)
	}

	// Mixed incompatible scalar types produce deterministic oneOf + nullable.
	mixed := newSchemaNode()
	mixed.observe("hello")
	mixed.observe(true)
	mixed.observe(nil)
	gotMixed := mixed.toOpenAPI()
	oneOf, ok := gotMixed["oneOf"].([]map[string]any)
	if !ok || len(oneOf) != 2 || gotMixed["nullable"] != true {
		t.Fatalf("mixed schema = %v", gotMixed)
	}
	if oneOf[0]["type"] != "boolean" || oneOf[1]["type"] != "string" {
		t.Fatalf("unexpected oneOf order: %v", oneOf)
	}

	// RFC3339 strings keep date-time format until a non-timestamp string is observed.
	tsNode := newSchemaNode()
	tsNode.observe("2026-01-02T03:04:05Z")
	if tsNode.toOpenAPI()["format"] != "date-time" {
		t.Fatalf("expected date-time format, got %v", tsNode.toOpenAPI())
	}
	tsNode.observe("plain")
	if _, hasFmt := tsNode.toOpenAPI()["format"]; hasFmt {
		t.Fatalf("plain string should clear date-time format: %v", tsNode.toOpenAPI())
	}
}

func TestASTExprSchemaEmbeddedRecursiveMapsAndBytes(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"modules/base/types.go": `package base

type CrossBase struct {
	TenantID string ` + "`json:\"tenant_id\"`" + `
}
`,
		"modules/demo/types.go": `package demo

import (
	"encoding/json"
	"time"

	"example.com/demo/internal/modules/base"
)

type LocalBase struct {
	ID int64 ` + "`json:\"id\"`" + `
}

type Node struct {
	LocalBase
	*base.CrossBase
	Secret    string            ` + "`json:\"-\"`" + `
	Raw       json.RawMessage   ` + "`json:\"raw\"`" + `
	Payload   []byte            ` + "`json:\"payload\"`" + `
	Labels    map[string]string ` + "`json:\"labels\"`" + `
	Dynamic   map[string]any    ` + "`json:\"dynamic\"`" + `
	CreatedOn *time.Time        ` + "`json:\"created_on,omitempty\"`" + `
	Next      *Node             ` + "`json:\"next,omitempty\"`" + `
	unexp     string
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
	pkg := idx.byRel["modules/demo"]
	schema := idx.astExprSchema(typeExprRef{pkg: pkg, file: pkg.typeFiles["Node"], expr: pkg.types["Node"]}, map[string]bool{})
	props, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("expected object properties, got %v", schema)
	}

	// Same-package and cross-package embedded struct fields are flattened.
	if props["id"] == nil || props["tenant_id"] == nil {
		t.Fatalf("missing embedded fields in %v", props)
	}
	// json:"-" and unexported fields are excluded.
	if _, exists := props["Secret"]; exists {
		t.Fatal("json:\"-\" field should be excluded")
	}
	if _, exists := props["unexp"]; exists {
		t.Fatal("unexported field should be excluded")
	}
	// []byte maps to base64 byte string.
	payload := props["payload"].(map[string]any)
	if payload["type"] != "string" || payload["format"] != "byte" {
		t.Fatalf("unexpected []byte schema: %v", payload)
	}
	// map[string]string maps to object with additionalProperties.
	labels := props["labels"].(map[string]any)
	if labels["type"] != "object" || labels["additionalProperties"].(map[string]any)["type"] != "string" {
		t.Fatalf("unexpected map[string]string schema: %v", labels)
	}
	// map[string]any and json.RawMessage defer to empty schema so runtime capture fills them.
	if len(props["dynamic"].(map[string]any)) != 0 || len(props["raw"].(map[string]any)) != 0 {
		t.Fatalf("expected untyped dynamic/raw fields, got dynamic=%v raw=%v", props["dynamic"], props["raw"])
	}
	// Pointer time.Time maps to nullable date-time.
	createdOn := props["created_on"].(map[string]any)
	if createdOn["format"] != "date-time" || createdOn["nullable"] != true {
		t.Fatalf("unexpected *time.Time schema: %v", createdOn)
	}
	// Self-recursive pointer resolves without infinite recursion.
	next := props["next"].(map[string]any)
	if next["type"] != "object" || next["nullable"] != true {
		t.Fatalf("unexpected recursive schema: %v", next)
	}
}

func TestMergeSchemaMapsAndHelpers(t *testing.T) {
	base := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"items": map[string]any{
				"type":  "array",
				"items": map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "integer"}}},
			},
		},
		"additionalProperties": map[string]any{"type": "string"},
	}
	override := map[string]any{
		"type":     "object",
		"nullable": true,
		"properties": map[string]any{
			"items": map[string]any{
				"type":     "array",
				"nullable": true,
				"items":    map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}}},
			},
		},
		"additionalProperties": map[string]any{"type": "string", "nullable": true},
	}

	merged := mergeSchemaMaps(base, override)
	if merged["nullable"] != true {
		t.Fatalf("expected nullable preserved on merge: %v", merged)
	}
	items := merged["properties"].(map[string]any)["items"].(map[string]any)
	itemProps := items["items"].(map[string]any)["properties"].(map[string]any)
	if itemProps["id"] == nil || itemProps["name"] == nil || items["nullable"] != true {
		t.Fatalf("nested array/object merge failed: %v", items)
	}
	if merged["additionalProperties"].(map[string]any)["nullable"] != true {
		t.Fatalf("additionalProperties merge failed: %v", merged["additionalProperties"])
	}

	if !isEmptyObject(map[string]any{}) || isEmptyObject(map[string]any{"a": 1}) || isEmptyObject("x") {
		t.Fatal("unexpected isEmptyObject behavior")
	}
	if !isStandardErrorObject(map[string]any{"error_code": "BAD", "msg": "bad"}) {
		t.Fatal("expected standard error object match")
	}
	if isStandardErrorObject(map[string]any{"error_code": "BAD", "msg": "bad", "extra": 1}) {
		t.Fatal("extra key should not match standard error object")
	}

	if got := inferScalarSchema([]string{"", ""}); got["type"] != "string" {
		t.Fatalf("empty values schema = %v", got)
	}
	if got := inferScalarSchema([]string{"1", "42"}); got["type"] != "integer" {
		t.Fatalf("int values schema = %v", got)
	}
	if got := inferScalarSchema([]string{"true", "false"}); got["type"] != "boolean" {
		t.Fatalf("bool values schema = %v", got)
	}
	if got := inferScalarSchema([]string{"1", "abc"}); got["type"] != "string" {
		t.Fatalf("mixed values schema = %v", got)
	}
}
