package msg

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestManagementSummary(t *testing.T) {
	t.Parallel()
	m, store := testModule(t)
	ctx := t.Context()

	// Empty table returns zero counts and non-nil slices.
	empty, err := m.SentSummary(ctx)
	if err != nil || empty.Total != 0 || len(empty.Counts) != 5 || empty.Trend == nil || empty.Groups == nil {
		t.Fatalf("empty summary: %#v %v", empty, err)
	}

	// Create 1 broadcast notice, 1 targeted system, 1 withdrawn notice (excluded), and 1 expired broadcast (included).
	b1, err := m.Create(ctx, 1, CreateInput{Title: "n1", Content: "body", Type: "notice", Scope: "all"})
	if err != nil {
		t.Fatal(err)
	}
	t1, err := m.Create(ctx, 1, CreateInput{Title: "s1", Content: "body", Type: "system", Scope: "targeted", RecipientIDs: []int64{2}})
	if err != nil {
		t.Fatal(err)
	}
	w1, err := m.Create(ctx, 1, CreateInput{Title: "w1", Content: "body", Type: "notice", Scope: "all"})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteSent(ctx, w1.ID); err != nil {
		t.Fatal(err)
	}
	// Insert an already-expired non-withdrawn notice directly to confirm expired messages remain in SentSummary.
	past := time.Now().Add(-time.Hour).UnixMilli()
	dbtest.Exec(t, store, `INSERT INTO t_msg (title, content, type, scope, sender_id, published_at, expired_at) VALUES ('exp', 'body', 2, 1, 1, $1, $2)`, past-1000, past)

	summary, err := m.SentSummary(ctx)
	if err != nil || summary.Total != 3 || summary.Counts["notice"] != 2 || summary.Counts["system"] != 1 || summary.Counts["all"] != 2 || summary.Counts["targeted"] != 1 || summary.Counts["latest_published_at"] < max(b1.PublishedAt, t1.PublishedAt) {
		t.Fatalf("summary: %#v %v", summary, err)
	}

	// Selected field projection ("total" only) omits counts/groups/trend.
	totalOnly, err := m.SentSummary(ctx, "total")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(totalOnly)
	if err != nil || string(data) != `{"total":3}` {
		t.Fatalf("total-only projection: %s %v", data, err)
	}
	if _, err := m.SentSummary(ctx, "unknown"); err == nil {
		t.Fatal("accepted unknown field")
	}

	// DB failure on raw schema propagates cleanly.
	if _, err := rawTestModule(t).SentSummary(ctx); err == nil {
		t.Fatal("expected SentSummary DB error on raw schema")
	}
}

func TestManagementSummaryHTTP(t *testing.T) {
	t.Parallel()
	m, _ := testModule(t)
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

	request(handler, "/sent/summary?q=x", http.StatusBadRequest)
	for _, q := range []string{"f=", "f=total&f=counts", "f=unknown", "f=total,total"} {
		request(handler, "/sent/summary?"+q, http.StatusBadRequest)
	}
	request(handler, "/sent/summary?q=%zz", http.StatusBadRequest)

	body := request(handler, "/sent/summary", http.StatusOK)
	if !strings.Contains(body, `"total":0`) || !strings.Contains(body, `"groups":[]`) || !strings.Contains(body, `"trend":[]`) {
		t.Fatal(body)
	}
	totalBody := request(handler, "/sent/summary?f=total", http.StatusOK)
	if strings.TrimSpace(totalBody) != `{"total":0}` {
		t.Fatalf("total-only HTTP body: %s", totalBody)
	}

	request(rawTestModule(t).HTTP(), "/sent/summary", http.StatusInternalServerError)
}

func TestSentMessageQuery(t *testing.T) {
	t.Parallel()
	m, _ := testModule(t)
	ctx := t.Context()

	if _, err := m.Create(ctx, 1, CreateInput{Title: "Upgrade 100%_! Guide", Content: "details", Type: "notice", Scope: "all"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, 1, CreateInput{Title: "Upgrade 100XX Guide", Content: "other", Type: "notice", Scope: "all"}); err != nil {
		t.Fatal(err)
	}

	if value, err := m.ListSent(ctx, ListInput{Query: " 100%_! "}); err != nil || value.Total != 1 || value.Items[0].Title != "Upgrade 100%_! Guide" {
		t.Fatalf("escaped sent query: %#v %v", value, err)
	}
	handler := m.HTTP()
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/sent?q=one&q=two", nil))
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/sent?q=upgrade", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"t":2`) {
		t.Fatal(w.Code, w.Body.String())
	}
}
