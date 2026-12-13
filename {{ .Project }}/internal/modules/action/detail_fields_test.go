package action

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

type detailCatalogSpy struct {
	CatalogSource
	selections [][]string
}

func (*detailCatalogSpy) Current() localization.Catalog {
	panic("selected details must not copy the complete catalog")
}

func (s *detailCatalogSpy) Select(fields []string) localization.Catalog {
	s.selections = append(s.selections, append([]string{}, fields...))
	return s.CatalogSource.Select(fields)
}

func TestDetailIdentitySelectionSkipsCatalog(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearActions(t, store)
	id := insertActionRow(t, store, "ABCDEFGH", "admin:demo:record", "admin:read:demo:record", `{"bindings":[{"resource_key":"admin:demo:record","operation":"read","feature_keys":null}]}`)

	m.catalogSource = unneededCatalogSource{}
	value, err := m.GetSelected(t.Context(), id, report.Fields{"scope", "word", "group", "code", "updated_at", "created_at", "id"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 7 || got["code"] != "ABCDEFGH" || got["group"] != "admin:demo:record" || got["word"] != "admin:read:demo:record" || got["scope"] != "admin" {
		t.Fatalf("identity response: %s", raw)
	}
}

func TestDetailSelectionMatchesFullResponseAndLoadsOnlyDependencies(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearActions(t, store)
	id := insertActionRow(t, store, "ABCDEFGH", "admin:demo:record", "admin:read:demo:record", `{"bindings":[{"resource_key":"admin:demo:record","operation":"read","feature_keys":null}]}`)

	full, err := m.GetSelected(t.Context(), id, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}
	var expected map[string]json.RawMessage
	if err := json.Unmarshal(raw, &expected); err != nil {
		t.Fatal(err)
	}
	spy := &detailCatalogSpy{CatalogSource: m.catalogSource}
	m.catalogSource = spy
	for _, field := range []string{"name", "names", "config"} {
		t.Run(field, func(t *testing.T) {
			wantedCatalog := []string{"resource_catalog"}
			if field == "name" {
				wantedCatalog = []string{"frontend_messages", "default_locale"}
			}
			if field == "names" {
				wantedCatalog = []string{"frontend_messages", "locales"}
			}
			spy.selections = nil
			value, err := m.GetSelected(t.Context(), id, report.Fields{field})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(spy.selections, [][]string{wantedCatalog}) {
				t.Fatalf("catalog dependencies: %v, want %v", spy.selections, wantedCatalog)
			}
			actual, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			var selected map[string]json.RawMessage
			if err := json.Unmarshal(actual, &selected); err != nil {
				t.Fatal(err)
			}
			if len(selected) != 1 || string(selected[field]) != string(expected[field]) {
				t.Fatalf("%s: selected %s, full %s", field, actual, raw)
			}
		})
	}
}

func TestDetailEmptyNamesRemainObject(t *testing.T) {
	t.Parallel()
	// An empty selected map must not inherit the full response's omitempty.
	value := Action{selectedFields: report.Fields{"names"}, Names: map[string]string{}}
	encoded, err := json.Marshal(value)
	if err != nil || string(encoded) != `{"names":{}}` {
		t.Fatalf("empty names: %s %v", encoded, err)
	}
	value.Names = nil
	encoded, err = json.Marshal(value)
	if err != nil || string(encoded) != `{"names":{}}` {
		t.Fatalf("nil names: %s %v", encoded, err)
	}
}

func TestDetailInvalidSelectionDoesNotAccessDependencies(t *testing.T) {
	t.Parallel()
	m := &Module{}
	for _, fields := range []report.Fields{ {}, {"unknown"}, {"id", "id"}} {
		if _, err := m.GetSelected(t.Context(), 4, fields); err == nil {
			t.Fatalf("accepted fields %v", fields)
		}
	}
	if _, err := m.GetSelected(t.Context(), 0, report.Fields{"id"}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestDetailFieldsHTTP(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearActions(t, store)
	id := insertActionRow(t, store, "DETAIL01", "admin:demo:record", "admin:read:demo:record", `{"bindings":[]}`)
	idStr := strconv.FormatInt(id, 10)
	handler := m.HTTP()
	request := func(path, query string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path+"?"+query, nil))
		if w.Code != want {
			t.Fatalf("%s?%s: status %d, body %s", path, query, w.Code, w.Body.String())
		}
		return w.Body.String()
	}

	for _, query := range []string{"f=", "f=unknown", "f=id,id", "f=id,", "f=id&f=name", "f=Name", "broken=%zz"} {
		request("/"+idStr, query, http.StatusBadRequest)
	}
	m.catalogSource = unneededCatalogSource{}
	if body := request("/"+idStr, "f=+id+", http.StatusOK); body != `{"id":`+idStr+`}` {
		t.Fatal(body)
	}
	request("/999999", "f=id", http.StatusNotFound)

	w := httptest.NewRecorder()
	newRawTestModule(t).HTTP().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/1?f=id", nil))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("detail 500: %d %s", w.Code, w.Body.String())
	}
}
