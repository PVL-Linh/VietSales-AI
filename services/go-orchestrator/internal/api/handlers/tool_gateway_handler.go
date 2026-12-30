package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/vietsales-ai/go-orchestrator/internal/middleware"
	apierr "github.com/vietsales-ai/go-orchestrator/internal/pkg/errors"
	"github.com/vietsales-ai/go-orchestrator/internal/realtime"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
)

const (
	toolGatewayTimeout  = 2000 * time.Millisecond
	maxToolCallsPerRun  = 5
)

var forbiddenLLMToolFields = map[string]struct{}{
	"tenant_id":       {},
	"user_id":         {},
	"conversation_id": {},
}

type ToolGatewayHandler struct {
	toolRepo *repository.ToolGatewayRepository
	kbRepo   *repository.KnowledgeRepository
	searcher repository.KnowledgeSearcher
	hub      *realtime.Hub
}

func NewToolGatewayHandler(
	toolRepo *repository.ToolGatewayRepository,
	kbRepo *repository.KnowledgeRepository,
	searcher repository.KnowledgeSearcher,
	hub *realtime.Hub,
) *ToolGatewayHandler {
	return &ToolGatewayHandler{
		toolRepo: toolRepo,
		kbRepo:   kbRepo,
		searcher: searcher,
		hub:      hub,
	}
}

func (h *ToolGatewayHandler) ExecuteTool(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	rc, ok := middleware.GetRunContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Run token authentication required", reqID)
		return
	}

	toolName := strings.TrimSpace(chi.URLParam(r, "tool_name"))
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Failed to read request body", reqID)
		return
	}
	if len(bytes.TrimSpace(rawBody)) == 0 {
		rawBody = []byte("{}")
	}

	var genericPayload any
	if err := json.Unmarshal(rawBody, &genericPayload); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}
	if forbiddenField, found := findForbiddenField(genericPayload); found {
		apierr.WriteError(w, http.StatusBadRequest, "FORBIDDEN_TOOL_ARGUMENT", "LLM tool arguments must not contain "+forbiddenField, reqID,
			apierr.ErrorDetail{Field: forbiddenField, Reason: "derived exclusively from run_token"})
		return
	}

	var idemKey *string
	if isWriteTool(toolName) {
		if m, ok := genericPayload.(map[string]any); ok {
			if rawKey, exists := m["idempotency_key"].(string); exists && len(strings.TrimSpace(rawKey)) >= 8 {
				cleaned := strings.TrimSpace(rawKey)
				idemKey = &cleaned
			}
		}
		if idemKey == nil {
			apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "idempotency_key (min 8 chars) is required for write tools", reqID,
				apierr.ErrorDetail{Field: "idempotency_key", Reason: "must be provided"})
			return
		}

		if prev, found, err := h.toolRepo.LookupIdempotentToolCall(r.Context(), rc.TenantID, toolName, *idemKey); err == nil && found {
			var replay map[string]any
			if err := json.Unmarshal(prev, &replay); err == nil {
				replay["status"] = "idempotent_replay"
				apierr.WriteJSON(w, http.StatusOK, replay)
				return
			}
		}
	}

	if err := h.toolRepo.CheckRunActiveAndQuota(r.Context(), rc.TenantID, rc.AgentRunID, rc.ConversationID, maxToolCallsPerRun); err != nil {
		switch {
		case errors.Is(err, repository.ErrToolLimitExceeded):
			apierr.WriteError(w, http.StatusTooManyRequests, "TOOL_LIMIT_EXCEEDED", "Maximum 5 tool calls per agent run exceeded", reqID)
		case errors.Is(err, repository.ErrAgentRunCancelled):
			apierr.WriteError(w, http.StatusConflict, "RUN_CANCELLED", "Agent run was cancelled due to human takeover or closed conversation", reqID)
		case errors.Is(err, repository.ErrNotFound):
			apierr.WriteError(w, http.StatusNotFound, "NOT_FOUND", "Agent run or conversation not found", reqID)
		default:
			apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to validate tool run state", reqID)
		}
		return
	}

	toolCtx, cancel := context.WithTimeout(r.Context(), toolGatewayTimeout)
	defer cancel()

	start := time.Now()
	result, toolStatus, httpStatus, execErr := h.dispatchTool(toolCtx, rc, reqID, toolName, rawBody)
	latencyMS := int(time.Since(start).Milliseconds())

	if errors.Is(execErr, context.DeadlineExceeded) || errors.Is(toolCtx.Err(), context.DeadlineExceeded) {
		_ = h.toolRepo.RecordToolCall(context.Background(), rc.TenantID, rc.AgentRunID, toolName, genericPayload, map[string]any{"error": "timeout"}, "timeout", latencyMS, nil)
		apierr.WriteError(w, http.StatusGatewayTimeout, "TOOL_TIMEOUT", "Tool execution exceeded 2000ms timeout", reqID)
		return
	}

	if execErr != nil {
		_ = h.toolRepo.RecordToolCall(context.Background(), rc.TenantID, rc.AgentRunID, toolName, genericPayload, map[string]any{"error": execErr.Error()}, "error", latencyMS, nil)
		if httpStatus == 0 {
			httpStatus = http.StatusBadRequest
		}
		code := "TOOL_ERROR"
		if httpStatus == http.StatusNotFound {
			code = "NOT_FOUND"
		} else if httpStatus == http.StatusBadRequest {
			code = "VALIDATION_ERROR"
		}
		apierr.WriteError(w, httpStatus, code, execErr.Error(), reqID)
		return
	}

	persistKey := idemKey
	if toolStatus != "ok" {
		persistKey = nil
	}
	if err := h.toolRepo.RecordToolCall(r.Context(), rc.TenantID, rc.AgentRunID, toolName, genericPayload, result, toolStatus, latencyMS, persistKey); err != nil {
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to record tool call audit", reqID)
		return
	}

	apierr.WriteJSON(w, http.StatusOK, result)
}

func (h *ToolGatewayHandler) dispatchTool(
	ctx context.Context,
	rc middleware.RunContext,
	reqID, toolName string,
	rawBody []byte,
) (any, string, int, error) {
	switch toolName {
	case "search_products":
		var in repository.SearchProductsToolInput
		if err := decodeStrictJSON(rawBody, &in); err != nil {
			return nil, "error", http.StatusBadRequest, err
		}
		out, err := h.toolRepo.SearchProducts(ctx, rc.TenantID, in)
		return out, "ok", http.StatusOK, err

	case "get_product_detail":
		var in repository.GetProductDetailToolInput
		if err := decodeStrictJSON(rawBody, &in); err != nil {
			return nil, "error", http.StatusBadRequest, err
		}
		if in.ProductID == nil && in.VariantID == nil && strings.TrimSpace(in.SKU) == "" {
			return nil, "error", http.StatusBadRequest, errors.New("product_id, variant_id, or sku is required")
		}
		out, err := h.toolRepo.GetProductDetail(ctx, rc.TenantID, in)
		if errors.Is(err, repository.ErrNotFound) {
			return nil, "error", http.StatusNotFound, err
		}
		return out, "ok", http.StatusOK, err

	case "get_product_price":
		var in repository.GetProductPriceToolInput
		if err := decodeStrictJSON(rawBody, &in); err != nil {
			return nil, "error", http.StatusBadRequest, err
		}
		ids := collectVariantIDs(in.VariantID, in.VariantIDs)
		if len(ids) == 0 || len(ids) > 5 {
			return nil, "error", http.StatusBadRequest, errors.New("between 1 and 5 variant_ids are required")
		}
		out, err := h.toolRepo.GetProductPrice(ctx, rc.TenantID, ids)
		return out, "ok", http.StatusOK, err

	case "check_inventory":
		var in repository.CheckInventoryToolInput
		if err := decodeStrictJSON(rawBody, &in); err != nil {
			return nil, "error", http.StatusBadRequest, err
		}
		ids := collectVariantIDs(in.VariantID, in.VariantIDs)
		if len(ids) == 0 || len(ids) > 5 {
			return nil, "error", http.StatusBadRequest, errors.New("between 1 and 5 variant_ids are required")
		}
		out, err := h.toolRepo.CheckInventory(ctx, rc.TenantID, ids, in.WarehouseCode)
		return out, "ok", http.StatusOK, err

	case "search_knowledge":
		var in struct {
			Query    string `json:"query"`
			Category string `json:"category"`
			TopK     int    `json:"top_k"`
		}
		if err := decodeStrictJSON(rawBody, &in); err != nil {
			return nil, "error", http.StatusBadRequest, err
		}
		if len(strings.TrimSpace(in.Query)) < 2 {
			return nil, "error", http.StatusBadRequest, errors.New("query must be at least 2 characters")
		}
		topK := in.TopK
		if topK <= 0 || topK > 5 {
			topK = 5
		}

		approvedMap, err := h.kbRepo.ListApprovedDocuments(ctx, rc.TenantID, in.Category)
		if err != nil {
			return nil, "error", http.StatusInternalServerError, err
		}
		if len(approvedMap) == 0 || h.searcher == nil {
			return map[string]any{"chunks": []repository.KnowledgeChunkHit{}}, "ok", http.StatusOK, nil
		}

		approvedIDs := make([]uuid.UUID, 0, len(approvedMap))
		for id := range approvedMap {
			approvedIDs = append(approvedIDs, id)
		}

		hits, err := h.searcher.Search(ctx, repository.KnowledgeSearchRequest{
			TenantID:       rc.TenantID,
			Query:          strings.TrimSpace(in.Query),
			Category:       strings.TrimSpace(in.Category),
			ApprovedDocIDs: approvedIDs,
			TopK:           topK,
		})
		if err != nil {
			return nil, "error", http.StatusInternalServerError, err
		}

		filtered := make([]repository.KnowledgeChunkHit, 0, len(hits))
		for _, hit := range hits {
			meta, approved := approvedMap[hit.DocumentID]
			if !approved {
				continue
			}
			hit.Title = meta.Title
			hit.Category = meta.Category
			hit.Version = meta.Version
			filtered = append(filtered, hit)
			if len(filtered) >= topK {
				break
			}
		}
		return map[string]any{"chunks": filtered}, "ok", http.StatusOK, nil

	case "create_lead":
		var in repository.CreateLeadToolInput
		if err := decodeStrictJSON(rawBody, &in); err != nil {
			return nil, "error", http.StatusBadRequest, err
		}
		if len(strings.TrimSpace(in.Interest)) < 2 {
			return nil, "error", http.StatusBadRequest, errors.New("interest must be at least 2 characters")
		}
		if in.Budget != nil && *in.Budget < 0 {
			return nil, "error", http.StatusBadRequest, errors.New("budget must be >= 0")
		}
		if in.Score < 0 || in.Score > 100 {
			return nil, "error", http.StatusBadRequest, errors.New("score must be between 0 and 100")
		}
		res, status, err := h.toolRepo.CreateLeadFromTool(ctx, rc.TenantID, rc.ConversationID, reqID, in)
		if errors.Is(err, repository.ErrNotFound) {
			return nil, "error", http.StatusNotFound, err
		}
		return res, status, http.StatusOK, err

	case "update_lead":
		var in repository.UpdateLeadToolInput
		if err := decodeStrictJSON(rawBody, &in); err != nil {
			return nil, "error", http.StatusBadRequest, err
		}
		if in.Budget != nil && *in.Budget < 0 {
			return nil, "error", http.StatusBadRequest, errors.New("budget must be >= 0")
		}
		if in.Score != nil && (*in.Score < 0 || *in.Score > 100) {
			return nil, "error", http.StatusBadRequest, errors.New("score must be between 0 and 100")
		}
		if in.Status != nil && *in.Status != "new" && *in.Status != "consulting" && *in.Status != "showroom_visit" {
			return nil, "error", http.StatusBadRequest, errors.New("status must be new, consulting, or showroom_visit")
		}
		res, err := h.toolRepo.UpdateLeadFromTool(ctx, rc.TenantID, rc.ConversationID, reqID, in)
		if errors.Is(err, repository.ErrNotFound) {
			return nil, "error", http.StatusNotFound, errors.New("no lead exists for the current conversation")
		}
		return res, "ok", http.StatusOK, err

	case "request_handoff":
		var in repository.RequestHandoffToolInput
		if err := decodeStrictJSON(rawBody, &in); err != nil {
			return nil, "error", http.StatusBadRequest, err
		}
		if !isValidHandoffReason(in.Reason) || len(strings.TrimSpace(in.Summary)) < 5 {
			return nil, "error", http.StatusBadRequest, errors.New("valid reason and summary (min 5 chars) are required")
		}
		res, err := h.toolRepo.RequestHandoffFromTool(ctx, rc.TenantID, rc.ConversationID, reqID, "ai", in.Reason, in.Summary)
		if errors.Is(err, repository.ErrNotFound) {
			return nil, "error", http.StatusNotFound, err
		}
		if err == nil && h.hub != nil {
			_ = h.hub.Publish(ctx, rc.TenantID, rc.ConversationID, map[string]any{
				"type":            "handoff.triggered",
				"conversation_id": rc.ConversationID,
				"from_status":     res.FromStatus,
				"to_status":       res.ConversationStatus,
				"version":         res.NewVersion,
				"reason":          in.Reason,
				"triggered_at":    time.Now().UTC().Format(time.RFC3339),
			})
		}
		return res, "ok", http.StatusOK, err

	default:
		return nil, "error", http.StatusNotFound, errors.New("unknown tool: " + toolName)
	}
}

func decodeStrictJSON(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}

func findForbiddenField(v any) (string, bool) {
	switch node := v.(type) {
	case map[string]any:
		for k, val := range node {
			if _, forbidden := forbiddenLLMToolFields[strings.ToLower(strings.TrimSpace(k))]; forbidden {
				return k, true
			}
			if found, ok := findForbiddenField(val); ok {
				return found, true
			}
		}
	case []any:
		for _, item := range node {
			if found, ok := findForbiddenField(item); ok {
				return found, true
			}
		}
	}
	return "", false
}

func isWriteTool(toolName string) bool {
	return toolName == "create_lead" || toolName == "update_lead" || toolName == "request_handoff"
}

func collectVariantIDs(single *uuid.UUID, list []uuid.UUID) []uuid.UUID {
	seen := make(map[uuid.UUID]struct{})
	out := make([]uuid.UUID, 0, len(list)+1)
	if single != nil && *single != uuid.Nil {
		seen[*single] = struct{}{}
		out = append(out, *single)
	}
	for _, id := range list {
		if id == uuid.Nil {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func isValidHandoffReason(reason string) bool {
	switch reason {
	case "customer_requested_human", "complex_customization", "bulk_b2b_order",
		"complaint_or_warranty", "discount_negotiation", "low_confidence", "verification_fallback":
		return true
	default:
		return false
	}
}
