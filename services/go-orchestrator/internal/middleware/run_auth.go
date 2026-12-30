package middleware

import (
	"context"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/vietsales-ai/go-orchestrator/internal/auth"
	apierr "github.com/vietsales-ai/go-orchestrator/internal/pkg/errors"
)

const runContextKey contextKey = "run_context"

type RunContext struct {
	AgentRunID     uuid.UUID
	TenantID       uuid.UUID
	ConversationID uuid.UUID
	CustomerID     *uuid.UUID
}

func RunTokenAuth(tokens *auth.TokenManager) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqID := GetRequestID(r.Context())
			header := strings.TrimSpace(r.Header.Get("Authorization"))
			if !strings.HasPrefix(header, "Bearer ") {
				apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Missing or malformed run_token Authorization header", reqID)
				return
			}
			rawToken := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
			claims, err := tokens.ParseRunToken(rawToken)
			if err != nil {
				apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid or expired run_token", reqID)
				return
			}

			agentRunID, err := uuid.Parse(claims.AgentRunID)
			if err != nil || agentRunID == uuid.Nil {
				apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid agent_run_id claim", reqID)
				return
			}
			tenantID, err := uuid.Parse(claims.TenantID)
			if err != nil || tenantID == uuid.Nil {
				apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid tenant_id claim", reqID)
				return
			}
			convID, err := uuid.Parse(claims.ConversationID)
			if err != nil || convID == uuid.Nil {
				apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid conversation_id claim", reqID)
				return
			}

			var custID *uuid.UUID
			if claims.CustomerID != "" {
				parsed, err := uuid.Parse(claims.CustomerID)
				if err == nil && parsed != uuid.Nil {
					custID = &parsed
				}
			}

			ctx := context.WithValue(r.Context(), runContextKey, RunContext{
				AgentRunID:     agentRunID,
				TenantID:       tenantID,
				ConversationID: convID,
				CustomerID:     custID,
			})
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func GetRunContext(ctx context.Context) (RunContext, bool) {
	rc, ok := ctx.Value(runContextKey).(RunContext)
	return rc, ok
}
