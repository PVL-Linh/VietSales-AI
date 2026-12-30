package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vietsales-ai/go-orchestrator/internal/db"
)

var ErrInvalidDocumentState = errors.New("knowledge document is not in a valid state for this transition")

type KnowledgeDocument struct {
	ID         uuid.UUID  `json:"id"`
	Title      string     `json:"title"`
	Category   *string    `json:"category"`
	FileKey    string     `json:"file_key"`
	FileSHA256 string     `json:"file_sha256"`
	Version    int        `json:"version"`
	Status     string     `json:"status"`
	ChunkCount int        `json:"chunk_count"`
	ApprovedBy *uuid.UUID `json:"approved_by"`
	ApprovedAt *time.Time `json:"approved_at"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

type KnowledgeListFilter struct {
	Category string
	Status   string
	Query    string
	Page     int
	PageSize int
}

type CreateKnowledgeDocInput struct {
	ID         uuid.UUID
	Title      string
	Category   *string
	FileKey    string
	FileSHA256 string
	Version    int
	Status     string
}

type ApprovedDocMeta struct {
	ID       uuid.UUID
	Title    string
	Category *string
	Version  int
}

type KnowledgeRepository struct {
	pool *pgxpool.Pool
}

func NewKnowledgeRepository(pool *pgxpool.Pool) *KnowledgeRepository {
	return &KnowledgeRepository{pool: pool}
}

func (r *KnowledgeRepository) ListDocuments(ctx context.Context, tenantID uuid.UUID, filter KnowledgeListFilter) ([]KnowledgeDocument, PageMeta, error) {
	items := make([]KnowledgeDocument, 0)
	var total int

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		conditions := []string{"deleted_at IS NULL"}
		args := make([]any, 0, 5)
		argIdx := 1

		if cat := strings.TrimSpace(filter.Category); cat != "" {
			conditions = append(conditions, fmt.Sprintf("category = $%d", argIdx))
			args = append(args, cat)
			argIdx++
		}
		if st := strings.TrimSpace(filter.Status); st != "" {
			conditions = append(conditions, fmt.Sprintf("status = $%d", argIdx))
			args = append(args, st)
			argIdx++
		}
		if q := strings.TrimSpace(filter.Query); q != "" {
			conditions = append(conditions, fmt.Sprintf("public.immutable_unaccent(lower(title)) LIKE '%%' || public.immutable_unaccent(lower($%d)) || '%%'", argIdx))
			args = append(args, q)
			argIdx++
		}

		whereClause := strings.Join(conditions, " AND ")
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM public.knowledge_documents WHERE "+whereClause, args...).Scan(&total); err != nil {
			return err
		}

		limitIdx := argIdx
		offsetIdx := argIdx + 1
		queryArgs := append(append([]any{}, args...), filter.PageSize, (filter.Page-1)*filter.PageSize)

		rows, err := tx.Query(ctx, fmt.Sprintf(`
			SELECT id, title, category, file_key, file_sha256, version, status, chunk_count, approved_by, approved_at, created_at, updated_at
			FROM public.knowledge_documents
			WHERE %s
			ORDER BY updated_at DESC, created_at DESC
			LIMIT $%d OFFSET $%d
		`, whereClause, limitIdx, offsetIdx), queryArgs...)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var doc KnowledgeDocument
			if err := rows.Scan(
				&doc.ID, &doc.Title, &doc.Category, &doc.FileKey, &doc.FileSHA256,
				&doc.Version, &doc.Status, &doc.ChunkCount, &doc.ApprovedBy, &doc.ApprovedAt,
				&doc.CreatedAt, &doc.UpdatedAt,
			); err != nil {
				return err
			}
			items = append(items, doc)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, PageMeta{}, fmt.Errorf("list knowledge documents: %w", err)
	}
	return items, BuildPageMeta(filter.Page, filter.PageSize, total), nil
}

func (r *KnowledgeRepository) GetDocument(ctx context.Context, tenantID, id uuid.UUID) (*KnowledgeDocument, error) {
	var doc KnowledgeDocument
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT id, title, category, file_key, file_sha256, version, status, chunk_count, approved_by, approved_at, created_at, updated_at
			FROM public.knowledge_documents
			WHERE id = $1 AND deleted_at IS NULL
		`, id).Scan(
			&doc.ID, &doc.Title, &doc.Category, &doc.FileKey, &doc.FileSHA256,
			&doc.Version, &doc.Status, &doc.ChunkCount, &doc.ApprovedBy, &doc.ApprovedAt,
			&doc.CreatedAt, &doc.UpdatedAt,
		)
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get knowledge document: %w", err)
	}
	return &doc, nil
}

func (r *KnowledgeRepository) CreateDocument(ctx context.Context, tenantID, actorID uuid.UUID, reqID string, in CreateKnowledgeDocInput) (*KnowledgeDocument, error) {
	var doc KnowledgeDocument
	version := in.Version
	if version < 1 {
		version = 1
	}
	status := in.Status
	if status == "" {
		status = "indexing"
	}

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
			INSERT INTO public.knowledge_documents (id, tenant_id, title, category, file_key, file_sha256, version, status, chunk_count)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 0)
			RETURNING id, title, category, file_key, file_sha256, version, status, chunk_count, approved_by, approved_at, created_at, updated_at
		`, in.ID, tenantID, strings.TrimSpace(in.Title), in.Category, in.FileKey, in.FileSHA256, version, status).Scan(
			&doc.ID, &doc.Title, &doc.Category, &doc.FileKey, &doc.FileSHA256,
			&doc.Version, &doc.Status, &doc.ChunkCount, &doc.ApprovedBy, &doc.ApprovedAt,
			&doc.CreatedAt, &doc.UpdatedAt,
		); err != nil {
			return err
		}

		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "knowledge.upload",
			ResourceType: "knowledge_document",
			ResourceID:   &doc.ID,
			Metadata:     map[string]any{"title": doc.Title, "file_key": doc.FileKey, "version": doc.Version},
			RequestID:    reqID,
		})
	})
	if err != nil {
		return nil, err
	}
	return &doc, nil
}

func (r *KnowledgeRepository) ApproveDocument(ctx context.Context, tenantID, docID, actorID uuid.UUID, reqID string) (*KnowledgeDocument, error) {
	var doc KnowledgeDocument
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			UPDATE public.knowledge_documents
			SET status = 'approved',
				approved_by = $1,
				approved_at = now()
			WHERE id = $2 AND deleted_at IS NULL AND status = 'pending_review'
			RETURNING id, title, category, file_key, file_sha256, version, status, chunk_count, approved_by, approved_at, created_at, updated_at
		`, actorID, docID).Scan(
			&doc.ID, &doc.Title, &doc.Category, &doc.FileKey, &doc.FileSHA256,
			&doc.Version, &doc.Status, &doc.ChunkCount, &doc.ApprovedBy, &doc.ApprovedAt,
			&doc.CreatedAt, &doc.UpdatedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.knowledge_documents WHERE id = $1 AND deleted_at IS NULL)`, docID).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return ErrNotFound
			}
			return ErrInvalidDocumentState
		}
		if err != nil {
			return err
		}

		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "knowledge.approve",
			ResourceType: "knowledge_document",
			ResourceID:   &doc.ID,
			Metadata:     map[string]any{"title": doc.Title, "version": doc.Version},
			RequestID:    reqID,
		})
	})
	if err != nil {
		return nil, err
	}
	return &doc, nil
}

func (r *KnowledgeRepository) DeleteDocument(ctx context.Context, tenantID, docID, actorID uuid.UUID, reqID string) (*KnowledgeDocument, error) {
	var doc KnowledgeDocument
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			UPDATE public.knowledge_documents
			SET deleted_at = now(),
				status = 'archived'
			WHERE id = $1 AND deleted_at IS NULL
			RETURNING id, title, category, file_key, file_sha256, version, status, chunk_count, approved_by, approved_at, created_at, updated_at
		`, docID).Scan(
			&doc.ID, &doc.Title, &doc.Category, &doc.FileKey, &doc.FileSHA256,
			&doc.Version, &doc.Status, &doc.ChunkCount, &doc.ApprovedBy, &doc.ApprovedAt,
			&doc.CreatedAt, &doc.UpdatedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}

		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "knowledge.delete",
			ResourceType: "knowledge_document",
			ResourceID:   &doc.ID,
			Metadata:     map[string]any{"title": doc.Title, "version": doc.Version},
			RequestID:    reqID,
		})
	})
	if err != nil {
		return nil, err
	}
	return &doc, nil
}

func (r *KnowledgeRepository) ListApprovedDocuments(ctx context.Context, tenantID uuid.UUID, category string) (map[uuid.UUID]ApprovedDocMeta, error) {
	approved := make(map[uuid.UUID]ApprovedDocMeta)
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var rows pgx.Rows
		var err error
		if cat := strings.TrimSpace(category); cat != "" {
			rows, err = tx.Query(ctx, `
				SELECT id, title, category, version
				FROM public.knowledge_documents
				WHERE status = 'approved' AND deleted_at IS NULL AND category = $1
			`, cat)
		} else {
			rows, err = tx.Query(ctx, `
				SELECT id, title, category, version
				FROM public.knowledge_documents
				WHERE status = 'approved' AND deleted_at IS NULL
			`)
		}
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m ApprovedDocMeta
			if err := rows.Scan(&m.ID, &m.Title, &m.Category, &m.Version); err != nil {
				return err
			}
			approved[m.ID] = m
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("list approved knowledge documents: %w", err)
	}
	return approved, nil
}

type UpdateIngestionStatusInput struct {
	Status       string
	ChunkCount   int
	PreviewKey   *string
	ErrorMessage *string
}

func (r *KnowledgeRepository) UpdateIngestionStatus(ctx context.Context, tenantID, docID uuid.UUID, reqID string, in UpdateIngestionStatusInput) (*KnowledgeDocument, error) {
	var doc KnowledgeDocument
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			UPDATE public.knowledge_documents
			SET status = $1,
				chunk_count = $2
			WHERE id = $3 AND deleted_at IS NULL
			RETURNING id, title, category, file_key, file_sha256, version, status, chunk_count, approved_by, approved_at, created_at, updated_at
		`, in.Status, in.ChunkCount, docID).Scan(
			&doc.ID, &doc.Title, &doc.Category, &doc.FileKey, &doc.FileSHA256,
			&doc.Version, &doc.Status, &doc.ChunkCount, &doc.ApprovedBy, &doc.ApprovedAt,
			&doc.CreatedAt, &doc.UpdatedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}

		meta := map[string]any{
			"status":      doc.Status,
			"chunk_count": doc.ChunkCount,
		}
		if in.PreviewKey != nil {
			meta["preview_key"] = *in.PreviewKey
		}
		if in.ErrorMessage != nil {
			meta["error_message"] = *in.ErrorMessage
		}

		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      nil,
			Action:       "knowledge.ingestion_status",
			ResourceType: "knowledge_document",
			ResourceID:   &doc.ID,
			Metadata:     meta,
			RequestID:    reqID,
		})
	})
	if err != nil {
		return nil, err
	}
	return &doc, nil
}
