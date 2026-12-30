package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/vietsales-ai/go-orchestrator/internal/middleware"
	apierr "github.com/vietsales-ai/go-orchestrator/internal/pkg/errors"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
)

type CRMHandler struct {
	repo *repository.CRMRepository
}

func NewCRMHandler(repo *repository.CRMRepository) *CRMHandler {
	return &CRMHandler{repo: repo}
}

func (h *CRMHandler) ListCustomers(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	page, pageSize := parsePagination(r)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	items, meta, err := h.repo.ListCustomers(r.Context(), ac.TenantID, q, page, pageSize)
	if err != nil {
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list customers", reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "meta": meta})
}

func (h *CRMHandler) GetCustomer(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	id, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid customer id", reqID)
		return
	}

	cust, err := h.repo.GetCustomer(r.Context(), ac.TenantID, id)
	if err != nil {
		handleCRMError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, cust)
}

func (h *CRMHandler) CreateCustomer(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	var req repository.CreateCustomerInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}

	cust, err := h.repo.CreateCustomer(r.Context(), ac.TenantID, ac.UserID, reqID, req)
	if err != nil {
		handleCRMError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusCreated, cust)
}

func (h *CRMHandler) UpdateCustomer(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	id, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid customer id", reqID)
		return
	}

	var req repository.UpdateCustomerInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}

	cust, err := h.repo.UpdateCustomer(r.Context(), ac.TenantID, ac.UserID, reqID, id, req)
	if err != nil {
		handleCRMError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, cust)
}

func (h *CRMHandler) DeleteCustomer(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	id, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid customer id", reqID)
		return
	}

	if err := h.repo.DeleteCustomer(r.Context(), ac.TenantID, ac.UserID, reqID, id); err != nil {
		handleCRMError(w, err, reqID)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *CRMHandler) ListLeads(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	page, pageSize := parsePagination(r)
	filter := repository.LeadFilter{
		Status:   strings.TrimSpace(r.URL.Query().Get("status")),
		Page:     page,
		PageSize: pageSize,
	}
	if filter.Status != "" && !isValidLeadStatus(filter.Status) {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid lead status", reqID)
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
	if rawMin := strings.TrimSpace(r.URL.Query().Get("min_score")); rawMin != "" {
		parsed, err := strconv.Atoi(rawMin)
		if err != nil || parsed < 0 || parsed > 100 {
			apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "min_score must be between 0 and 100", reqID)
			return
		}
		filter.MinScore = &parsed
	}

	items, meta, err := h.repo.ListLeads(r.Context(), ac.TenantID, filter)
	if err != nil {
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list leads", reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "meta": meta})
}

func (h *CRMHandler) GetLead(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	id, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid lead id", reqID)
		return
	}

	lead, err := h.repo.GetLead(r.Context(), ac.TenantID, id)
	if err != nil {
		handleCRMError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, lead)
}

func (h *CRMHandler) CreateLead(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	var req repository.CreateLeadInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}

	details := make([]apierr.ErrorDetail, 0)
	if req.CustomerID == uuid.Nil {
		details = append(details, apierr.ErrorDetail{Field: "customer_id", Reason: "must be a valid uuid"})
	}
	if req.Status != "" && !isValidLeadStatus(req.Status) {
		details = append(details, apierr.ErrorDetail{Field: "status", Reason: "invalid lead status"})
	}
	if req.Budget != nil && *req.Budget < 0 {
		details = append(details, apierr.ErrorDetail{Field: "budget", Reason: "must be >= 0"})
	}
	if req.Score < 0 || req.Score > 100 {
		details = append(details, apierr.ErrorDetail{Field: "score", Reason: "must be between 0 and 100"})
	}
	if len(details) > 0 {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Lead validation failed", reqID, details...)
		return
	}

	lead, created, err := h.repo.CreateLead(r.Context(), ac.TenantID, ac.UserID, reqID, req)
	if err != nil {
		handleCRMError(w, err, reqID)
		return
	}
	statusCode := http.StatusCreated
	if !created {
		statusCode = http.StatusOK
	}
	apierr.WriteJSON(w, statusCode, lead)
}

func (h *CRMHandler) UpdateLead(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	id, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid lead id", reqID)
		return
	}

	var raw map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}

	var in repository.UpdateLeadInput
	if v, ok := raw["status"]; ok {
		var s string
		if err := json.Unmarshal(v, &s); err != nil || !isValidLeadStatus(s) {
			apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid lead status", reqID)
			return
		}
		in.Status = &s
	}
	if v, ok := raw["interest"]; ok {
		var s *string
		if err := json.Unmarshal(v, &s); err != nil {
			apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid interest", reqID)
			return
		}
		in.Interest = s
	}
	if v, ok := raw["budget"]; ok {
		var b *int64
		if err := json.Unmarshal(v, &b); err != nil || (b != nil && *b < 0) {
			apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "budget must be an integer >= 0 in VND", reqID)
			return
		}
		in.Budget = b
	}
	if v, ok := raw["timeline"]; ok {
		var s *string
		if err := json.Unmarshal(v, &s); err != nil {
			apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid timeline", reqID)
			return
		}
		in.Timeline = s
	}
	if v, ok := raw["score"]; ok {
		var sc int
		if err := json.Unmarshal(v, &sc); err != nil || sc < 0 || sc > 100 {
			apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "score must be between 0 and 100", reqID)
			return
		}
		in.Score = &sc
	}
	if v, ok := raw["score_reason"]; ok {
		var reasons []string
		if err := json.Unmarshal(v, &reasons); err != nil {
			apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "score_reason must be an array of strings", reqID)
			return
		}
		in.ScoreReason = &reasons
	}
	if v, ok := raw["assignee_id"]; ok {
		in.AssigneeIDSet = true
		if string(v) != "null" {
			var aid uuid.UUID
			if err := json.Unmarshal(v, &aid); err != nil {
				apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid assignee_id UUID", reqID)
				return
			}
			in.AssigneeID = &aid
		}
	}

	lead, err := h.repo.UpdateLead(r.Context(), ac.TenantID, ac.UserID, reqID, id, in)
	if err != nil {
		handleCRMError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, lead)
}

func (h *CRMHandler) DeleteLead(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	id, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid lead id", reqID)
		return
	}

	if err := h.repo.DeleteLead(r.Context(), ac.TenantID, ac.UserID, reqID, id); err != nil {
		handleCRMError(w, err, reqID)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *CRMHandler) ListLeadActivities(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	leadID, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid lead id", reqID)
		return
	}

	page, pageSize := parsePagination(r)
	items, meta, err := h.repo.ListLeadActivities(r.Context(), ac.TenantID, leadID, page, pageSize)
	if err != nil {
		handleCRMError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "meta": meta})
}

func (h *CRMHandler) CreateLeadActivity(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	leadID, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid lead id", reqID)
		return
	}

	var req repository.CreateSalesActivityInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}
	if !isValidActivityType(req.ActivityType) || strings.TrimSpace(req.Content) == "" {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Valid activity_type and non-empty content are required", reqID)
		return
	}

	act, err := h.repo.CreateLeadActivity(r.Context(), ac.TenantID, leadID, ac.UserID, reqID, req)
	if err != nil {
		handleCRMError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusCreated, act)
}

func handleCRMError(w http.ResponseWriter, err error, reqID string) {
	switch {
	case errors.Is(err, repository.ErrNotFound):
		apierr.WriteError(w, http.StatusNotFound, "NOT_FOUND", "Resource not found", reqID)
	case errors.Is(err, repository.ErrConsentRequired):
		apierr.WriteError(w, http.StatusUnprocessableEntity, "CONSENT_REQUIRED", err.Error(), reqID)
	case errors.Is(err, repository.ErrInvalidReference):
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", err.Error(), reqID)
	default:
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal server error", reqID)
	}
}

func isValidLeadStatus(status string) bool {
	switch status {
	case "new", "consulting", "showroom_visit", "won", "lost", "closed":
		return true
	default:
		return false
	}
}

func isValidActivityType(t string) bool {
	switch t {
	case "note", "call", "handoff", "consent", "status_change":
		return true
	default:
		return false
	}
}
