package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/vietsales-ai/go-orchestrator/internal/auth"
	"github.com/vietsales-ai/go-orchestrator/internal/middleware"
	apierr "github.com/vietsales-ai/go-orchestrator/internal/pkg/errors"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
)

type AdminHandler struct {
	repo        *repository.AdminRepository
	authService *auth.Service
}

func NewAdminHandler(repo *repository.AdminRepository, authService *auth.Service) *AdminHandler {
	return &AdminHandler{
		repo:        repo,
		authService: authService,
	}
}

type createUserRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	FullName string `json:"full_name"`
	Role     string `json:"role"`
}

type updateUserRequest struct {
	FullName *string `json:"full_name"`
	Role     *string `json:"role"`
	Status   *string `json:"status"`
}

func (h *AdminHandler) ListUsers(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	role := strings.TrimSpace(r.URL.Query().Get("role"))
	if role != "" && !middleware.IsValidRole(role) {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid role filter", reqID)
		return
	}
	page, pageSize := parsePagination(r)

	items, meta, err := h.repo.ListUsers(r.Context(), ac.TenantID, role, page, pageSize)
	if err != nil {
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list users", reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "meta": meta})
}

func (h *AdminHandler) GetUser(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	id, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid user id", reqID)
		return
	}

	u, err := h.repo.GetUser(r.Context(), ac.TenantID, id)
	if err != nil {
		handleAdminError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, u)
}

func (h *AdminHandler) CreateUser(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	var req createUserRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}

	details := make([]apierr.ErrorDetail, 0)
	if !strings.Contains(strings.TrimSpace(req.Email), "@") {
		details = append(details, apierr.ErrorDetail{Field: "email", Reason: "must be a valid email"})
	}
	if len(req.Password) < 8 {
		details = append(details, apierr.ErrorDetail{Field: "password", Reason: "must be at least 8 characters"})
	}
	if strings.TrimSpace(req.FullName) == "" {
		details = append(details, apierr.ErrorDetail{Field: "full_name", Reason: "must not be empty"})
	}
	if !middleware.IsValidRole(req.Role) {
		details = append(details, apierr.ErrorDetail{Field: "role", Reason: "must be admin, sales_manager, or sales"})
	}
	if len(details) > 0 {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "User validation failed", reqID, details...)
		return
	}

	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to hash password", reqID)
		return
	}

	created, err := h.repo.CreateUser(r.Context(), ac.TenantID, ac.UserID, reqID, repository.CreateUserInput{
		Email:        req.Email,
		PasswordHash: hash,
		FullName:     req.FullName,
		Role:         req.Role,
	})
	if err != nil {
		handleAdminError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusCreated, created)
}

func (h *AdminHandler) UpdateUser(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	id, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid user id", reqID)
		return
	}

	var req updateUserRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}
	if req.FullName != nil && strings.TrimSpace(*req.FullName) == "" {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "full_name must not be empty", reqID)
		return
	}
	if req.Role != nil && !middleware.IsValidRole(*req.Role) {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "role must be admin, sales_manager, or sales", reqID)
		return
	}
	if req.Status != nil && *req.Status != "active" && *req.Status != "disabled" {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "status must be active or disabled", reqID)
		return
	}

	updated, err := h.repo.UpdateUser(r.Context(), ac.TenantID, id, ac.UserID, reqID, repository.UpdateUserInput{
		FullName: req.FullName,
		Role:     req.Role,
		Status:   req.Status,
	})
	if err != nil {
		handleAdminError(w, err, reqID)
		return
	}

	if updated.Status == "disabled" && h.authService != nil {
		_ = h.authService.RevokeAllUserSessions(r.Context(), id)
	}
	apierr.WriteJSON(w, http.StatusOK, updated)
}

func (h *AdminHandler) DeleteUser(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	id, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid user id", reqID)
		return
	}

	if err := h.repo.DeleteUser(r.Context(), ac.TenantID, id, ac.UserID, reqID); err != nil {
		handleAdminError(w, err, reqID)
		return
	}
	if h.authService != nil {
		_ = h.authService.RevokeAllUserSessions(r.Context(), id)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *AdminHandler) GetAnalyticsSummary(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	rangeKey := strings.TrimSpace(r.URL.Query().Get("range"))
	if rangeKey == "" {
		rangeKey = "7d"
	}
	if rangeKey != "7d" && rangeKey != "30d" {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "range must be 7d or 30d", reqID)
		return
	}

	summary, err := h.repo.GetAnalyticsSummary(r.Context(), ac.TenantID, rangeKey)
	if err != nil {
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to compute analytics summary", reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, summary)
}

func (h *AdminHandler) ListAuditLogs(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	page, pageSize := parsePagination(r)
	filter := repository.AuditLogFilter{
		Action:       strings.TrimSpace(r.URL.Query().Get("action")),
		ResourceType: strings.TrimSpace(r.URL.Query().Get("resource_type")),
		RequestID:    strings.TrimSpace(r.URL.Query().Get("request_id")),
		Page:         page,
		PageSize:     pageSize,
	}

	if rawActor := strings.TrimSpace(r.URL.Query().Get("actor_id")); rawActor != "" {
		parsed, err := uuid.Parse(rawActor)
		if err != nil {
			apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid actor_id UUID", reqID)
			return
		}
		filter.ActorID = &parsed
	}
	if rawFrom := strings.TrimSpace(r.URL.Query().Get("from")); rawFrom != "" {
		t, err := time.Parse(time.RFC3339, rawFrom)
		if err != nil {
			apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "from must be RFC3339 timestamp", reqID)
			return
		}
		filter.From = &t
	}
	if rawTo := strings.TrimSpace(r.URL.Query().Get("to")); rawTo != "" {
		t, err := time.Parse(time.RFC3339, rawTo)
		if err != nil {
			apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "to must be RFC3339 timestamp", reqID)
			return
		}
		filter.To = &t
	}

	items, meta, err := h.repo.ListAuditLogs(r.Context(), ac.TenantID, filter)
	if err != nil {
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list audit logs", reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "meta": meta})
}

func handleAdminError(w http.ResponseWriter, err error, reqID string) {
	switch {
	case errors.Is(err, repository.ErrNotFound):
		apierr.WriteError(w, http.StatusNotFound, "NOT_FOUND", "User not found", reqID)
	case errors.Is(err, repository.ErrUserAlreadyMember):
		apierr.WriteError(w, http.StatusConflict, "CONFLICT", err.Error(), reqID)
	case errors.Is(err, repository.ErrLastAdminProtected):
		apierr.WriteError(w, http.StatusConflict, "LAST_ADMIN_PROTECTED", err.Error(), reqID)
	case errors.Is(err, repository.ErrCannotDeleteSelf):
		apierr.WriteError(w, http.StatusConflict, "CANNOT_DELETE_SELF", err.Error(), reqID)
	default:
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal server error", reqID)
	}
}
