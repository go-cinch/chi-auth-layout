package server

import (
	"context"
	"net/http"
	"time"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
)

func RequestTimeout(timeout time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if timeout <= 0 {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writer := wrapResponseWriter(w, r.ProtoMajor)
			deadline := time.Now().Add(timeout)
			_ = http.NewResponseController(w).SetReadDeadline(deadline)
			ctx, cancel := context.WithDeadline(r.Context(), deadline)
			defer cancel()
			next.ServeHTTP(writer, r.WithContext(ctx))
			if ctx.Err() == context.DeadlineExceeded && !responseWritten(writer) {
				WriteError(writer, r, http.StatusGatewayTimeout, apperror.GatewayTimeout)
			}
		})
	}
}
