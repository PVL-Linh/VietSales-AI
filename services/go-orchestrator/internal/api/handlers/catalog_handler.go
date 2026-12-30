package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/vietsales-ai/go-orchestrator/internal/middleware"
	apierr "github.com/vietsales-ai/go-orchestrator/internal/pkg/errors"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
	"github.com/vietsales-ai/go-orchestrator/internal/service"
)

const maxImportUploadBytes = 20 << 20

type CatalogHandler struct {
	repo          *repository.CatalogRepository
	importService *service.ImportService
}

func NewCatalogHandler(repo *repository.CatalogRepository, importService *service.ImportService) *CatalogHandler {
	return &CatalogHandler{
		repo:          repo,
		importService: importService,
	}
}

func (h *CatalogHandler) ListCategories(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	page, pageSize := parsePagination(r)
	var parentID *uuid.UUID
	if raw := strings.TrimSpace(r.URL.Query().Get("parent_id")); raw != "" {
		parsed, err := uuid.Parse(raw)
		if err != nil {
			apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid parent_id UUID", reqID,
				apierr.ErrorDetail{Field: "parent_id", Reason: "must be a valid uuid"})
			return
		}
		parentID = &parsed
	}

	items, meta, err := h.repo.ListCategories(r.Context(), ac.TenantID, parentID, page, pageSize)
	if err != nil {
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list categories", reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "meta": meta})
}

func (h *CatalogHandler) GetCategory(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	id, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid category id", reqID)
		return
	}

	cat, err := h.repo.GetCategory(r.Context(), ac.TenantID, id)
	if err != nil {
		handleCatalogError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, cat)
}

func (h *CatalogHandler) CreateCategory(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	var req repository.CreateCategoryInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Category name is required", reqID,
			apierr.ErrorDetail{Field: "name", Reason: "must not be empty"})
		return
	}

	cat, err := h.repo.CreateCategory(r.Context(), ac.TenantID, ac.UserID, reqID, req)
	if err != nil {
		handleCatalogError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusCreated, cat)
}

func (h *CatalogHandler) UpdateCategory(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	id, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid category id", reqID)
		return
	}

	var raw map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}

	var input repository.UpdateCategoryInput
	if nameRaw, exists := raw["name"]; exists {
		var name string
		if err := json.Unmarshal(nameRaw, &name); err != nil || strings.TrimSpace(name) == "" {
			apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid category name", reqID,
				apierr.ErrorDetail{Field: "name", Reason: "must be a non-empty string"})
			return
		}
		input.Name = &name
	}
	if parentRaw, exists := raw["parent_id"]; exists {
		input.ParentIDSet = true
		if string(parentRaw) != "null" {
			var pid uuid.UUID
			if err := json.Unmarshal(parentRaw, &pid); err != nil {
				apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid parent_id", reqID,
					apierr.ErrorDetail{Field: "parent_id", Reason: "must be a valid uuid or null"})
				return
			}
			input.ParentID = &pid
		}
	}

	cat, err := h.repo.UpdateCategory(r.Context(), ac.TenantID, ac.UserID, reqID, id, input)
	if err != nil {
		handleCatalogError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, cat)
}

func (h *CatalogHandler) DeleteCategory(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	id, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid category id", reqID)
		return
	}

	if err := h.repo.DeleteCategory(r.Context(), ac.TenantID, ac.UserID, reqID, id); err != nil {
		handleCatalogError(w, err, reqID)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *CatalogHandler) ListProducts(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	page, pageSize := parsePagination(r)
	filter := repository.ProductListFilter{
		Query:    strings.TrimSpace(r.URL.Query().Get("q")),
		RoomType: strings.TrimSpace(r.URL.Query().Get("room_type")),
		Style:    strings.TrimSpace(r.URL.Query().Get("style")),
		Status:   strings.TrimSpace(r.URL.Query().Get("status")),
		Page:     page,
		PageSize: pageSize,
	}

	if rawCat := strings.TrimSpace(r.URL.Query().Get("category_id")); rawCat != "" {
		parsed, err := uuid.Parse(rawCat)
		if err != nil {
			apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid category_id UUID", reqID,
				apierr.ErrorDetail{Field: "category_id", Reason: "must be a valid uuid"})
			return
		}
		filter.CategoryID = &parsed
	}
	if filter.Status != "" && !isValidProductStatus(filter.Status) {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid product status", reqID,
			apierr.ErrorDetail{Field: "status", Reason: "must be active, inactive, or discontinued"})
		return
	}

	items, meta, err := h.repo.ListProducts(r.Context(), ac.TenantID, filter)
	if err != nil {
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list products", reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "meta": meta})
}

func (h *CatalogHandler) GetProduct(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	id, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid product id", reqID)
		return
	}

	detail, err := h.repo.GetProductDetail(r.Context(), ac.TenantID, id)
	if err != nil {
		handleCatalogError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, detail)
}

func (h *CatalogHandler) CreateProduct(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	var req repository.CreateProductInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Product name is required", reqID,
			apierr.ErrorDetail{Field: "name", Reason: "must not be empty"})
		return
	}
	if req.Status != "" && !isValidProductStatus(req.Status) {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid product status", reqID,
			apierr.ErrorDetail{Field: "status", Reason: "must be active, inactive, or discontinued"})
		return
	}

	product, err := h.repo.CreateProduct(r.Context(), ac.TenantID, ac.UserID, reqID, req)
	if err != nil {
		handleCatalogError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusCreated, product)
}

func (h *CatalogHandler) UpdateProduct(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	id, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid product id", reqID)
		return
	}

	var raw map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}

	var in repository.UpdateProductInput
	if v, ok := raw["category_id"]; ok {
		in.CategoryIDSet = true
		if string(v) != "null" {
			var cid uuid.UUID
			if err := json.Unmarshal(v, &cid); err != nil {
				apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid category_id", reqID)
				return
			}
			in.CategoryID = &cid
		}
	}
	if v, ok := raw["name"]; ok {
		var s string
		if err := json.Unmarshal(v, &s); err != nil || strings.TrimSpace(s) == "" {
			apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid product name", reqID)
			return
		}
		in.Name = &s
	}
	if v, ok := raw["style"]; ok {
		var s *string
		if err := json.Unmarshal(v, &s); err != nil {
			apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid style", reqID)
			return
		}
		in.Style = s
	}
	if v, ok := raw["room_type"]; ok {
		var s *string
		if err := json.Unmarshal(v, &s); err != nil {
			apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid room_type", reqID)
			return
		}
		in.RoomType = s
	}
	if v, ok := raw["description"]; ok {
		var s *string
		if err := json.Unmarshal(v, &s); err != nil {
			apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid description", reqID)
			return
		}
		in.Description = s
	}
	if v, ok := raw["status"]; ok {
		var s string
		if err := json.Unmarshal(v, &s); err != nil || !isValidProductStatus(s) {
			apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid status", reqID)
			return
		}
		in.Status = &s
	}

	product, err := h.repo.UpdateProduct(r.Context(), ac.TenantID, ac.UserID, reqID, id, in)
	if err != nil {
		handleCatalogError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, product)
}

func (h *CatalogHandler) DeleteProduct(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	id, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid product id", reqID)
		return
	}

	if err := h.repo.DeleteProduct(r.Context(), ac.TenantID, ac.UserID, reqID, id); err != nil {
		handleCatalogError(w, err, reqID)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *CatalogHandler) ListVariants(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	productID, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid product id", reqID)
		return
	}

	items, err := h.repo.ListVariants(r.Context(), ac.TenantID, productID)
	if err != nil {
		handleCatalogError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *CatalogHandler) GetVariant(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	productID, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid product id", reqID)
		return
	}
	variantID, err := parseUUIDParam(r, "variantId")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid variant id", reqID)
		return
	}

	v, err := h.repo.GetVariant(r.Context(), ac.TenantID, productID, variantID)
	if err != nil {
		handleCatalogError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, v)
}

type createVariantRequest struct {
	SKU       string     `json:"sku"`
	Material  *string    `json:"material"`
	Color     *string    `json:"color"`
	WidthMM   *int       `json:"width_mm"`
	HeightMM  *int       `json:"height_mm"`
	DepthMM   *int       `json:"depth_mm"`
	Price     *int64     `json:"price"`
	ValidFrom *time.Time `json:"valid_from"`
	ValidTo   *time.Time `json:"valid_to"`
	ImageURLs []string   `json:"image_urls"`
}

func (h *CatalogHandler) CreateVariant(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	productID, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid product id", reqID)
		return
	}

	var req createVariantRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}

	details := validateDimensions(req.WidthMM, req.HeightMM, req.DepthMM)
	if strings.TrimSpace(req.SKU) == "" {
		details = append(details, apierr.ErrorDetail{Field: "sku", Reason: "must not be empty"})
	}
	if req.Price == nil || *req.Price < 0 {
		details = append(details, apierr.ErrorDetail{Field: "price", Reason: "must be a non-negative integer in VND"})
	}
	if len(details) > 0 {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Variant validation failed", reqID, details...)
		return
	}

	v, err := h.repo.CreateVariant(r.Context(), ac.TenantID, ac.UserID, reqID, productID, repository.CreateVariantInput{
		SKU:       req.SKU,
		Material:  req.Material,
		Color:     req.Color,
		WidthMM:   req.WidthMM,
		HeightMM:  req.HeightMM,
		DepthMM:   req.DepthMM,
		Price:     *req.Price,
		ValidFrom: req.ValidFrom,
		ValidTo:   req.ValidTo,
		ImageURLs: req.ImageURLs,
	})
	if err != nil {
		handleCatalogError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusCreated, v)
}

type updateVariantRequest struct {
	SKU       *string    `json:"sku"`
	Material  *string    `json:"material"`
	Color     *string    `json:"color"`
	WidthMM   *int       `json:"width_mm"`
	HeightMM  *int       `json:"height_mm"`
	DepthMM   *int       `json:"depth_mm"`
	Price     *int64     `json:"price"`
	ValidFrom *time.Time `json:"valid_from"`
	ValidTo   *time.Time `json:"valid_to"`
	ImageURLs *[]string  `json:"image_urls"`
}

func (h *CatalogHandler) UpdateVariant(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	productID, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid product id", reqID)
		return
	}
	variantID, err := parseUUIDParam(r, "variantId")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid variant id", reqID)
		return
	}

	var req updateVariantRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}

	details := validateDimensions(req.WidthMM, req.HeightMM, req.DepthMM)
	if req.SKU != nil && strings.TrimSpace(*req.SKU) == "" {
		details = append(details, apierr.ErrorDetail{Field: "sku", Reason: "must not be empty"})
	}
	if req.Price != nil && *req.Price < 0 {
		details = append(details, apierr.ErrorDetail{Field: "price", Reason: "must be a non-negative integer in VND"})
	}
	if len(details) > 0 {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Variant validation failed", reqID, details...)
		return
	}

	v, err := h.repo.UpdateVariant(r.Context(), ac.TenantID, ac.UserID, reqID, productID, variantID, repository.UpdateVariantInput{
		SKU:       req.SKU,
		Material:  req.Material,
		Color:     req.Color,
		WidthMM:   req.WidthMM,
		HeightMM:  req.HeightMM,
		DepthMM:   req.DepthMM,
		Price:     req.Price,
		ValidFrom: req.ValidFrom,
		ValidTo:   req.ValidTo,
		ImageURLs: req.ImageURLs,
	})
	if err != nil {
		handleCatalogError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, v)
}

func (h *CatalogHandler) DeleteVariant(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	productID, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid product id", reqID)
		return
	}
	variantID, err := parseUUIDParam(r, "variantId")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid variant id", reqID)
		return
	}

	if err := h.repo.DeleteVariant(r.Context(), ac.TenantID, ac.UserID, reqID, productID, variantID); err != nil {
		handleCatalogError(w, err, reqID)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *CatalogHandler) ListWarehouses(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	page, pageSize := parsePagination(r)
	var isActive *bool
	if raw := strings.TrimSpace(r.URL.Query().Get("is_active")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid is_active boolean", reqID)
			return
		}
		isActive = &parsed
	}

	items, meta, err := h.repo.ListWarehouses(r.Context(), ac.TenantID, isActive, page, pageSize)
	if err != nil {
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list warehouses", reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "meta": meta})
}

func (h *CatalogHandler) GetWarehouse(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	id, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid warehouse id", reqID)
		return
	}

	wh, err := h.repo.GetWarehouse(r.Context(), ac.TenantID, id)
	if err != nil {
		handleCatalogError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, wh)
}

func (h *CatalogHandler) CreateWarehouse(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	var req repository.CreateWarehouseInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}
	if strings.TrimSpace(req.Code) == "" || strings.TrimSpace(req.Name) == "" {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Warehouse code and name are required", reqID)
		return
	}

	wh, err := h.repo.CreateWarehouse(r.Context(), ac.TenantID, ac.UserID, reqID, req)
	if err != nil {
		handleCatalogError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusCreated, wh)
}

func (h *CatalogHandler) UpdateWarehouse(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	id, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid warehouse id", reqID)
		return
	}

	var req repository.UpdateWarehouseInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}
	if req.Code != nil && strings.TrimSpace(*req.Code) == "" {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Warehouse code must not be empty", reqID)
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) == "" {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Warehouse name must not be empty", reqID)
		return
	}

	wh, err := h.repo.UpdateWarehouse(r.Context(), ac.TenantID, ac.UserID, reqID, id, req)
	if err != nil {
		handleCatalogError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, wh)
}

func (h *CatalogHandler) DeleteWarehouse(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	id, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid warehouse id", reqID)
		return
	}

	if err := h.repo.DeleteWarehouse(r.Context(), ac.TenantID, ac.UserID, reqID, id); err != nil {
		handleCatalogError(w, err, reqID)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *CatalogHandler) UpsertInventory(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	var req repository.UpsertInventoryInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}
	if req.VariantID == uuid.Nil || req.WarehouseID == uuid.Nil || req.Quantity < 0 {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Valid variant_id, warehouse_id, and quantity >= 0 are required", reqID)
		return
	}

	rec, err := h.repo.UpsertInventory(r.Context(), ac.TenantID, ac.UserID, reqID, req)
	if err != nil {
		handleCatalogError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, rec)
}

func (h *CatalogHandler) UploadImport(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxImportUploadBytes)
	if err := r.ParseMultipartForm(maxImportUploadBytes); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			apierr.WriteError(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Import file exceeds 20MB limit", reqID)
			return
		}
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid multipart form payload", reqID)
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Missing multipart field 'file'", reqID,
			apierr.ErrorDetail{Field: "file", Reason: "must be provided"})
		return
	}
	defer func() {
		_ = file.Close()
	}()

	content, err := io.ReadAll(file)
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Failed to read uploaded file", reqID)
		return
	}

	mode := strings.TrimSpace(r.URL.Query().Get("mode"))
	if mode == "" {
		mode = strings.TrimSpace(r.FormValue("mode"))
	}

	job, err := h.importService.ProcessUpload(r.Context(), ac.TenantID, ac.UserID, reqID, header.Filename, mode, content)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrUnsupportedFileType),
			errors.Is(err, service.ErrInvalidImportMode),
			errors.Is(err, service.ErrEmptyImportFile),
			errors.Is(err, service.ErrMissingColumns):
			apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", err.Error(), reqID)
		default:
			apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to process import file", reqID)
		}
		return
	}
	apierr.WriteJSON(w, http.StatusAccepted, job)
}

func (h *CatalogHandler) GetImportJob(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	id, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid import job id", reqID)
		return
	}

	job, err := h.importService.GetImportJob(r.Context(), ac.TenantID, id)
	if err != nil {
		handleCatalogError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, job)
}

func handleCatalogError(w http.ResponseWriter, err error, reqID string) {
	switch {
	case errors.Is(err, repository.ErrNotFound):
		apierr.WriteError(w, http.StatusNotFound, "NOT_FOUND", "Resource not found", reqID)
	case errors.Is(err, repository.ErrSelfParentCategory),
		errors.Is(err, repository.ErrInvalidPriceWindow),
		errors.Is(err, repository.ErrInvalidReference):
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", err.Error(), reqID)
	case errors.Is(err, repository.ErrDuplicateSKU),
		errors.Is(err, repository.ErrDuplicateWarehouseCode):
		apierr.WriteError(w, http.StatusConflict, "CONFLICT", err.Error(), reqID)
	default:
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal server error", reqID)
	}
}

func parseUUIDParam(r *http.Request, name string) (uuid.UUID, error) {
	return uuid.Parse(strings.TrimSpace(chi.URLParam(r, name)))
}

func parsePagination(r *http.Request) (int, int) {
	page := 1
	pageSize := 20
	if raw := strings.TrimSpace(r.URL.Query().Get("page")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 1 {
			page = v
		}
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("page_size")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 1 && v <= 100 {
			pageSize = v
		}
	}
	return page, pageSize
}

func isValidProductStatus(s string) bool {
	switch s {
	case "active", "inactive", "discontinued":
		return true
	default:
		return false
	}
}

func validateDimensions(w, h, d *int) []apierr.ErrorDetail {
	details := make([]apierr.ErrorDetail, 0)
	if w != nil && *w <= 0 {
		details = append(details, apierr.ErrorDetail{Field: "width_mm", Reason: "must be greater than 0"})
	}
	if h != nil && *h <= 0 {
		details = append(details, apierr.ErrorDetail{Field: "height_mm", Reason: "must be greater than 0"})
	}
	if d != nil && *d <= 0 {
		details = append(details, apierr.ErrorDetail{Field: "depth_mm", Reason: "must be greater than 0"})
	}
	return details
}
