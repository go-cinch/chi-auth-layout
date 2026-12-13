package server

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"{{ .Computed.module_name_final }}/internal/common/config"
)

var drainBodyTimeout = 2 * time.Second

func maxDrainBodyBytes(limits config.HTTPBodyLimitsConfig) int64 {
	return int64(max(
		limits.AuthChallenge,
		limits.SliderChallenge,
		limits.AuthVerification,
		limits.Auth,
		limits.Business,
		limits.Dictionary,
	))
}

// DrainRequestBody consumes bounded unread request bodies after early responses
// (such as 401/403/409) so HTTP/1.1 proxies do not receive TCP RST / write EPIPE
// while still streaming a valid-sized payload. It runs outside Audit so rejected
// requests never populate audit payload buffers.
func DrainRequestBody(maxBytes int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			originalBody := r.Body
			next.ServeHTTP(w, r)
			drainUnreadBody(w, r, originalBody, maxBytes)
		})
	}
}

func drainUnreadBody(w http.ResponseWriter, r *http.Request, body io.ReadCloser, maxBytes int64) {
	if maxBytes <= 0 || body == nil || body == http.NoBody || r.Context().Err() != nil {
		return
	}
	if r.ContentLength == 0 || r.ContentLength > maxBytes {
		return
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Expect")), "100-continue") {
		return
	}
	controller := http.NewResponseController(w)
	deadlineSet := controller.SetReadDeadline(time.Now().Add(drainBodyTimeout)) == nil
	_, err := io.CopyN(io.Discard, body, maxBytes+1)
	if !deadlineSet {
		return
	}
	if errors.Is(err, io.EOF) || errors.Is(err, http.ErrBodyReadAfterClose) {
		_ = controller.SetReadDeadline(time.Time{})
		return
	}
	// Never clear the socket read deadline when draining did not reach EOF
	// (stalled/slowloris body or oversized chunked stream). An expired deadline
	// forces net/http's post-handler discard to fail immediately and close the
	// connection instead of blocking indefinitely without a read deadline.
	_ = controller.SetReadDeadline(time.Now())
}
