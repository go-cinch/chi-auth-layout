package dictionary

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestManagementSummary(t *testing.T) {
	t.Parallel()
	m, _, store := newTestModule(t)
	ctx := t.Context()

	dbtest.Exec(t, store, `DELETE FROM t_dictionary`)
	disabled := false
	for _, input := range []CreateDictionaryInput{
		{Key: "SUM_ENABLED_1", Name: "Enabled 1", Value: json.RawMessage(`{}`)},
		{Key: "SUM_ENABLED_2", Name: "Enabled 2", Value: json.RawMessage(`{}`)},
		{Key: "SUM_DISABLED_1", Name: "Disabled 1", Value: json.RawMessage(`{}`), Enabled: &disabled},
	} {
		if _, err := m.Create(ctx, input); err != nil {
			t.Fatal(err)
		}
	}

	value, err := m.Summary(ctx)
	if err != nil || value.Total != 3 || len(value.Counts) != 2 || value.Counts["enabled"] != 2 || value.Counts["disabled"] != 1 || value.Trend == nil || value.Groups == nil {
		t.Fatalf("summary: %#v %v", value, err)
	}

	totalOnly, err := m.Summary(ctx, "total")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(totalOnly)
	if err != nil || string(data) != `{"total":3}` {
		t.Fatal(string(data), err)
	}
	if _, err := m.Summary(ctx, "unknown"); err == nil {
		t.Fatal("accepted unknown field")
	}

	rawModule, _, _ := newTestModuleWithStore(t, dbtest.OpenRaw(t))
	if _, err := rawModule.Summary(ctx); err == nil {
		t.Fatal("query error ignored")
	}
}

func TestManagementSummaryHTTP(t *testing.T) {
	t.Parallel()
	m, _, store := newTestModule(t)
	dbtest.Exec(t, store, `DELETE FROM t_dictionary`)
	handler := m.HTTP()

	request := func(h http.Handler, target string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
		if w.Code != want {
			t.Fatalf("%s: %d %s", target, w.Code, w.Body.String())
		}
		return w.Body.String()
	}

	request(handler, "/summary?q=x", http.StatusBadRequest)
	for _, q := range []string{"f=", "f=total&f=counts", "f=unknown", "f=total,total"} {
		request(handler, "/summary?"+q, http.StatusBadRequest)
	}
	request(handler, "/summary?q=%zz", http.StatusBadRequest)

	body := request(handler, "/summary", http.StatusOK)
	if !strings.Contains(body, `"total":0`) || !strings.Contains(body, `"groups":[]`) || !strings.Contains(body, `"trend":[]`) {
		t.Fatal(body)
	}

	selected := request(handler, "/summary?f=total", http.StatusOK)
	if strings.TrimSpace(selected) != `{"total":0}` {
		t.Fatalf("selected summary: %s", selected)
	}

	rawModule, _, _ := newTestModuleWithStore(t, dbtest.OpenRaw(t))
	request(rawModule.HTTP(), "/summary", http.StatusInternalServerError)
}
