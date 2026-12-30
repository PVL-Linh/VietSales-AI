package middleware

import (
	"net/http"

	apierr "github.com/vietsales-ai/go-orchestrator/internal/pkg/errors"
)

const (
	RoleAdmin        = "admin"
	RoleSalesManager = "sales_manager"
	RoleSales        = "sales"
)

func IsValidRole(role string) bool {
	switch role {
	case RoleAdmin, RoleSalesManager, RoleSales:
		return true
	default:
		return false
	}
}

func RequireRoles(allowed ...string) func(http.Handler) http.Handler {
	allowedSet := make(map[string]struct{}, len(allowed))
	for _, r := range allowed {
		allowedSet[r] = struct{}{}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqID := GetRequestID(r.Context())
			ac, ok := GetAuthContext(r.Context())
			if !ok {
				apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
				return
			}
			if _, permitted := allowedSet[ac.Role]; !permitted {
				apierr.WriteError(w, http.StatusForbidden, "FORBIDDEN", "Insufficient role permissions", reqID)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
