package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"

	"{{ .Computed.module_name_final }}/internal/common/apperror"
)

// DecodeJSON reads one bounded JSON value and rejects unknown fields, NUL code
// points, and trailing data. Callers own response headers and business-field validation.
func DecodeJSON(w http.ResponseWriter, r *http.Request, input any, category BodyLimit) error {
	recordDecodedType(w, r, input)
	return decodeJSON(w, r, input, requestBodyLimit(r, category))
}

func decodeJSON(w http.ResponseWriter, r *http.Request, input any, maxBytes int64) error {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBytes))
	if err != nil {
		return apperror.InvalidBody
	}
	if JSONContainsNUL(body) {
		return apperror.InvalidBody
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(input); err != nil {
		return apperror.InvalidBody
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return apperror.InvalidBody
	}
	return nil
}

// JSONContainsNUL reports whether raw contains a literal NUL byte or any JSON
// string or object key whose decoded value contains U+0000 (\u0000), which
// PostgreSQL text and JSONB columns reject.
func JSONContainsNUL(raw []byte) bool {
	if bytes.IndexByte(raw, 0) >= 0 {
		return true
	}
	if !bytes.Contains(raw, []byte(`\u0000`)) {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	for {
		token, err := decoder.Token()
		if err != nil {
			return false
		}
		if text, ok := token.(string); ok && strings.ContainsRune(text, 0) {
			return true
		}
	}
}

// RejectNULQuery rejects requests whose query string decodes to any key or value
// containing a NUL byte (%00 or \x00), preventing PostgreSQL 22021 errors.
func RejectNULQuery() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if queryContainsNUL(r.URL.RawQuery) {
				WriteError(w, r, http.StatusBadRequest, apperror.InvalidQuery)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func queryContainsNUL(rawQuery string) bool {
	if rawQuery == "" {
		return false
	}
	if strings.IndexByte(rawQuery, 0) >= 0 {
		return true
	}
	if !strings.Contains(rawQuery, "%00") {
		return false
	}
	values, _ := url.ParseQuery(rawQuery)
	for key, items := range values {
		if strings.ContainsRune(key, 0) {
			return true
		}
		for _, item := range items {
			if strings.ContainsRune(item, 0) {
				return true
			}
		}
	}
	return false
}
