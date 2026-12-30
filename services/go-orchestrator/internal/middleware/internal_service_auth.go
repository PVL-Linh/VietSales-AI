package middleware

import (
	"crypto/subtle"
	"net/http"
	"strings"

	apierr "github.com/vietsales-ai/go-orchestrator/internal/pkg/errors"
)

func InternalServiceAuth(expectedSecret string) func(http.Handler) http.Handler {
	secret := strings.TrimSpace(expectedSecret)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqID := GetRequestID(r.Context())
			if secret == "" {
				apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Internal service authentication is not configured", reqID)
				return
			}
			provided := strings.TrimSpace(r.Header.Get("X-Internal-Service-Token"))
			if len(provided) == 0 || subtle.ConstantTimeCompare([]byte(provided), []byte(secret)) != 1 {
				apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid X-Internal-Service-Token", reqID)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
