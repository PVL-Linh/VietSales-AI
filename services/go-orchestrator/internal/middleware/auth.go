package middleware

import (
	"context"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/vietsales-ai/go-orchestrator/internal/auth"
	apierr "github.com/vietsales-ai/go-orchestrator/internal/pkg/errors"
)

type AuthContext struct {
	UserID   uuid.UUID
	TenantID uuid.UUID
	Role     string
}

func JWTAuth(tokens *auth.TokenManager) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqID := GetRequestID(r.Context())
			header := strings.TrimSpace(r.Header.Get("Authorization"))
			if !strings.HasPrefix(header, "Bearer ") {
				apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Missing or malformed Authorization header", reqID)
				return
			}
			rawToken := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
			claims, err := tokens.ParseToken(rawToken)
			if err != nil || claims.TokenType != auth.TokenTypeAccess {
				apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid or expired access token", reqID)
				return
			}

			userID, err := uuid.Parse(claims.Subject)
			if err != nil || userID == uuid.Nil {
				apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid subject claim", reqID)
				return
			}
			tenantID, err := uuid.Parse(claims.TenantID)
			if err != nil || tenantID == uuid.Nil {
				apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid tenant claim", reqID)
				return
			}
			if !IsValidRole(claims.Role) {
				apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid role claim", reqID)
				return
			}

			ctx := context.WithValue(r.Context(), authContextKey, AuthContext{
				UserID:   userID,
				TenantID: tenantID,
				Role:     claims.Role,
			})
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func GetAuthContext(ctx context.Context) (AuthContext, bool) {
	ac, ok := ctx.Value(authContextKey).(AuthContext)
	return ac, ok
}
