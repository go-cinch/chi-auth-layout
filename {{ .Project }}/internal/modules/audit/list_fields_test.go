package audit

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/auditctx"
	"{{ .Computed.module_name_final }}/internal/common/report"
)

func TestListFieldProjection(t *testing.T) {
	t.Parallel()
	m, _ := openModule(t)
	now := time.Now().UnixMilli()
	mustRecord(t, m, auditctx.Event{
		Kind:       "login",
		Username:   "",
		Module:     "auth",
		Method:     http.MethodPost,
		Path:       "/pub/login",
		Status:     200,
		OccurredAt: now,
	})

	input := Filter{Fields: report.Fields{"username"}, Kind: "login", From: auditTime(now - 1000), To: auditTime(now + 1000)}
	value, err := m.List(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if len(value.Items) != 1 {
		t.Fatalf("items: %+v", value)
	}
	encoded, err := json.Marshal(value.Items[0])
	if err != nil || string(encoded) != `{"username":""}` {
		t.Fatalf("projection: %s %v", encoded, err)
	}

	for _, fields := range []report.Fields{
		{}, {"unknown"}, {"username", "username"},
	} {
		input.Fields = fields
		if _, err := m.List(t.Context(), input); err == nil {
			t.Fatal("accepted invalid selector")
		}
	}

	handler := m.HTTP()
	for _, query := range []string{"f=", "f=unknown", "f=username,username", "f=username,", "f=username&f=username", "f=Key"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/login?"+query, nil))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", query, response.Code, response.Body.String())
		}
	}

	// An empty selected page retains the normal pagination envelope.
	emptyInput := Filter{Fields: report.Fields{"username"}, Kind: "login", From: auditTime(1), To: auditTime(1000)}
	value, err = m.List(t.Context(), emptyInput)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err = json.Marshal(value)
	if err != nil || string(encoded) != `{"items":[],"t":0,"p":1,"s":1}` {
		t.Fatalf("empty page: %s %v", encoded, err)
	}
}
