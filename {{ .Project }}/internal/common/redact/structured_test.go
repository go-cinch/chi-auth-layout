package redact

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStructuredHidesNestedSecrets(t *testing.T) {
	input := map[string]any{"safe": "visible", "password": "hidden", "nested": []any{map[string]any{"refresh_token": "hidden", "jwk": map[string]any{"n": "hidden"}}, `{"secret":"hidden"}`}, "count": 42, "blank": ""}
	result, err := json.Marshal(New().Structured(input))
	if err != nil || strings.Contains(string(result), "hidden") || !strings.Contains(string(result), "visible") {
		t.Fatal(string(result), err)
	}
	if input["password"] != "hidden" {
		t.Fatal("input mutated")
	}
}

func TestStructuredStripsNullBytes(t *testing.T) {
	input := map[string]any{
		"a\x00b":       "val\x00ue",
		"pass\x00word": "secret-value",
		"nested":       []any{`{"k\u0000":"v\u0000","pass\u0000word":"nested-secret"}`, "plain\x00item"},
	}
	encoded, err := json.Marshal(New().Structured(input))
	if err != nil {
		t.Fatal(err)
	}
	text := string(encoded)
	if strings.Contains(text, `\u0000`) || strings.Contains(text, "secret-value") || strings.Contains(text, "nested-secret") {
		t.Fatalf("unexpected marshaled output: %s", text)
	}
	if !strings.Contains(text, `"ab":"value"`) || !strings.Contains(text, `"password":"[redacted]"`) || !strings.Contains(text, `"k":"v"`) {
		t.Fatalf("missing sanitized fields: %s", text)
	}
}
