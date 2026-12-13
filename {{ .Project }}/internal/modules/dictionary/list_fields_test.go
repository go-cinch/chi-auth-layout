package dictionary

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestListFieldProjection(t *testing.T) {
	t.Parallel()
	m, _, store := newTestModule(t)
	ctx := t.Context()

	dbtest.Exec(t, store, `DELETE FROM t_dictionary`)
	if _, err := m.Create(ctx, CreateDictionaryInput{Key: "PROJ_KEY", Name: "Projected", Value: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}

	input := ListDictionariesInput{Fields: report.Fields{"key"}}
	value, err := m.List(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if len(value.Items) != 1 {
		t.Fatalf("items: %+v", value)
	}
	encoded, err := json.Marshal(value.Items[0])
	if err != nil || string(encoded) != `{"key":"PROJ_KEY"}` {
		t.Fatalf("projection: %s %v", encoded, err)
	}

	for _, fields := range []report.Fields{
		{},
		{"unknown"},
		{"key", "key"},
	} {
		input.Fields = fields
		if _, err := m.List(ctx, input); err == nil {
			t.Fatal("accepted invalid selector")
		}
	}

	handler := m.HTTP()
	for _, query := range []string{"f=", "f=unknown", "f=key,key", "f=key,", "f=key&f=key", "f=Key"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/?"+query, nil))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", query, response.Code, response.Body.String())
		}
	}

	// Valid HTTP projection returns only the selected field.
	okResp := httptest.NewRecorder()
	handler.ServeHTTP(okResp, httptest.NewRequest(http.MethodGet, "/?f=key", nil))
	if okResp.Code != http.StatusOK || !strings.Contains(okResp.Body.String(), `[{"key":"PROJ_KEY"}]`) {
		t.Fatalf("http projection: %d %s", okResp.Code, okResp.Body.String())
	}

	// An empty selected page retains the normal pagination envelope.
	dbtest.Exec(t, store, `DELETE FROM t_dictionary`)
	input.Fields = report.Fields{"key"}
	value, err = m.List(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err = json.Marshal(value)
	if err != nil || string(encoded) != `{"items":[],"t":0,"p":1,"s":1}` {
		t.Fatalf("empty page: %s %v", encoded, err)
	}
}

func TestDictionarySelectedValuePreservesJSON(t *testing.T) {
	t.Parallel()
	m, _, store := newTestModule(t)
	ctx := t.Context()

	for i, tc := range []struct {
		key, raw string
	}{
		{"JSON_NULL", `null`},
		{"JSON_NESTED", `{"nested":[false,0,""]}`},
	} {
		dbtest.Exec(t, store, `DELETE FROM t_dictionary`)
		if _, err := m.Create(ctx, CreateDictionaryInput{Key: tc.key, Name: tc.key, Value: json.RawMessage(tc.raw)}); err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		value, err := m.List(ctx, ListDictionariesInput{Fields: report.Fields{"value"}})
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(value.Items[0])
		if err != nil {
			t.Fatal(err)
		}
		var got, want map[string]any
		if err := json.Unmarshal(encoded, &got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(`{"value":`+tc.raw+`}`), &want); err != nil {
			t.Fatal(err)
		}
		gotNorm, _ := json.Marshal(got)
		wantNorm, _ := json.Marshal(want)
		if string(gotNorm) != string(wantNorm) {
			t.Fatalf("got %s, want %s", gotNorm, wantNorm)
		}
	}
}
