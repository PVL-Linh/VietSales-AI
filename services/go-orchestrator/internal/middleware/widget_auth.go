package middleware

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"

	"github.com/vietsales-ai/go-orchestrator/internal/auth"
	apierr "github.com/vietsales-ai/go-orchestrator/internal/pkg/errors"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
)

const widgetContextKey contextKey = "widget_context"

type WidgetContext struct {
	TenantID        uuid.UUID
	ConversationID  uuid.UUID
	WidgetSessionID string
}

func IsOriginAllowed(originHeader, refererHeader string, allowedDomains []string) bool {
	raw := strings.TrimSpace(originHeader)
	if raw == "" {
		raw = strings.TrimSpace(refererHeader)
	}
	if raw == "" || len(allowedDomains) == 0 {
		return false
	}

	parsedOrigin, err := url.Parse(raw)
	if err != nil || parsedOrigin.Scheme == "" || parsedOrigin.Host == "" {
		return false
	}

	reqScheme := strings.ToLower(parsedOrigin.Scheme)
	reqHost := strings.ToLower(parsedOrigin.Host)
	reqHostname := strings.ToLower(parsedOrigin.Hostname())
	reqOrigin := reqScheme + "://" + reqHost

	for _, entry := range allowedDomains {
		candidate := strings.TrimSpace(strings.TrimSuffix(strings.ToLower(entry), "/"))
		if candidate == "" {
			continue
		}
		if candidate == "*" {
			return true
		}
		if strings.Contains(candidate, "://") {
			if candidate == reqOrigin {
				return true
			}
			continue
		}
		if strings.HasPrefix(candidate, "*.") {
			suffix := strings.TrimPrefix(candidate, "*")
			if strings.HasSuffix(reqHostname, suffix) && len(reqHostname) > len(suffix) {
				return true
			}
			continue
		}
		if candidate == reqHost || candidate == reqHostname {
			return true
		}
	}
	return false
}

func WidgetAuth(tokens *auth.TokenManager, settingsRepo *repository.SettingsRepository) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqID := GetRequestID(r.Context())
			rawToken := ""
			header := strings.TrimSpace(r.Header.Get("Authorization"))
			if strings.HasPrefix(header, "Bearer ") {
				rawToken = strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
			}
			if rawToken == "" {
				rawToken = strings.TrimSpace(r.URL.Query().Get("token"))
			}
			if rawToken == "" {
				apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Missing widget session token", reqID)
				return
			}

			claims, err := tokens.ParseWidgetToken(rawToken)
			if err != nil {
				apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid or expired widget session token", reqID)
				return
			}

			tenantID, err := uuid.Parse(claims.TenantID)
			if err != nil || tenantID == uuid.Nil {
				apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid tenant claim", reqID)
				return
			}
			convID, err := uuid.Parse(claims.ConversationID)
			if err != nil || convID == uuid.Nil {
				apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid conversation claim", reqID)
				return
			}

			settings, err := settingsRepo.Get(r.Context(), tenantID)
			if err != nil {
				apierr.WriteError(w, http.StatusForbidden, "FORBIDDEN", "Tenant widget settings unavailable", reqID)
				return
			}
			if !IsOriginAllowed(r.Header.Get("Origin"), r.Header.Get("Referer"), settings.AllowedDomains) {
				apierr.WriteError(w, http.StatusForbidden, "ORIGIN_NOT_ALLOWED", "Request origin is not permitted for this tenant widget", reqID)
				return
			}

			ctx := context.WithValue(r.Context(), widgetContextKey, WidgetContext{
				TenantID:        tenantID,
				ConversationID:  convID,
				WidgetSessionID: claims.WidgetSessionID,
			})
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func GetWidgetContext(ctx context.Context) (WidgetContext, bool) {
	wc, ok := ctx.Value(widgetContextKey).(WidgetContext)
	return wc, ok
}
