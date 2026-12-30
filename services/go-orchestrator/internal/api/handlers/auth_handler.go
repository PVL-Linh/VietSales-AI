package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/vietsales-ai/go-orchestrator/internal/auth"
	"github.com/vietsales-ai/go-orchestrator/internal/middleware"
	apierr "github.com/vietsales-ai/go-orchestrator/internal/pkg/errors"
)

type AuthHandler struct {
	service *auth.Service
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type refreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

func NewAuthHandler(service *auth.Service) *AuthHandler {
	return &AuthHandler{service: service}
}

func (h *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	var req loginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}
	if strings.TrimSpace(req.Email) == "" || req.Password == "" {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Email and password are required", reqID,
			apierr.ErrorDetail{Field: "email", Reason: "must not be empty"},
			apierr.ErrorDetail{Field: "password", Reason: "must not be empty"},
		)
		return
	}

	resp, err := h.service.Login(r.Context(), req.Email, req.Password)
	if err != nil {
		switch {
		case errors.Is(err, auth.ErrInvalidCredentials), errors.Is(err, auth.ErrAccountInactive):
			apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid email or password", reqID)
		default:
			apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to authenticate user", reqID)
		}
		return
	}
	apierr.WriteJSON(w, http.StatusOK, resp)
}

func (h *AuthHandler) Refresh(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	var req refreshRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}
	if strings.TrimSpace(req.RefreshToken) == "" {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "refresh_token is required", reqID,
			apierr.ErrorDetail{Field: "refresh_token", Reason: "must not be empty"},
		)
		return
	}

	resp, err := h.service.Refresh(r.Context(), req.RefreshToken)
	if err != nil {
		switch {
		case errors.Is(err, auth.ErrInvalidToken), errors.Is(err, auth.ErrAccountInactive):
			apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid or expired refresh token", reqID)
		default:
			apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to refresh token", reqID)
		}
		return
	}
	apierr.WriteJSON(w, http.StatusOK, resp)
}

func (h *AuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	var req refreshRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}
	if strings.TrimSpace(req.RefreshToken) == "" {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "refresh_token is required", reqID,
			apierr.ErrorDetail{Field: "refresh_token", Reason: "must not be empty"},
		)
		return
	}

	if err := h.service.Logout(r.Context(), req.RefreshToken, ac.UserID); err != nil {
		if errors.Is(err, auth.ErrInvalidToken) {
			apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid refresh token", reqID)
			return
		}
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to revoke session", reqID)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *AuthHandler) Me(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	resp, err := h.service.GetMe(r.Context(), ac.TenantID, ac.UserID)
	if err != nil {
		if errors.Is(err, auth.ErrInvalidToken) {
			apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Membership not found", reqID)
			return
		}
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to load user profile", reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, resp)
}
