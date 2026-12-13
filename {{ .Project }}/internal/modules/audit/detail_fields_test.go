package audit

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/auditctx"
	"{{ .Computed.module_name_final }}/internal/common/report"
)

func TestDetailPayloadSelection(t *testing.T) {
	t.Parallel()
	m, store := openModule(t)
	mustRecord(t, m, auditctx.Event{
		Kind:       "login",
		Username:   "alice",
		Module:     "auth",
		Method:     http.MethodPost,
		Path:       "/pub/login",
		Status:     200,
		Header:     json.RawMessage(`{"user_agent":"test"}`),
		OccurredAt: time.Now().UnixMilli(),
	})
	id := latestEventID(t, store, "login")

	value, err := m.GetSelected(t.Context(), "login", id, report.Fields{"header", "id"})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded) != 2 || decoded["id"] != float64(id) {
		t.Fatalf("unexpected projected payload: %s", data)
	}
	header, _ := decoded["header"].(map[string]any)
	if header["user_agent"] != "test" {
		t.Fatalf("unexpected header: %s", data)
	}

	for _, fields := range []report.Fields{
		{},
		{"bad"},
		{"id", "id"},
	} {
		if _, err := m.GetSelected(t.Context(), "login", id, fields); err == nil {
			t.Fatal(fields)
		}
	}
	if _, err := m.GetSelected(t.Context(), "bad", id, report.Fields{"id"}); !errors.Is(err, ErrFilter) {
		t.Fatalf("bad kind: %v", err)
	}
	if _, err := m.GetSelected(t.Context(), "login", 0, report.Fields{"id"}); !errors.Is(err, ErrFilter) {
		t.Fatalf("bad id: %v", err)
	}
	if _, err := m.GetSelected(t.Context(), "login", 999999, report.Fields{"id"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing id: %v", err)
	}
	if _, err := openRawModule(t).GetSelected(t.Context(), "login", id, report.Fields{"id"}); err == nil {
		t.Fatal("lost database failure")
	}

	// Cover nullableRawJSONScanner branches.
	var target json.RawMessage
	scanner := scanNullableRawJSON(&target)
	for _, tc := range []struct {
		in   any
		want string
	}{
		{nil, "null"},
		{[]byte("   "), "null"},
		{[]byte(`{"a":1}`), `{"a":1}`},
		{"  ", "null"},
		{`{"b":2}`, `{"b":2}`},
	} {
		if err := scanner.Scan(tc.in); err != nil || string(target) != tc.want {
			t.Fatalf("Scan(%#v) = (%q, %v), want %q", tc.in, string(target), err, tc.want)
		}
	}
	if err := scanner.Scan(123); err == nil {
		t.Fatal("expected error scanning int into nullableRawJSONScanner")
	}
}
