package action

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestManagementSummary(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearActions(t, store)
	ctx := t.Context()

	insertActionRow(t, store, "SUMACT01", "admin:system:user", "admin:read:system:user", `{"bindings":[{"resource_key":"admin:system:user","operation":"read","feature_keys":["admin:system:user:query"]}]}`)
	insertActionRow(t, store, "SUMACT02", "admin:system:user", "admin:read:demo:record", `{"bindings":[{"resource_key":"admin:demo:record","operation":"read","feature_keys":[]}]}`)
	insertActionRow(t, store, "SUMACT03", "admin:demo:record", "admin:read:demo:empty", `{"bindings":[]}`)

	value, err := m.Summary(ctx)
	if err != nil || value.Total != 3 || len(value.Counts) != 3 ||
		value.Counts["resource"] != 1 || value.Counts["menu"] != 1 || value.Counts["button"] != 1 ||
		value.Trend == nil || len(value.Groups) != 2 {
		t.Fatalf("summary: %#v %v", value, err)
	}
	if value.Groups[0].Name != "admin:system:user" || value.Groups[0].Count != 2 || value.Groups[1].Name != "admin:demo:record" || value.Groups[1].Count != 1 {
		t.Fatalf("groups: %#v", value.Groups)
	}

	// Selected projections: total only, groups only, unknown field.
	totalOnly, err := m.Summary(ctx, "total")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(totalOnly)
	if err != nil || string(data) != `{"total":3}` {
		t.Fatalf("total only: %s %v", data, err)
	}
	groupsOnly, err := m.Summary(ctx, "groups")
	if err != nil || len(groupsOnly.Groups) != 2 {
		t.Fatalf("groups only: %#v %v", groupsOnly, err)
	}
	if _, err := m.Summary(ctx, "unknown"); err == nil {
		t.Fatal("accepted unknown field")
	}
	if _, err := newRawTestModule(t).Summary(ctx); err == nil {
		t.Fatal("expected summary error on empty schema")
	}
}

func TestManagementSummaryHTTP(t *testing.T) {
	t.Parallel()
	m, store := newTestModule(t)
	clearActions(t, store)
	handler := m.HTTP()
	request := func(target string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
		if w.Code != want {
			t.Fatalf("%s: %d %s", target, w.Code, w.Body.String())
		}
		return w.Body.String()
	}

	request("/summary?q=x", http.StatusBadRequest)
	for _, q := range []string{"f=", "f=total&f=counts", "f=unknown", "f=total,total"} {
		request("/summary?"+q, http.StatusBadRequest)
	}
	request("/summary?q=%zz", http.StatusBadRequest)

	body := request("/summary", http.StatusOK)
	if !strings.Contains(body, `"total":0`) || !strings.Contains(body, `"groups":[]`) || !strings.Contains(body, `"trend":[]`) {
		t.Fatal(body)
	}
	totalBody := request("/summary?f=total", http.StatusOK)
	if strings.TrimSpace(totalBody) != `{"total":0}` {
		t.Fatalf("totalBody: %s", totalBody)
	}

	w := httptest.NewRecorder()
	newRawTestModule(t).HTTP().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/summary", nil))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("summary 500: %d %s", w.Code, w.Body.String())
	}
}
