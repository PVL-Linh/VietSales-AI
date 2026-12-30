package handlers

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/vietsales-ai/go-orchestrator/internal/middleware"
	apierr "github.com/vietsales-ai/go-orchestrator/internal/pkg/errors"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
)

type SettingsHandler struct {
	repo *repository.SettingsRepository
}

func NewSettingsHandler(repo *repository.SettingsRepository) *SettingsHandler {
	return &SettingsHandler{repo: repo}
}

func (h *SettingsHandler) Get(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	settings, err := h.repo.Get(r.Context(), ac.TenantID)
	if err != nil {
		if errors.Is(err, repository.ErrSettingsNotFound) {
			apierr.WriteError(w, http.StatusNotFound, "NOT_FOUND", "Tenant settings not found", reqID)
			return
		}
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to load tenant settings", reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, settings)
}

func (h *SettingsHandler) Update(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	var req repository.UpdateSettingsInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}
	if req.HandoffTimeoutSec != nil && *req.HandoffTimeoutSec < 30 {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "handoff_timeout_sec must be at least 30", reqID,
			apierr.ErrorDetail{Field: "handoff_timeout_sec", Reason: "must be >= 30"},
		)
		return
	}

	updated, err := h.repo.Update(r.Context(), ac.TenantID, req)
	if err != nil {
		if errors.Is(err, repository.ErrSettingsNotFound) {
			apierr.WriteError(w, http.StatusNotFound, "NOT_FOUND", "Tenant settings not found", reqID)
			return
		}
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to update tenant settings", reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, updated)
}
