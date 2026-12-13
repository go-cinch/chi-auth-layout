package msg

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/report"
)

func TestListFieldProjection(t *testing.T) {
	t.Parallel()
	m, _ := testModule(t)
	ctx := t.Context()

	// Empty selected page retains the normal pagination envelope.
	empty, err := m.ListSent(ctx, ListInput{Fields: report.Fields{"title"}})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(empty)
	if err != nil || string(encoded) != `{"items":[],"t":0,"p":1,"s":1}` {
		t.Fatalf("empty page: %s %v", encoded, err)
	}

	// Create a message and verify single-field projection marshals only that field.
	if _, err := m.Create(ctx, 1, CreateInput{Title: "Projected Title", Content: "Body text", Type: "notice", Scope: "all"}); err != nil {
		t.Fatal(err)
	}
	value, err := m.ListSent(ctx, ListInput{Fields: report.Fields{"title"}})
	if err != nil || len(value.Items) != 1 {
		t.Fatalf("items: %+v %v", value, err)
	}
	encoded, err = json.Marshal(value.Items[0])
	if err != nil || string(encoded) != `{"title":"Projected Title"}` {
		t.Fatalf("projection: %s %v", encoded, err)
	}

	for _, fields := range []report.Fields{
		{},
		{"unknown"},
		{"title", "title"},
	} {
		if _, err := m.ListSent(ctx, ListInput{Fields: fields}); err == nil {
			t.Fatalf("accepted invalid selector %v", fields)
		}
	}

	handler := m.HTTP()
	for _, query := range []string{"f=", "f=unknown", "f=title,title", "f=title,", "f=title&f=title", "f=Key"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/sent?"+query, nil))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", query, response.Code, response.Body.String())
		}
	}
}

func TestMessagePreviewAndPersonalReceiptProjection(t *testing.T) {
	t.Parallel()
	m, _ := testModule(t)
	ctx := t.Context()

	longContent := strings.Repeat("x", 200)
	created, err := m.Create(ctx, 1, CreateInput{
		Title:        "Long Message",
		Content:      longContent,
		Type:         "notice",
		Scope:        "targeted",
		RecipientIDs: []int64{7},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantSummary := longContent[:160]

	// Before read: both inbox and sent return read_at: null and 160-char summary.
	for _, sent := range []bool{false, true} {
		input := ListInput{Fields: report.Fields{"summary", "read_at", "id"}}
		var value *ListResult
		if sent {
			value, err = m.ListSent(ctx, input)
		} else {
			value, err = m.List(ctx, 7, input)
		}
		if err != nil || len(value.Items) != 1 {
			t.Fatalf("sent=%v: %+v %v", sent, value, err)
		}
		var decoded map[string]any
		raw, err := json.Marshal(value.Items[0])
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		if len(decoded) != 3 || decoded["id"] != float64(created.ID) || decoded["read_at"] != nil || decoded["summary"] != wantSummary {
			t.Fatalf("sent=%v unexpected projection: %s", sent, raw)
		}
	}

	// After user 7 reads the message: inbox projection exposes non-null read_at, while sent remains null.
	if err := m.Read(ctx, 7, created.ID); err != nil {
		t.Fatal(err)
	}
	inboxRead, err := m.List(ctx, 7, ListInput{Fields: report.Fields{"id", "read_at"}})
	if err != nil || len(inboxRead.Items) != 1 || inboxRead.Items[0].ReadAt == nil {
		t.Fatalf("inbox read_at projection: %+v %v", inboxRead, err)
	}
	sentRead, err := m.ListSent(ctx, ListInput{Fields: report.Fields{"id", "read_at"}})
	if err != nil || len(sentRead.Items) != 1 || sentRead.Items[0].ReadAt != nil {
		t.Fatalf("sent read_at must stay nil: %+v %v", sentRead, err)
	}
}
