//go:build !docsrecord

package server

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"{{ .Computed.module_name_final }}/internal/modules"
)

// RecordHTTP is a no-op outside docsrecord builds.
func RecordHTTP(chi.Router, modules.HTTPModule) {}

// RecordModuleCatalog is a no-op outside docsrecord builds.
func RecordModuleCatalog(...modules.HTTPModule) {}

func wrapRecordedMount(_ string, _ modules.HTTPModule, next http.Handler) http.Handler { return next }
{{- if .Computed.enable_health_check_final }}

func wrapRecordedHealth(next http.Handler) http.Handler { return next }
{{- end }}

func recordDecodedType(http.ResponseWriter, *http.Request, any) {}

func recordWrittenType(http.ResponseWriter, int, any) {}
