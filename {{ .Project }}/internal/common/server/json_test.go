package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/authn"
)

func TestJSONHelpers(t *testing.T) {
	recorder := httptest.NewRecorder()
	WriteOK(recorder)
	if recorder.Code != http.StatusOK || recorder.Body.Len() != 0 {
		t.Fatalf("empty response = %d %q", recorder.Code, recorder.Body.String())
	}
	recorder = httptest.NewRecorder()
	WriteError(recorder, httptest.NewRequest("GET", "/", nil), http.StatusBadRequest, apperror.InvalidBody)
	var body ErrorResponse
	if recorder.Code != http.StatusBadRequest || json.Unmarshal(recorder.Body.Bytes(), &body) != nil || body.Msg != "invalid request body" {
		t.Fatalf("response = %d %s", recorder.Code, recorder.Body.String())
	}
	recorder = httptest.NewRecorder()
	WriteJSON(recorder, http.StatusOK, func() {})
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("encoding failure status = %d", recorder.Code)
	}
}

func TestPasswordResetErrorCacheControl(t *testing.T) {
	for _, test := range []struct {
		name      string
		err       error
		status    int
		noStore   bool
	}{
		{"required", authn.ErrPasswordResetRequired, http.StatusForbidden, true},
		{"wrapped", fmt.Errorf("restricted: %w", authn.ErrPasswordResetRequired), http.StatusForbidden, true},
		{"unauthorized", apperror.Unauthorized, http.StatusUnauthorized, false},
		{"forbidden", apperror.Forbidden, http.StatusForbidden, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			WriteError(response, httptest.NewRequest("GET", "/msg/unread-count", nil), test.status, test.err)
			var body ErrorResponse
			if response.Code != test.status || json.Unmarshal(response.Body.Bytes(), &body) != nil || body.ErrorCode != apperror.Code(test.err) {
				t.Fatal("error response contract changed")
			}
			if test.noStore && response.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("reset requirement response must not be cached")
			}
		})
	}
}
