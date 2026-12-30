package handlers

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"github.com/vietsales-ai/go-orchestrator/internal/middleware"
	apierr "github.com/vietsales-ai/go-orchestrator/internal/pkg/errors"
	"github.com/vietsales-ai/go-orchestrator/internal/pkg/storage"
	"github.com/vietsales-ai/go-orchestrator/internal/queue"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
)

const maxKnowledgeUploadBytes = 25 << 20

type KnowledgeHandler struct {
	repo     *repository.KnowledgeRepository
	store    storage.ObjectStore
	producer *queue.StreamProducer
}

func NewKnowledgeHandler(
	repo *repository.KnowledgeRepository,
	store storage.ObjectStore,
	producer *queue.StreamProducer,
) *KnowledgeHandler {
	return &KnowledgeHandler{
		repo:     repo,
		store:    store,
		producer: producer,
	}
}

type knowledgeChunkPreview struct {
	ChunkIndex int    `json:"chunk_index"`
	Heading    string `json:"heading,omitempty"`
	Content    string `json:"content"`
}

type knowledgeDocumentDetail struct {
	repository.KnowledgeDocument
	ChunkPreviews []knowledgeChunkPreview `json:"chunk_previews"`
}

func (h *KnowledgeHandler) ListDocuments(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	page, pageSize := parsePagination(r)
	filter := repository.KnowledgeListFilter{
		Category: strings.TrimSpace(r.URL.Query().Get("category")),
		Status:   strings.TrimSpace(r.URL.Query().Get("status")),
		Query:    strings.TrimSpace(r.URL.Query().Get("q")),
		Page:     page,
		PageSize: pageSize,
	}
	if filter.Status != "" && !isValidKnowledgeStatus(filter.Status) {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid knowledge document status", reqID)
		return
	}

	items, meta, err := h.repo.ListDocuments(r.Context(), ac.TenantID, filter)
	if err != nil {
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list knowledge documents", reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "meta": meta})
}

func (h *KnowledgeHandler) GetDocument(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	id, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid document id", reqID)
		return
	}

	doc, err := h.repo.GetDocument(r.Context(), ac.TenantID, id)
	if err != nil {
		handleKnowledgeError(w, err, reqID)
		return
	}

	previews := make([]knowledgeChunkPreview, 0)
	if h.store != nil {
		candidateKeys := []string{
			fmt.Sprintf("%s/%s/v%d/preview.json", ac.TenantID.String(), doc.ID.String(), doc.Version),
			fmt.Sprintf("%s/%s/v%d/chunks_preview.json", ac.TenantID.String(), doc.ID.String(), doc.Version),
		}
		for _, previewKey := range candidateKeys {
			if raw, err := h.store.GetObject(r.Context(), previewKey); err == nil && len(raw) > 0 {
				if err := json.Unmarshal(raw, &previews); err == nil {
					break
				}
			}
		}
	}

	apierr.WriteJSON(w, http.StatusOK, knowledgeDocumentDetail{
		KnowledgeDocument: *doc,
		ChunkPreviews:     previews,
	})
}

func (h *KnowledgeHandler) UploadDocument(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxKnowledgeUploadBytes)
	if err := r.ParseMultipartForm(maxKnowledgeUploadBytes); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			apierr.WriteError(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Knowledge file exceeds 25MB limit", reqID)
			return
		}
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid multipart form payload", reqID)
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Missing multipart field 'file'", reqID)
		return
	}
	defer func() {
		_ = file.Close()
	}()

	ext := strings.ToLower(filepath.Ext(header.Filename))
	if ext != ".pdf" && ext != ".docx" {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Only .pdf and .docx files are supported", reqID,
			apierr.ErrorDetail{Field: "file", Reason: "must have .pdf or .docx extension"})
		return
	}

	title := strings.TrimSpace(r.FormValue("title"))
	categoryStr := strings.TrimSpace(r.FormValue("category"))
	if len(title) < 2 || len(categoryStr) < 2 {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "title and category (min 2 chars) are required", reqID)
		return
	}

	data, err := io.ReadAll(file)
	if err != nil || len(data) == 0 {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Uploaded file is empty or unreadable", reqID)
		return
	}

	sum := sha256.Sum256(data)
	shaHex := hex.EncodeToString(sum[:])

	docID := uuid.New()
	safeName := sanitizeFileName(header.Filename)
	fileKey := fmt.Sprintf("%s/%s/v1/%s", ac.TenantID.String(), docID.String(), safeName)

	contentType := "application/pdf"
	if ext == ".docx" {
		contentType = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	}

	if h.store == nil {
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Object storage is not configured", reqID)
		return
	}
	if err := h.store.PutObject(r.Context(), fileKey, contentType, data); err != nil {
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to upload document to object storage", reqID)
		return
	}

	doc, err := h.repo.CreateDocument(r.Context(), ac.TenantID, ac.UserID, reqID, repository.CreateKnowledgeDocInput{
		ID:         docID,
		Title:      title,
		Category:   &categoryStr,
		FileKey:    fileKey,
		FileSHA256: shaHex,
		Version:    1,
		Status:     "indexing",
	})
	if err != nil {
		_ = h.store.DeleteObject(r.Context(), fileKey)
		handleKnowledgeError(w, err, reqID)
		return
	}

	if h.producer != nil {
		if _, err := h.producer.PublishKBEvent(r.Context(), queue.KBEvent{
			EventType:  queue.EventKBIngest,
			TenantID:   ac.TenantID,
			DocumentID: doc.ID,
			Title:      doc.Title,
			Version:    doc.Version,
			FileKey:    doc.FileKey,
			FileSHA256: doc.FileSHA256,
			Category:   categoryStr,
		}); err != nil {
			apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to enqueue document ingestion event", reqID)
			return
		}
	}

	apierr.WriteJSON(w, http.StatusAccepted, doc)
}

func (h *KnowledgeHandler) ApproveDocument(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	docID, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid document id", reqID)
		return
	}

	doc, err := h.repo.ApproveDocument(r.Context(), ac.TenantID, docID, ac.UserID, reqID)
	if err != nil {
		handleKnowledgeError(w, err, reqID)
		return
	}

	category := ""
	if doc.Category != nil {
		category = *doc.Category
	}
	if h.producer != nil {
		if _, err := h.producer.PublishKBEvent(r.Context(), queue.KBEvent{
			EventType:    queue.EventKBUpsert,
			TenantID:     ac.TenantID,
			DocumentID:   doc.ID,
			Title:        doc.Title,
			Version:      doc.Version,
			FileKey:      doc.FileKey,
			Category:     category,
			VectorPrefix: doc.ID.String() + "#",
		}); err != nil {
			apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to enqueue vector upsert event", reqID)
			return
		}
	}

	apierr.WriteJSON(w, http.StatusOK, doc)
}

func (h *KnowledgeHandler) DeleteDocument(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		apierr.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required", reqID)
		return
	}

	docID, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid document id", reqID)
		return
	}

	doc, err := h.repo.DeleteDocument(r.Context(), ac.TenantID, docID, ac.UserID, reqID)
	if err != nil {
		handleKnowledgeError(w, err, reqID)
		return
	}

	if h.producer != nil {
		_, _ = h.producer.PublishKBEvent(r.Context(), queue.KBEvent{
			EventType:    queue.EventKBDelete,
			TenantID:     ac.TenantID,
			DocumentID:   doc.ID,
			Version:      doc.Version,
			VectorPrefix: doc.ID.String() + "#",
		})
	}

	w.WriteHeader(http.StatusNoContent)
}

type ingestionStatusCallbackRequest struct {
	TenantID     uuid.UUID `json:"tenant_id"`
	Status       string    `json:"status"`
	ChunkCount   int       `json:"chunk_count"`
	PreviewKey   *string   `json:"preview_key"`
	ErrorMessage *string   `json:"error_message"`
}

func (h *KnowledgeHandler) UpdateIngestionStatus(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	docID, err := parseUUIDParam(r, "id")
	if err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid document id", reqID)
		return
	}

	var req ingestionStatusCallbackRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON payload", reqID)
		return
	}
	if req.TenantID == uuid.Nil {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "tenant_id is required", reqID)
		return
	}
	if req.Status != "pending_review" && req.Status != "failed" {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "status must be pending_review or failed", reqID)
		return
	}
	if req.ChunkCount < 0 {
		apierr.WriteError(w, http.StatusBadRequest, "VALIDATION_ERROR", "chunk_count must be >= 0", reqID)
		return
	}

	doc, err := h.repo.UpdateIngestionStatus(r.Context(), req.TenantID, docID, reqID, repository.UpdateIngestionStatusInput{
		Status:       req.Status,
		ChunkCount:   req.ChunkCount,
		PreviewKey:   req.PreviewKey,
		ErrorMessage: req.ErrorMessage,
	})
	if err != nil {
		handleKnowledgeError(w, err, reqID)
		return
	}
	apierr.WriteJSON(w, http.StatusOK, doc)
}

func handleKnowledgeError(w http.ResponseWriter, err error, reqID string) {
	switch {
	case errors.Is(err, repository.ErrNotFound):
		apierr.WriteError(w, http.StatusNotFound, "NOT_FOUND", "Knowledge document not found", reqID)
	case errors.Is(err, repository.ErrInvalidDocumentState):
		apierr.WriteError(w, http.StatusConflict, "INVALID_DOCUMENT_STATE", "Document must be in pending_review status to approve", reqID)
	default:
		apierr.WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal server error", reqID)
	}
}

func isValidKnowledgeStatus(status string) bool {
	switch status {
	case "pending", "indexing", "pending_review", "approved", "failed", "archived":
		return true
	default:
		return false
	}
}

func sanitizeFileName(raw string) string {
	base := path.Base(strings.ReplaceAll(raw, "\\", "/"))
	base = strings.TrimSpace(base)
	if base == "" || base == "." || base == "/" {
		return "document.pdf"
	}
	return strings.ReplaceAll(base, " ", "_")
}
