package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/vietsales-ai/go-orchestrator/internal/auth"
	"github.com/vietsales-ai/go-orchestrator/internal/middleware"
	"github.com/vietsales-ai/go-orchestrator/internal/orchestrator"
	apierr "github.com/vietsales-ai/go-orchestrator/internal/pkg/errors"
	"github.com/vietsales-ai/go-orchestrator/internal/realtime"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
)

const widgetSessionTTL = 4 * time.Hour

type WidgetHandler struct {
	convRepo     *repository.ConversationRepository
	settingsRepo *repository.SettingsRepository
	tokens       *auth.TokenManager
	hub          *realtime.Hub
	orchestrator orchestrator.AIOrchestrator
}

func NewWidgetHandler(
	convRepo *repository.ConversationRepository,
	settingsRepo *repository.SettingsRepository,
	tokens *auth.TokenManager,
	hub *realtime.Hub,
	orch orchestrator.AIOrchestrator,
) *WidgetHandler {
	return &WidgetHandler{
		convRepo:     convRepo,
		settingsRepo: settingsRepo,
		tokens:       tokens,
		hub:          hub,
		orchestrator: orch,
	}
}

type createWidgetSessionRequest struct {
	TenantSlug      string  `json:"tenant_slug"`
	WidgetSessionID string  `json:"widget_session_id"`
	PageURL         *string `json:"page_url"`
}

type widgetSessionResponse struct {
	WidgetSessionID string         `json:"widget_session_id"`
	ConversationID  uuid.UUID      `json:"conversation_id"`
	SessionToken    string         `json:"session_token"`
	WSURL           string         `json:"ws_url"`
	ConsentRequired bool           `json:"consent_required"`
	ConsentText     string         `json:"consent_text"`
	WorkingHours    map[string]any `json:"working_hours"`
	ExpiresAt       time.Time      `json:"expires_at"`
}

type widgetConsentRequest struct {
	Accepted *bool   `json:"accepted"`
	Name     *string `json:"name"`
	Phone    *string `json:"phone"`
	Email    *string `json:"email"`
}

type widgetConsentResponse struct {
	CustomerID uuid.UUID `json:"customer_id"`
	ConsentAt  time.Time `json:"consent_at"`
}

type widgetClientEnvelope struct {
	Type        string `json:"type"`
	ClientMsgID string `json:"client_msg_id"`
	Content     string `json:"content"`
}

func (h *WidgetHandler) CreateSession(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	var req createWidgetSessionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}
	if strings.TrimSpace(req.TenantSlug) == "" {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "tenant_slug is required", reqID,
			apierr.ErrorDetail{Field: "tenant_slug", Reason: "must not be empty"})
		return
	}

	tenantID, err := h.convRepo.ResolveActiveTenantBySlug(r.Context(), req.TenantSlug)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			apierr.WriteError(w, http.StatusNotFound, "NOT_FOUND", "Tenant not found", reqID)
			return
		}
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to resolve tenant", reqID)
		return
	}

	settings, err := h.settingsRepo.Get(r.Context(), tenantID)
	if err != nil {
		apierr.WriteError(w, http.StatusForbidden, "FORBIDDEN", "Tenant widget settings not configured", reqID)
		return
	}
	if !middleware.IsOriginAllowed(r.Header.Get("Origin"), r.Header.Get("Referer"), settings.AllowedDomains) {
		apierr.WriteError(w, http.StatusForbidden, "ORIGIN_NOT_ALLOWED", "Request origin is not permitted for this tenant widget", reqID)
		return
	}

	sessionID := strings.TrimSpace(req.WidgetSessionID)
	if sessionID == "" {
		sessionID = "ws_" + uuid.NewString()
	}

	conv, err := h.convRepo.CreateOrResumeWidgetSession(r.Context(), tenantID, sessionID)
	if err != nil {
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to initialize widget session", reqID)
		return
	}

	token, expiresAt, err := h.tokens.GenerateWidgetToken(tenantID, conv.ID, sessionID, widgetSessionTTL)
	if err != nil {
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to sign widget session token", reqID)
		return
	}

	scheme := "ws"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "wss"
	}
	wsURL := scheme + "://" + r.Host + "/api/v1/widget/ws"

	apierr.WriteJSON(w, http.StatusCreated, widgetSessionResponse{
		WidgetSessionID: sessionID,
		ConversationID:  conv.ID,
		SessionToken:    token,
		WSURL:           wsURL,
		ConsentRequired: conv.CustomerID == nil,
		ConsentText:     settings.ConsentText,
		WorkingHours:    settings.WorkingHours,
		ExpiresAt:       expiresAt,
	})
}

func (h *WidgetHandler) SubmitConsent(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	wc, ok := middleware.GetWidgetContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Widget authentication required", reqID)
		return
	}

	var req widgetConsentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}
	if req.Accepted == nil || !*req.Accepted {
		apierr.WriteError(w, http.StatusBadRequest, "CONSENT_NOT_ACCEPTED", "accepted must be true to record personal data consent", reqID,
			apierr.ErrorDetail{Field: "accepted", Reason: "must be true"})
		return
	}

	customerID, consentAt, err := h.convRepo.RecordWidgetConsent(r.Context(), wc.TenantID, wc.ConversationID, reqID, repository.WidgetConsentInput{
		Name:  req.Name,
		Phone: req.Phone,
		Email: req.Email,
	})
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			apierr.WriteError(w, http.StatusNotFound, "NOT_FOUND", "Conversation not found", reqID)
			return
		}
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to record consent", reqID)
		return
	}

	apierr.WriteJSON(w, http.StatusOK, widgetConsentResponse{
		CustomerID: customerID,
		ConsentAt:  consentAt,
	})
}

func (h *WidgetHandler) ConnectWebSocket(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	wc, ok := middleware.GetWidgetContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Widget authentication required", reqID)
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer func() {
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}()
	conn.SetReadLimit(64 << 10)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	subCh, unsubscribe := h.hub.Subscribe(wc.TenantID, wc.ConversationID)
	defer unsubscribe()

	directCh := make(chan []byte, 32)
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		for {
			select {
			case <-ctx.Done():
				return
			case payload := <-directCh:
				writeCtx, writeCancel := context.WithTimeout(ctx, 5*time.Second)
				err := conn.Write(writeCtx, websocket.MessageText, payload)
				writeCancel()
				if err != nil {
					cancel()
					return
				}
			case payload, ok := <-subCh:
				if !ok {
					return
				}
				writeCtx, writeCancel := context.WithTimeout(ctx, 5*time.Second)
				err := conn.Write(writeCtx, websocket.MessageText, payload)
				writeCancel()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()

	sendDirect := func(event any) {
		b, err := json.Marshal(event)
		if err != nil {
			return
		}
		select {
		case directCh <- b:
		case <-ctx.Done():
		}
	}

	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			cancel()
			<-writeDone
			return
		}

		var env widgetClientEnvelope
		if err := json.Unmarshal(data, &env); err != nil {
			sendDirect(map[string]any{
				"type": "error",
				"error": apierr.ErrorResponse{
					Code:      "VALIDATION_ERROR",
					Message:   "Invalid WebSocket JSON frame",
					RequestID: reqID,
				},
			})
			continue
		}

		switch env.Type {
		case "ping":
			sendDirect(map[string]any{"type": "pong"})
		case "typing.start":
			_ = h.hub.Publish(ctx, wc.TenantID, wc.ConversationID, map[string]any{
				"type":        "typing.indicator",
				"sender_type": "customer",
				"is_typing":   true,
			})
		case "typing.stop":
			_ = h.hub.Publish(ctx, wc.TenantID, wc.ConversationID, map[string]any{
				"type":        "typing.indicator",
				"sender_type": "customer",
				"is_typing":   false,
			})
		case "message.send":
			clientMsgID := strings.TrimSpace(env.ClientMsgID)
			content := strings.TrimSpace(env.Content)
			if len(clientMsgID) < 8 || content == "" {
				sendDirect(map[string]any{
					"type": "error",
					"error": apierr.ErrorResponse{
						Code:      "VALIDATION_ERROR",
						Message:   "client_msg_id (min 8 chars) and non-empty content are required",
						RequestID: reqID,
					},
				})
				continue
			}

			msg, deduplicated, convStatus, err := h.convRepo.CreateCustomerMessageIdempotent(
				ctx, wc.TenantID, wc.ConversationID, content, nil, clientMsgID,
			)
			if err != nil {
				sendDirect(map[string]any{
					"type": "error",
					"error": apierr.ErrorResponse{
						Code:      "INTERNAL_ERROR",
						Message:   "Failed to persist message",
						RequestID: reqID,
					},
				})
				continue
			}

			sendDirect(map[string]any{
				"type":          "message.ack",
				"client_msg_id": clientMsgID,
				"message_id":    msg.ID,
				"deduplicated":  deduplicated,
				"created_at":    msg.CreatedAt.UTC().Format(time.RFC3339),
			})

			if !deduplicated {
				_ = h.hub.Publish(ctx, wc.TenantID, wc.ConversationID, map[string]any{
					"type":          "message.completed",
					"message_id":    msg.ID,
					"sender_type":   "customer",
					"content":       msg.Content,
					"product_cards": []any{},
					"citations":     []any{},
					"created_at":    msg.CreatedAt.UTC().Format(time.RFC3339),
				})

				if convStatus == "ai_active" && h.orchestrator != nil {
					go func(req orchestrator.AIRunRequest) {
						_ = h.orchestrator.HandleCustomerMessage(context.Background(), req)
					}(orchestrator.AIRunRequest{
						TenantID:       wc.TenantID,
						ConversationID: wc.ConversationID,
						MessageID:      msg.ID,
						Content:        msg.Content,
					})
				}
			}
		default:
			sendDirect(map[string]any{
				"type": "error",
				"error": apierr.ErrorResponse{
					Code:      "VALIDATION_ERROR",
					Message:   "Unsupported event type",
					RequestID: reqID,
				},
			})
		}
	}
}
