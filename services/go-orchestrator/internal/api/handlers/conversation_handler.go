package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/vietsales-ai/go-orchestrator/internal/middleware"
	"github.com/vietsales-ai/go-orchestrator/internal/orchestrator"
	apierr "github.com/vietsales-ai/go-orchestrator/internal/pkg/errors"
	"github.com/vietsales-ai/go-orchestrator/internal/realtime"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
)

type ConversationHandler struct {
	repo         *repository.ConversationRepository
	hub          *realtime.Hub
	orchestrator orchestrator.AIOrchestrator
}

func NewConversationHandler(
	repo *repository.ConversationRepository,
	hub *realtime.Hub,
	orch orchestrator.AIOrchestrator,
) *ConversationHandler {
	return &ConversationHandler{
		repo:         repo,
		hub:          hub,
		orchestrator: orch,
	}
}

type sendAgentMessageRequest struct {
	Content     string  `json:"content"`
	ClientMsgID *string `json:"client_msg_id"`
}

type assignConversationRequest struct {
	AssigneeID uuid.UUID `json:"assignee_id"`
	Version    int       `json:"version"`
}

type conversationActionRequest struct {
	Version int     `json:"version"`
	Reason  *string `json:"reason"`
}

func (h *ConversationHandler) ListConversations(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	page, pageSize := parsePagination(r)
	filter := repository.ConversationFilter{
		Status:   strings.TrimSpace(r.URL.Query().Get("status")),
		Query:    strings.TrimSpace(r.URL.Query().Get("q")),
		Page:     page,
		PageSize: pageSize,
	}

	if filter.Status != "" && !isValidConversationStatus(filter.Status) {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid conversation status", reqID)
		return
	}
	if rawAssignee := strings.TrimSpace(r.URL.Query().Get("assignee_id")); rawAssignee != "" {
		parsed, err := uuid.Parse(rawAssignee)
		if err != nil {
			apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid assignee_id UUID", reqID)
			return
		}
		filter.AssigneeID = &parsed
	}
	if rawUnassigned := strings.TrimSpace(r.URL.Query().Get("unassigned")); rawUnassigned != "" {
		parsed, err := strconv.ParseBool(rawUnassigned)
		if err != nil {
			apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid unassigned boolean", reqID)
			return
		}
		filter.Unassigned = &parsed
	}

	items, meta, err := h.repo.ListConversations(r.Context(), ac.TenantID, filter)
	if err != nil {
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list conversations", reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "meta": meta})
}

func (h *ConversationHandler) ListMessages(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	convID, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid conversation id", reqID)
		return
	}

	page, pageSize := parsePagination(r)
	items, meta, err := h.repo.ListMessages(r.Context(), ac.TenantID, convID, page, pageSize)
	if err != nil {
		handleConversationError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "meta": meta})
}

func (h *ConversationHandler) SendAgentMessage(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	convID, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid conversation id", reqID)
		return
	}

	var req sendAgentMessageRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}
	content := strings.TrimSpace(req.Content)
	if content == "" {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "content is required", reqID,
			apierr.ErrorDetail{Field: "content", Reason: "must not be empty"})
		return
	}

	msg, deduplicated, err := h.repo.SendAgentMessage(r.Context(), ac.TenantID, convID, ac.UserID, ac.Role, content, req.ClientMsgID)
	if err != nil {
		handleConversationError(w, err, reqID)
		return
	}

	if !deduplicated && h.hub != nil {
		_ = h.hub.Publish(r.Context(), ac.TenantID, convID, map[string]any{
			"type":          "message.completed",
			"message_id":    msg.ID,
			"sender_type":   "agent",
			"content":       msg.Content,
			"product_cards": []any{},
			"citations":     []any{},
			"created_at":    msg.CreatedAt.UTC().Format(time.RFC3339),
		})
	}

	apierr.WriteJSON(w, http.StatusCreated, msg)
}

func (h *ConversationHandler) Assign(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	convID, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid conversation id", reqID)
		return
	}

	var req assignConversationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}
	if req.AssigneeID == uuid.Nil || req.Version < 1 {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Valid assignee_id and version >= 1 are required", reqID)
		return
	}

	conv, fromStatus, err := h.repo.AssignConversation(r.Context(), ac.TenantID, convID, req.AssigneeID, ac.UserID, req.Version, reqID)
	if err != nil {
		handleConversationError(w, err, reqID)
		return
	}

	h.emitStatusEvent(r.Context(), ac.TenantID, conv, fromStatus, "Conversation assigned")
	apierr.WriteJSON(w, http.StatusOK, conv)
}

func (h *ConversationHandler) Takeover(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	convID, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid conversation id", reqID)
		return
	}

	var req conversationActionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}
	if req.Version < 1 {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "version >= 1 is required for optimistic locking", reqID,
			apierr.ErrorDetail{Field: "version", Reason: "must be >= 1"})
		return
	}

	conv, fromStatus, err := h.repo.TakeoverConversation(r.Context(), ac.TenantID, convID, ac.UserID, req.Version, req.Reason, reqID)
	if err != nil {
		handleConversationError(w, err, reqID)
		return
	}

	if h.orchestrator != nil {
		h.orchestrator.CancelConversation(convID)
	}

	reasonText := "Agent took over conversation"
	if req.Reason != nil && strings.TrimSpace(*req.Reason) != "" {
		reasonText = strings.TrimSpace(*req.Reason)
	}
	h.emitStatusEvent(r.Context(), ac.TenantID, conv, fromStatus, reasonText)
	apierr.WriteJSON(w, http.StatusOK, conv)
}

func (h *ConversationHandler) Release(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	convID, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid conversation id", reqID)
		return
	}

	var req conversationActionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}
	if req.Version < 1 {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "version >= 1 is required", reqID)
		return
	}

	conv, fromStatus, err := h.repo.ReleaseConversation(r.Context(), ac.TenantID, convID, ac.UserID, req.Version, req.Reason, reqID)
	if err != nil {
		handleConversationError(w, err, reqID)
		return
	}

	reasonText := "Conversation released back to AI"
	if req.Reason != nil && strings.TrimSpace(*req.Reason) != "" {
		reasonText = strings.TrimSpace(*req.Reason)
	}
	h.emitStatusEvent(r.Context(), ac.TenantID, conv, fromStatus, reasonText)
	apierr.WriteJSON(w, http.StatusOK, conv)
}

func (h *ConversationHandler) Close(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	convID, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid conversation id", reqID)
		return
	}

	var req conversationActionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}
	if req.Version < 1 {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "version >= 1 is required", reqID)
		return
	}

	conv, fromStatus, err := h.repo.CloseConversation(r.Context(), ac.TenantID, convID, ac.UserID, req.Version, req.Reason, reqID)
	if err != nil {
		handleConversationError(w, err, reqID)
		return
	}

	if h.orchestrator != nil {
		h.orchestrator.CancelConversation(convID)
	}

	reasonText := "Conversation closed"
	if req.Reason != nil && strings.TrimSpace(*req.Reason) != "" {
		reasonText = strings.TrimSpace(*req.Reason)
	}
	h.emitStatusEvent(r.Context(), ac.TenantID, conv, fromStatus, reasonText)
	apierr.WriteJSON(w, http.StatusOK, conv)
}

func (h *ConversationHandler) ConnectAgentWebSocket(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	convID, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid conversation id", reqID)
		return
	}

	if _, err := h.repo.GetConversation(r.Context(), ac.TenantID, convID); err != nil {
		handleConversationError(w, err, reqID)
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

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	subCh, unsubscribe := h.hub.Subscribe(ac.TenantID, convID)
	defer unsubscribe()

	go func() {
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				cancel()
				return
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case payload, ok := <-subCh:
			if !ok {
				return
			}
			writeCtx, writeCancel := context.WithTimeout(ctx, 5*time.Second)
			err := conn.Write(writeCtx, websocket.MessageText, payload)
			writeCancel()
			if err != nil {
				return
			}
		}
	}
}

func (h *ConversationHandler) emitStatusEvent(ctx context.Context, tenantID uuid.UUID, conv *repository.Conversation, fromStatus, reason string) {
	if h.hub == nil {
		return
	}
	_ = h.hub.Publish(ctx, tenantID, conv.ID, map[string]any{
		"type":            "handoff.triggered",
		"conversation_id": conv.ID,
		"from_status":     fromStatus,
		"to_status":       conv.Status,
		"version":         conv.Version,
		"reason":          reason,
		"triggered_at":    time.Now().UTC().Format(time.RFC3339),
	})
}

func handleConversationError(w http.ResponseWriter, err error, reqID string) {
	switch {
	case errors.Is(err, repository.ErrNotFound):
		apierr.WriteError(w, http.StatusNotFound, "NOT_FOUND", "Conversation not found", reqID)
	case errors.Is(err, repository.ErrVersionConflict):
		apierr.WriteError(w, http.StatusConflict, "VERSION_CONFLICT", "Conversation was modified or is in an incompatible status", reqID)
	case errors.Is(err, repository.ErrConversationNotHumanActive):
		apierr.WriteError(w, http.StatusConflict, "CONVERSATION_NOT_HUMAN_ACTIVE", err.Error(), reqID)
	case errors.Is(err, repository.ErrConversationNotAssigned):
		apierr.WriteError(w, http.StatusConflict, "CONVERSATION_NOT_ASSIGNED", err.Error(), reqID)
	case errors.Is(err, repository.ErrInvalidReference):
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Assignee is not a member of this tenant", reqID)
	default:
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal server error", reqID)
	}
}

func isValidConversationStatus(status string) bool {
	switch status {
	case "ai_active", "waiting_human", "human_active", "follow_up", "closed":
		return true
	default:
		return false
	}
}
