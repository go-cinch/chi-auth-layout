package server

import (
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/authn"

	"{{ .Computed.module_name_final }}/internal/common/idempotency"
)

const IdempotencyHeader = "X-Idempotent"

func Idempotency(store idempotency.Store, ttl time.Duration, transactionalPaths ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !claimIdempotency(w, r, store, ttl, transactionalPaths...) {
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func claimIdempotency(w http.ResponseWriter, r *http.Request, store idempotency.Store, ttl time.Duration, transactionalPaths ...string) bool {
	if r.Method != http.MethodPost {
		return true
	}
	key := strings.TrimSpace(r.Header.Get(IdempotencyHeader))
	if key == "" {
		return true
	}
	if !validIdempotencyKey(key) {
		WriteError(w, r, http.StatusBadRequest, apperror.IdempotencyKey)
		return false
	}
	if slices.Contains(transactionalPaths, strings.TrimSuffix(r.URL.Path, "/")) {
		return true
	}
	if store == nil {
		slog.ErrorContext(r.Context(), "claim idempotency key failed: store is unavailable",
			"operation", "claim_idempotency_key", "outcome", "failure", "error", "store is unavailable")
		WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
		return false
	}
	claimed, err := store.Claim(r.Context(), scopedIdempotencyKey(r, key), ttl)
	if err != nil {
		slog.ErrorContext(r.Context(), "claim idempotency key failed: "+err.Error(),
			"operation", "claim_idempotency_key", "outcome", "failure", "error", err)
		WriteError(w, r, http.StatusInternalServerError, apperror.Internal)
		return false
	}
	if !claimed {
		WriteError(w, r, http.StatusConflict, apperror.DuplicateRequest)
		return false
	}
	return true
}

func scopedIdempotencyKey(r *http.Request, key string) string {
	principal := "anonymous"
	if identity, ok := authn.FromContext(r.Context()); ok && identity.UserID > 0 {
		principal = "user:" + strconv.FormatInt(identity.UserID, 10)
	}
	canonicalPath := strings.TrimSuffix(path.Clean("/"+strings.TrimSpace(r.URL.Path)), "/")
	if canonicalPath == "" {
		canonicalPath = "/"
	}
	digest := sha256.Sum256([]byte(principal + "\x00" + r.Method + "\x00" + canonicalPath + "\x00" + key))
	return hex.EncodeToString(digest[:])
}

func validIdempotencyKey(key string) bool {
	if len(key) == 0 || len(key) > 128 {
		return false
	}
	for _, character := range key {
		if (character >= 'a' && character <= 'z') ||
			(character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') ||
			strings.ContainsRune("-_.:", character) {
			continue
		}
		return false
	}
	return true
}
