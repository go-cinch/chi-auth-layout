package dictionary

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestDeleteFailureLogIncludesCount(t *testing.T) {
	m, _, _ := newTestModuleWithStore(t, dbtest.OpenRaw(t))
	handler := m.HTTP()

	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/42,43", nil))
	var entry map[string]any
	if err := json.Unmarshal(output.Bytes(), &entry); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusInternalServerError || entry["count"] != float64(2) || entry["operation"] != "delete_dictionaries" || entry["outcome"] != "failure" || !strings.Contains(entry["msg"].(string), "delete 2 dictionaries failed") || entry["error"] == nil {
		t.Fatalf("failure log: %s", output.String())
	}
}

func TestDictionaryHTTP(t *testing.T) {
	t.Parallel()
	m, cache, store := newTestModule(t)
	if m.Name() != "/dictionary" || !m.Idempotent() {
		t.Fatal(m.Name())
	}
	handler := m.HTTP()
	request := func(method, target, body string, want int) string {
		t.Helper()
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(method, target, strings.NewReader(body)))
		if recorder.Code != want {
			t.Fatalf("%s %s: got %d body %s", method, target, recorder.Code, recorder.Body.String())
		}
		return recorder.Body.String()
	}

	request(http.MethodGet, "/pub/i18n", "", http.StatusNotFound)
	request(http.MethodGet, "/bad", "", http.StatusBadRequest)
	request(http.MethodGet, "/0", "", http.StatusBadRequest)
	request(http.MethodGet, "/999999", "", http.StatusNotFound)
	request(http.MethodPost, "/", `{}`, http.StatusBadRequest)
	request(http.MethodPost, "/", `{`, http.StatusBadRequest)

	// Every committed write must still respond 200 when cache invalidation fails.
	m.cache = &faultValueCache{ValueCache: cache, invalidate: func(context.Context) error { return errors.New("redis unavailable") }}
	createdBody := request(http.MethodPost, "/", `{"key":"TEST_VALUES","name":"Test Values","value":[1]}`, http.StatusOK)
	var created Dictionary
	if err := json.Unmarshal([]byte(createdBody), &created); err != nil || created.ID <= 0 {
		t.Fatalf("decode created dictionary: %s %v", createdBody, err)
	}
	idPath := fmt.Sprintf("/%d", created.ID)

	request(http.MethodPost, "/", `{"key":"TEST_VALUES","name":"Duplicate","value":[1]}`, http.StatusBadRequest)
	request(http.MethodGet, idPath, "", http.StatusOK)
	request(http.MethodPatch, "/bad", `{}`, http.StatusBadRequest)
	request(http.MethodPatch, idPath, `{`, http.StatusBadRequest)
	request(http.MethodPatch, idPath, `{}`, http.StatusBadRequest)
	request(http.MethodPatch, "/999999", `{"name":"Missing"}`, http.StatusNotFound)
	request(http.MethodPatch, idPath, `{"name":"Updated"}`, http.StatusOK)

	request(http.MethodDelete, "/bad", "", http.StatusBadRequest)
	request(http.MethodDelete, "/0", "", http.StatusBadRequest)
	tooMany := strings.TrimRight(strings.Repeat("1,", 101), ",")
	request(http.MethodDelete, "/"+tooMany, "", http.StatusBadRequest)

	request(http.MethodGet, "/?enabled=x", "", http.StatusBadRequest)
	request(http.MethodGet, "/?enabled=true&enabled=false", "", http.StatusBadRequest)
	request(http.MethodGet, "/?p=x", "", http.StatusBadRequest)
	request(http.MethodGet, "/?p=1&p=2", "", http.StatusBadRequest)
	request(http.MethodGet, "/?s=x", "", http.StatusBadRequest)
	request(http.MethodGet, "/?s=1&s=2", "", http.StatusBadRequest)
	request(http.MethodGet, "/?key=%zz", "", http.StatusBadRequest)

	body := request(http.MethodGet, "/?key=TEST_VALUES&enabled=true&p=1&s=10", "", http.StatusOK)
	if !strings.Contains(body, `"t":1`) || !strings.Contains(body, `"TEST_VALUES"`) {
		t.Fatalf("list body: %s", body)
	}

	// Protected dictionary delete returns 400.
	protectedID := lookupDictionaryID(t, store, UIPreferenceDictionaryKey)
	request(http.MethodDelete, fmt.Sprintf("/%d", protectedID), "", http.StatusBadRequest)

	request(http.MethodDelete, idPath, "", http.StatusOK)
	request(http.MethodDelete, "/999999", "", http.StatusNotFound)

	// Database errors surface as 500 across HTTP endpoints.
	rawModule, _, _ := newTestModuleWithStore(t, dbtest.OpenRaw(t))
	rawHandler := rawModule.HTTP()
	rawReq := func(method, target, body string) {
		t.Helper()
		w := httptest.NewRecorder()
		rawHandler.ServeHTTP(w, httptest.NewRequest(method, target, strings.NewReader(body)))
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("raw %s %s: got %d body %s", method, target, w.Code, w.Body.String())
		}
	}
	rawReq(http.MethodGet, "/1", "")
	rawReq(http.MethodGet, "/", "")
	rawReq(http.MethodPost, "/", `{"key":"RAW_KEY","name":"Raw","value":[1]}`)
	rawReq(http.MethodPatch, "/1", `{"name":"Raw"}`)
}

func TestDictionaryHTTPUpdateNullAndVersionConflict(t *testing.T) {
	t.Parallel()
	m, _, _ := newTestModule(t)
	handler := m.HTTP()

	created, err := m.Create(t.Context(), CreateDictionaryInput{
		Key:   "NULL_REV_TEST",
		Name:  "Test",
		Value: json.RawMessage(`[1]`),
	})
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/%d", created.ID)

	for _, tc := range []struct {
		name, body, wantValue string
		status                int
	}{
		{"set null", `{"value":null}`, `null`, http.StatusOK},
		{"match revision", `{"value":[],"expected_revision":2}`, `[]`, http.StatusOK},
		{"reject mismatched revision", `{"value":{"new":true},"expected_revision":2}`, ``, http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodPatch, path, strings.NewReader(tc.body)))
			if response.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", response.Code, tc.status, response.Body.String())
			}
			var payload struct {
				Value     json.RawMessage `json:"value"`
				ErrorCode string          `json:"error_code"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
				t.Fatal(err)
			}
			if tc.status == http.StatusOK {
				if string(payload.Value) != tc.wantValue {
					t.Fatalf("value = %s, want %s", payload.Value, tc.wantValue)
				}
			} else if payload.ErrorCode != "DICTIONARY_VERSION_CONFLICT" {
				t.Fatalf("unexpected error code: %s", payload.ErrorCode)
			}
		})
	}
}

func TestDictionaryHTTPHitHeader(t *testing.T) {
	t.Parallel()
	m, cache, _ := newTestModule(t)
	handler := m.HTTP()

	created, err := m.Create(t.Context(), CreateDictionaryInput{
		Key:   "HIT_HEADER_TEST",
		Name:  "Test",
		Value: json.RawMessage(`[1]`),
	})
	if err != nil {
		t.Fatal(err)
	}
	idPath := fmt.Sprintf("/%d", created.ID)

	request := func(h http.Handler, path string, status int, header string) {
		t.Helper()
		recorder := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-Cache-Hit", "1") // Never trust a client's claimed hit.
		h.ServeHTTP(recorder, req)
		if recorder.Code != status || recorder.Header().Get("X-Cache-Hit") != header {
			t.Fatalf("%s: status=%d hit=%q body=%s", path, recorder.Code, recorder.Header().Get("X-Cache-Hit"), recorder.Body.String())
		}
	}

	request(handler, idPath, http.StatusOK, "")
	request(handler, idPath, http.StatusOK, "1")
	if err := cache.Invalidate(t.Context()); err != nil {
		t.Fatal(err)
	}
	request(handler, idPath, http.StatusOK, "")
	request(handler, idPath, http.StatusOK, "1")
	request(handler, "/999999", http.StatusNotFound, "")
	request(handler, "/bad", http.StatusBadRequest, "")
	request(handler, "/", http.StatusOK, "")

	m.cache = &faultValueCache{load: func(context.Context, string) (string, bool, string, error) {
		return "", false, "", errors.New("redis unavailable")
	}}
	request(handler, idPath, http.StatusOK, "")

	rawModule, _, _ := newTestModuleWithStore(t, dbtest.OpenRaw(t))
	request(rawModule.HTTP(), "/1", http.StatusInternalServerError, "")
}
