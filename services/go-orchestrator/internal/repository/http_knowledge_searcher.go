package repository

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
)

type HTTPKnowledgeSearcher struct {
	baseURL       string
	serviceSecret string
	client        *http.Client
}

func NewHTTPKnowledgeSearcher(baseURL, serviceSecret string) *HTTPKnowledgeSearcher {
	return &HTTPKnowledgeSearcher{
		baseURL:       strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		serviceSecret: strings.TrimSpace(serviceSecret),
		client: &http.Client{
			Timeout: 2000 * time.Millisecond,
		},
	}
}

type knowledgeSearchHTTPRequest struct {
	TenantID            string   `json:"tenant_id"`
	Query               string   `json:"query"`
	ApprovedDocumentIDs []string `json:"approved_document_ids"`
	TopK                int      `json:"top_k"`
}

type knowledgeSearchHTTPResponse struct {
	Chunks []KnowledgeChunkHit `json:"chunks"`
}

func (s *HTTPKnowledgeSearcher) Search(ctx context.Context, req KnowledgeSearchRequest) ([]KnowledgeChunkHit, error) {
	if len(req.ApprovedDocIDs) == 0 {
		return []KnowledgeChunkHit{}, nil
	}

	callCtx, cancel := context.WithTimeout(ctx, 2000*time.Millisecond)
	defer cancel()

	approvedStrings := make([]string, len(req.ApprovedDocIDs))
	for i, id := range req.ApprovedDocIDs {
		approvedStrings[i] = id.String()
	}

	payload, err := json.Marshal(knowledgeSearchHTTPRequest{
		TenantID:            req.TenantID.String(),
		Query:               req.Query,
		ApprovedDocumentIDs: approvedStrings,
		TopK:                req.TopK,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal knowledge search request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(callCtx, http.MethodPost, s.baseURL+"/internal/v1/knowledge/search", bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("create knowledge search request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if s.serviceSecret != "" {
		httpReq.Header.Set("X-Internal-Service-Token", s.serviceSecret)
	}

	resp, err := s.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("execute knowledge search request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("python knowledge search returned status %d", resp.StatusCode)
	}

	var decoded knowledgeSearchHTTPResponse
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		return nil, fmt.Errorf("decode knowledge search response: %w", err)
	}
	if decoded.Chunks == nil {
		return []KnowledgeChunkHit{}, nil
	}
	return decoded.Chunks, nil
}

var _ KnowledgeSearcher = (*HTTPKnowledgeSearcher)(nil)

func ParseUUIDOrNil(raw string) uuid.UUID {
	parsed, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return uuid.Nil
	}
	return parsed
}
