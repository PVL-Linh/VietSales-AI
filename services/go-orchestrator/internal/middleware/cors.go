package middleware

import (
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/vietsales-ai/go-orchestrator/internal/auth"
	apierr "github.com/vietsales-ai/go-orchestrator/internal/pkg/errors"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
)

func CORS(
	dashboardAllowedOrigins []string,
	tokens *auth.TokenManager,
	convRepo *repository.ConversationRepository,
	settingsRepo *repository.SettingsRepository,
) func(http.Handler) http.Handler {
	allowedDashboard := dashboardAllowedOrigins
	if len(allowedDashboard) == 0 {
		allowedDashboard = []string{"http://localhost:3000"}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := strings.TrimSpace(r.Header.Get("Origin"))
			if origin == "" {
				next.ServeHTTP(w, r)
				return
			}

			w.Header().Add("Vary", "Origin")
			reqID := GetRequestID(r.Context())

			if strings.HasPrefix(r.URL.Path, "/api/v1/widget/") {
				permitted := isLocalhostOrigin(origin) || IsOriginAllowed(origin, "", allowedDashboard)
				if !permitted {
					permitted = isWidgetTenantOriginAllowed(r, origin, tokens, convRepo, settingsRepo)
				}
				if !permitted {
					if r.Method == http.MethodOptions {
						apierr.WriteError(w, http.StatusForbidden, "ORIGIN_NOT_ALLOWED", "Widget origin is not allowed", reqID)
						return
					}
					next.ServeHTTP(w, r)
					return
				}

				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Request-ID, X-Tenant-Slug")
				w.Header().Set("Access-Control-Max-Age", "600")
				if r.Method == http.MethodOptions {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				next.ServeHTTP(w, r)
				return
			}

			if !IsOriginAllowed(origin, "", allowedDashboard) {
				if r.Method == http.MethodOptions {
					apierr.WriteError(w, http.StatusForbidden, "ORIGIN_NOT_ALLOWED", "Dashboard origin is not allowed", reqID)
					return
				}
				next.ServeHTTP(w, r)
				return
			}

			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Request-ID")
			w.Header().Set("Access-Control-Max-Age", "600")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func isLocalhostOrigin(origin string) bool {
	lower := strings.ToLower(strings.TrimSpace(origin))
	return strings.HasPrefix(lower, "http://localhost:") ||
		lower == "http://localhost" ||
		strings.HasPrefix(lower, "http://127.0.0.1:") ||
		lower == "http://127.0.0.1"
}

func isWidgetTenantOriginAllowed(
	r *http.Request,
	origin string,
	tokens *auth.TokenManager,
	convRepo *repository.ConversationRepository,
	settingsRepo *repository.SettingsRepository,
) bool {
	if settingsRepo == nil {
		return false
	}
	var tenantID uuid.UUID

	rawToken := ""
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(header, "Bearer ") {
		rawToken = strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
	}
	if rawToken == "" {
		rawToken = strings.TrimSpace(r.URL.Query().Get("token"))
	}
	if rawToken != "" && tokens != nil {
		if claims, err := tokens.ParseWidgetToken(rawToken); err == nil {
			if parsed, pErr := uuid.Parse(claims.TenantID); pErr == nil {
				tenantID = parsed
			}
		}
	}

	if tenantID == uuid.Nil && convRepo != nil {
		slug := strings.TrimSpace(r.Header.Get("X-Tenant-Slug"))
		if slug == "" {
			slug = strings.TrimSpace(r.URL.Query().Get("tenant_slug"))
		}
		if slug != "" {
			if resolved, err := convRepo.ResolveActiveTenantBySlug(r.Context(), slug); err == nil {
				tenantID = resolved
			}
		}
	}

	if tenantID == uuid.Nil {
		return false
	}
	settings, err := settingsRepo.Get(r.Context(), tenantID)
	if err != nil {
		return false
	}
	return IsOriginAllowed(origin, "", settings.AllowedDomains)
}
