package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vietsales-ai/go-orchestrator/internal/db"
)

var (
	ErrToolLimitExceeded = errors.New("maximum tool calls per agent run exceeded")
	ErrAgentRunCancelled = errors.New("agent run was cancelled due to conversation takeover or close")
)

type ToolCallRecord struct {
	ID             uuid.UUID       `json:"id"`
	AgentRunID     uuid.UUID       `json:"agent_run_id"`
	ToolName       string          `json:"tool_name"`
	Args           json.RawMessage `json:"args"`
	Result         json.RawMessage `json:"result"`
	Status         string          `json:"status"`
	LatencyMS      int             `json:"latency_ms"`
	IdempotencyKey *string         `json:"idempotency_key,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
}

type AgentRunRecord struct {
	ID             uuid.UUID `json:"id"`
	ConversationID uuid.UUID `json:"conversation_id"`
	Model          string    `json:"model"`
	PromptVersion  string    `json:"prompt_version"`
	InputTokens    int       `json:"input_tokens"`
	OutputTokens   int       `json:"output_tokens"`
	LatencyMS      int       `json:"latency_ms"`
	Status         string    `json:"status"`
}

type KnowledgeSearchRequest struct {
	TenantID       uuid.UUID
	Query          string
	Category       string
	ApprovedDocIDs []uuid.UUID
	TopK           int
}

type KnowledgeChunkHit struct {
	DocumentID uuid.UUID `json:"document_id"`
	Title      string    `json:"title"`
	Category   *string   `json:"category"`
	Version    int       `json:"version"`
	ChunkIndex int       `json:"chunk_index"`
	Score      float64   `json:"score"`
	Content    string    `json:"content"`
}

type KnowledgeSearcher interface {
	Search(ctx context.Context, req KnowledgeSearchRequest) ([]KnowledgeChunkHit, error)
}

type SearchProductsToolInput struct {
	Query       string `json:"query"`
	Category    string `json:"category"`
	RoomType    string `json:"room_type"`
	Style       string `json:"style"`
	Material    string `json:"material"`
	Color       string `json:"color"`
	WidthMMMin  *int   `json:"width_mm_min"`
	WidthMMMax  *int   `json:"width_mm_max"`
	HeightMMMin *int   `json:"height_mm_min"`
	HeightMMMax *int   `json:"height_mm_max"`
	DepthMMMin  *int   `json:"depth_mm_min"`
	DepthMMMax  *int   `json:"depth_mm_max"`
	BudgetMin   *int64 `json:"budget_min"`
	BudgetMax   *int64 `json:"budget_max"`
	Limit       int    `json:"limit"`
}

type SearchProductVariantHit struct {
	ProductID    uuid.UUID `json:"product_id"`
	VariantID    uuid.UUID `json:"variant_id"`
	SKU          string    `json:"sku"`
	ProductName  string    `json:"product_name"`
	CategoryName *string   `json:"category_name"`
	RoomType     *string   `json:"room_type"`
	Style        *string   `json:"style"`
	Material     *string   `json:"material"`
	Color        *string   `json:"color"`
	WidthMM      *int      `json:"width_mm"`
	HeightMM     *int      `json:"height_mm"`
	DepthMM      *int      `json:"depth_mm"`
	PriceVND     int64     `json:"price_vnd"`
	Currency     string    `json:"currency"`
	TotalStock   int       `json:"total_stock"`
	InStock      bool      `json:"in_stock"`
	ThumbnailURL *string   `json:"thumbnail_url"`
}

type SearchProductsToolOutput struct {
	TotalMatched int                       `json:"total_matched"`
	Variants     []SearchProductVariantHit `json:"variants"`
}

type GetProductDetailToolInput struct {
	ProductID *uuid.UUID `json:"product_id"`
	VariantID *uuid.UUID `json:"variant_id"`
	SKU       string     `json:"sku"`
}

type WarehouseStockDetail struct {
	WarehouseID uuid.UUID `json:"warehouse_id"`
	Code        string    `json:"code"`
	Name        string    `json:"name"`
	Quantity    int       `json:"quantity"`
}

type ToolProductVariantDetail struct {
	VariantID  uuid.UUID              `json:"variant_id"`
	SKU        string                 `json:"sku"`
	Material   *string                `json:"material"`
	Color      *string                `json:"color"`
	WidthMM    *int                   `json:"width_mm"`
	HeightMM   *int                   `json:"height_mm"`
	DepthMM    *int                   `json:"depth_mm"`
	PriceVND   int64                  `json:"price_vnd"`
	TotalStock int                    `json:"total_stock"`
	Warehouses []WarehouseStockDetail `json:"warehouses,omitempty"`
}

type GetProductDetailToolOutput struct {
	ProductID    uuid.UUID                  `json:"product_id"`
	Name         string                     `json:"name"`
	CategoryName *string                    `json:"category_name"`
	Style        *string                    `json:"style"`
	RoomType     *string                    `json:"room_type"`
	Description  *string                    `json:"description"`
	Status       string                     `json:"status"`
	Images       []string                   `json:"images"`
	Variants     []ToolProductVariantDetail `json:"variants"`
}

type GetProductPriceToolInput struct {
	VariantID  *uuid.UUID  `json:"variant_id"`
	VariantIDs []uuid.UUID `json:"variant_ids"`
}

type ToolPriceItem struct {
	VariantID uuid.UUID  `json:"variant_id"`
	ProductID uuid.UUID  `json:"product_id"`
	SKU       string     `json:"sku"`
	PriceVND  int64      `json:"price_vnd"`
	Currency  string     `json:"currency"`
	ValidFrom time.Time  `json:"valid_from"`
	ValidTo   *time.Time `json:"valid_to"`
}

type GetProductPriceToolOutput struct {
	Prices []ToolPriceItem `json:"prices"`
}

type CheckInventoryToolInput struct {
	VariantID     *uuid.UUID  `json:"variant_id"`
	VariantIDs    []uuid.UUID `json:"variant_ids"`
	WarehouseCode string      `json:"warehouse_code"`
}

type ToolInventoryItem struct {
	VariantID     uuid.UUID              `json:"variant_id"`
	SKU           string                 `json:"sku"`
	TotalQuantity int                    `json:"total_quantity"`
	InStock       bool                   `json:"in_stock"`
	Warehouses    []WarehouseStockDetail `json:"warehouses"`
}

type CheckInventoryToolOutput struct {
	Items []ToolInventoryItem `json:"items"`
}

type CreateLeadToolInput struct {
	IdempotencyKey string   `json:"idempotency_key"`
	CustomerName   *string  `json:"customer_name"`
	Phone          *string  `json:"phone"`
	Email          *string  `json:"email"`
	Interest       string   `json:"interest"`
	Budget         *int64   `json:"budget"`
	Timeline       *string  `json:"timeline"`
	Score          int      `json:"score"`
	ScoreReason    []string `json:"score_reason"`
}

type UpdateLeadToolInput struct {
	IdempotencyKey string    `json:"idempotency_key"`
	Interest       *string   `json:"interest"`
	Budget         *int64    `json:"budget"`
	Timeline       *string   `json:"timeline"`
	Status         *string   `json:"status"`
	Score          *int      `json:"score"`
	ScoreReason    *[]string `json:"score_reason"`
	Note           *string   `json:"note"`
}

type RequestHandoffToolInput struct {
	IdempotencyKey string `json:"idempotency_key"`
	Reason         string `json:"reason"`
	Summary        string `json:"summary"`
	Priority       string `json:"priority"`
}

type RequestHandoffToolResult struct {
	Status             string    `json:"status"`
	ConversationStatus string    `json:"conversation_status"`
	HandoffEventID     uuid.UUID `json:"handoff_event_id"`
	EstimatedWaitSec   int       `json:"estimated_wait_sec"`
	FromStatus         string    `json:"-"`
	NewVersion         int       `json:"-"`
}

type ToolGatewayRepository struct {
	pool *pgxpool.Pool
}

func NewToolGatewayRepository(pool *pgxpool.Pool) *ToolGatewayRepository {
	return &ToolGatewayRepository{pool: pool}
}

func (r *ToolGatewayRepository) CreateAgentRun(ctx context.Context, tenantID, conversationID uuid.UUID, model, promptVersion string) (*AgentRunRecord, error) {
	var rec AgentRunRecord
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			INSERT INTO public.agent_runs (tenant_id, conversation_id, model, prompt_version, status)
			VALUES ($1, $2, $3, $4, 'running')
			RETURNING id, conversation_id, model, prompt_version, input_tokens, output_tokens, latency_ms, status
		`, tenantID, conversationID, model, promptVersion).Scan(
			&rec.ID, &rec.ConversationID, &rec.Model, &rec.PromptVersion,
			&rec.InputTokens, &rec.OutputTokens, &rec.LatencyMS, &rec.Status,
		)
	})
	if err != nil {
		return nil, fmt.Errorf("create agent run: %w", err)
	}
	return &rec, nil
}

func (r *ToolGatewayRepository) UpdateAgentRunStatus(ctx context.Context, tenantID, agentRunID uuid.UUID, status string, inputTokens, outputTokens, latencyMS int) error {
	return db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			UPDATE public.agent_runs
			SET status = $1,
				input_tokens = CASE WHEN $2 > 0 THEN $2 ELSE input_tokens END,
				output_tokens = CASE WHEN $3 > 0 THEN $3 ELSE output_tokens END,
				latency_ms = CASE WHEN $4 > 0 THEN $4 ELSE latency_ms END
			WHERE id = $5
		`, status, inputTokens, outputTokens, latencyMS, agentRunID)
		return err
	})
}

func (r *ToolGatewayRepository) CheckRunActiveAndQuota(ctx context.Context, tenantID, agentRunID, conversationID uuid.UUID, maxCalls int) error {
	return db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var runStatus string
		if err := tx.QueryRow(ctx, `SELECT status FROM public.agent_runs WHERE id = $1`, agentRunID).Scan(&runStatus); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if runStatus == "cancelled" {
			return ErrAgentRunCancelled
		}

		var convStatus string
		if err := tx.QueryRow(ctx, `SELECT status FROM public.conversations WHERE id = $1`, conversationID).Scan(&convStatus); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if convStatus != "ai_active" {
			return ErrAgentRunCancelled
		}

		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM public.tool_calls WHERE agent_run_id = $1`, agentRunID).Scan(&count); err != nil {
			return err
		}
		if count >= maxCalls {
			return ErrToolLimitExceeded
		}
		return nil
	})
}

func (r *ToolGatewayRepository) LookupIdempotentToolCall(ctx context.Context, tenantID uuid.UUID, toolName, idempotencyKey string) (json.RawMessage, bool, error) {
	var rawResult []byte
	var found bool
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			SELECT result FROM public.tool_calls
			WHERE tool_name = $1 AND idempotency_key = $2 AND status = 'ok'
			LIMIT 1
		`, toolName, idempotencyKey).Scan(&rawResult)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return json.RawMessage(rawResult), found, nil
}

func (r *ToolGatewayRepository) RecordToolCall(
	ctx context.Context,
	tenantID, agentRunID uuid.UUID,
	toolName string,
	args any,
	result any,
	status string,
	latencyMS int,
	idempotencyKey *string,
) error {
	argsBytes, err := json.Marshal(args)
	if err != nil {
		argsBytes = []byte("{}")
	}
	resultBytes, err := json.Marshal(result)
	if err != nil {
		resultBytes = []byte("{}")
	}
	if latencyMS < 0 {
		latencyMS = 0
	}

	return db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO public.tool_calls (tenant_id, agent_run_id, tool_name, args, result, status, latency_ms, idempotency_key)
			VALUES ($1, $2, $3, $4::jsonb, $5::jsonb, $6, $7, $8)
		`, tenantID, agentRunID, toolName, string(argsBytes), string(resultBytes), status, latencyMS, idempotencyKey)
		return err
	})
}

func (r *ToolGatewayRepository) ListToolCallsByRun(ctx context.Context, tenantID, agentRunID uuid.UUID) ([]ToolCallRecord, error) {
	items := make([]ToolCallRecord, 0)
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, agent_run_id, tool_name, args, result, status, latency_ms, idempotency_key, created_at
			FROM public.tool_calls
			WHERE agent_run_id = $1
			ORDER BY created_at ASC, id ASC
		`, agentRunID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var rec ToolCallRecord
			var rawArgs, rawRes []byte
			if err := rows.Scan(
				&rec.ID, &rec.AgentRunID, &rec.ToolName, &rawArgs, &rawRes,
				&rec.Status, &rec.LatencyMS, &rec.IdempotencyKey, &rec.CreatedAt,
			); err != nil {
				return err
			}
			rec.Args = json.RawMessage(rawArgs)
			rec.Result = json.RawMessage(rawRes)
			items = append(items, rec)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("list tool calls by run: %w", err)
	}
	return items, nil
}

func (r *ToolGatewayRepository) SearchProducts(ctx context.Context, tenantID uuid.UUID, in SearchProductsToolInput) (*SearchProductsToolOutput, error) {
	limit := in.Limit
	if limit <= 0 || limit > 5 {
		limit = 5
	}

	out := &SearchProductsToolOutput{
		Variants: make([]SearchProductVariantHit, 0),
	}

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		conditions := []string{
			"p.deleted_at IS NULL",
			"p.status = 'active'",
			"pv.deleted_at IS NULL",
			"ap.price IS NOT NULL",
		}
		args := make([]any, 0, 14)
		argIdx := 1

		if q := strings.TrimSpace(in.Query); q != "" {
			conditions = append(conditions, fmt.Sprintf(`(
				public.immutable_unaccent(lower(p.name)) LIKE '%%' || public.immutable_unaccent(lower($%d)) || '%%'
				OR similarity(public.immutable_unaccent(lower(p.name)), public.immutable_unaccent(lower($%d))) >= 0.22
				OR lower(pv.sku) LIKE '%%' || lower($%d) || '%%'
				OR public.immutable_unaccent(lower(COALESCE(pv.material, ''))) LIKE '%%' || public.immutable_unaccent(lower($%d)) || '%%'
			)`, argIdx, argIdx, argIdx, argIdx))
			args = append(args, q)
			argIdx++
		}
		if cat := strings.TrimSpace(in.Category); cat != "" {
			conditions = append(conditions, fmt.Sprintf("public.immutable_unaccent(lower(COALESCE(c.name, ''))) LIKE '%%' || public.immutable_unaccent(lower($%d)) || '%%'", argIdx))
			args = append(args, cat)
			argIdx++
		}
		if rt := strings.TrimSpace(in.RoomType); rt != "" {
			conditions = append(conditions, fmt.Sprintf("lower(COALESCE(p.room_type, '')) = lower($%d)", argIdx))
			args = append(args, rt)
			argIdx++
		}
		if st := strings.TrimSpace(in.Style); st != "" {
			conditions = append(conditions, fmt.Sprintf("public.immutable_unaccent(lower(COALESCE(p.style, ''))) LIKE '%%' || public.immutable_unaccent(lower($%d)) || '%%'", argIdx))
			args = append(args, st)
			argIdx++
		}
		if mat := strings.TrimSpace(in.Material); mat != "" {
			conditions = append(conditions, fmt.Sprintf("public.immutable_unaccent(lower(COALESCE(pv.material, ''))) LIKE '%%' || public.immutable_unaccent(lower($%d)) || '%%'", argIdx))
			args = append(args, mat)
			argIdx++
		}
		if col := strings.TrimSpace(in.Color); col != "" {
			conditions = append(conditions, fmt.Sprintf("public.immutable_unaccent(lower(COALESCE(pv.color, ''))) LIKE '%%' || public.immutable_unaccent(lower($%d)) || '%%'", argIdx))
			args = append(args, col)
			argIdx++
		}
		if in.WidthMMMin != nil {
			conditions = append(conditions, fmt.Sprintf("pv.width_mm >= $%d", argIdx))
			args = append(args, *in.WidthMMMin)
			argIdx++
		}
		if in.WidthMMMax != nil {
			conditions = append(conditions, fmt.Sprintf("pv.width_mm <= $%d", argIdx))
			args = append(args, *in.WidthMMMax)
			argIdx++
		}
		if in.HeightMMMin != nil {
			conditions = append(conditions, fmt.Sprintf("pv.height_mm >= $%d", argIdx))
			args = append(args, *in.HeightMMMin)
			argIdx++
		}
		if in.HeightMMMax != nil {
			conditions = append(conditions, fmt.Sprintf("pv.height_mm <= $%d", argIdx))
			args = append(args, *in.HeightMMMax)
			argIdx++
		}
		if in.DepthMMMin != nil {
			conditions = append(conditions, fmt.Sprintf("pv.depth_mm >= $%d", argIdx))
			args = append(args, *in.DepthMMMin)
			argIdx++
		}
		if in.DepthMMMax != nil {
			conditions = append(conditions, fmt.Sprintf("pv.depth_mm <= $%d", argIdx))
			args = append(args, *in.DepthMMMax)
			argIdx++
		}
		if in.BudgetMin != nil {
			conditions = append(conditions, fmt.Sprintf("ap.price >= $%d", argIdx))
			args = append(args, *in.BudgetMin)
			argIdx++
		}
		if in.BudgetMax != nil {
			conditions = append(conditions, fmt.Sprintf("ap.price <= $%d", argIdx))
			args = append(args, *in.BudgetMax)
			argIdx++
		}

		whereClause := strings.Join(conditions, " AND ")
		baseFrom := `
			FROM public.product_variants pv
			INNER JOIN public.products p ON p.id = pv.product_id
			LEFT JOIN public.categories c ON c.id = p.category_id AND c.deleted_at IS NULL
			LEFT JOIN LATERAL (
				SELECT pp.price::BIGINT AS price
				FROM public.product_prices pp
				WHERE pp.variant_id = pv.id
				  AND pp.valid_from <= now()
				  AND (pp.valid_to IS NULL OR pp.valid_to >= now())
				ORDER BY pp.valid_from DESC, pp.created_at DESC
				LIMIT 1
			) ap ON true
			LEFT JOIN LATERAL (
				SELECT COALESCE(sum(i.quantity), 0)::INT AS stock_qty
				FROM public.inventory i
				INNER JOIN public.warehouses w ON w.id = i.warehouse_id AND w.is_active = true
				WHERE i.variant_id = pv.id
			) inv ON true
			LEFT JOIN LATERAL (
				SELECT img.url
				FROM public.product_images img
				WHERE img.product_id = p.id AND (img.variant_id = pv.id OR img.variant_id IS NULL)
				ORDER BY (img.variant_id IS NULL) ASC, img.sort_order ASC
				LIMIT 1
			) thumb ON true
			WHERE ` + whereClause

		if err := tx.QueryRow(ctx, "SELECT count(*) "+baseFrom, args...).Scan(&out.TotalMatched); err != nil {
			return err
		}

		queryArgs := append(append([]any{}, args...), limit)
		rows, err := tx.Query(ctx, fmt.Sprintf(`
			SELECT
				p.id, pv.id, pv.sku, p.name, c.name, p.room_type, p.style,
				pv.material, pv.color, pv.width_mm, pv.height_mm, pv.depth_mm,
				ap.price, COALESCE(inv.stock_qty, 0), thumb.url
			%s
			ORDER BY (COALESCE(inv.stock_qty, 0) > 0) DESC, ap.price ASC, pv.created_at ASC
			LIMIT $%d
		`, baseFrom, argIdx), queryArgs...)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var h SearchProductVariantHit
			h.Currency = "VND"
			if err := rows.Scan(
				&h.ProductID, &h.VariantID, &h.SKU, &h.ProductName, &h.CategoryName,
				&h.RoomType, &h.Style, &h.Material, &h.Color,
				&h.WidthMM, &h.HeightMM, &h.DepthMM,
				&h.PriceVND, &h.TotalStock, &h.ThumbnailURL,
			); err != nil {
				return err
			}
			h.InStock = h.TotalStock > 0
			out.Variants = append(out.Variants, h)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("tool search_products: %w", err)
	}
	return out, nil
}

func (r *ToolGatewayRepository) GetProductDetail(ctx context.Context, tenantID uuid.UUID, in GetProductDetailToolInput) (*GetProductDetailToolOutput, error) {
	out := &GetProductDetailToolOutput{
		Images:   make([]string, 0),
		Variants: make([]ToolProductVariantDetail, 0),
	}

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var productID uuid.UUID
		switch {
		case in.ProductID != nil && *in.ProductID != uuid.Nil:
			productID = *in.ProductID
		case in.VariantID != nil && *in.VariantID != uuid.Nil:
			if err := tx.QueryRow(ctx, `SELECT product_id FROM public.product_variants WHERE id = $1 AND deleted_at IS NULL`, *in.VariantID).Scan(&productID); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return ErrNotFound
				}
				return err
			}
		case strings.TrimSpace(in.SKU) != "":
			if err := tx.QueryRow(ctx, `SELECT product_id FROM public.product_variants WHERE sku = $1 AND deleted_at IS NULL`, strings.TrimSpace(in.SKU)).Scan(&productID); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return ErrNotFound
				}
				return err
			}
		default:
			return ErrNotFound
		}

		if err := tx.QueryRow(ctx, `
			SELECT p.id, p.name, c.name, p.style, p.room_type, p.description, p.status
			FROM public.products p
			LEFT JOIN public.categories c ON c.id = p.category_id AND c.deleted_at IS NULL
			WHERE p.id = $1 AND p.deleted_at IS NULL
		`, productID).Scan(&out.ProductID, &out.Name, &out.CategoryName, &out.Style, &out.RoomType, &out.Description, &out.Status); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}

		imgRows, err := tx.Query(ctx, `
			SELECT url FROM public.product_images
			WHERE product_id = $1
			ORDER BY sort_order ASC, created_at ASC
		`, productID)
		if err != nil {
			return err
		}
		for imgRows.Next() {
			var u string
			if err := imgRows.Scan(&u); err != nil {
				imgRows.Close()
				return err
			}
			out.Images = append(out.Images, u)
		}
		imgRows.Close()
		if err := imgRows.Err(); err != nil {
			return err
		}

		varRows, err := tx.Query(ctx, `
			SELECT
				pv.id, pv.sku, pv.material, pv.color, pv.width_mm, pv.height_mm, pv.depth_mm,
				COALESCE(ap.price, 0), COALESCE(inv.stock_qty, 0)
			FROM public.product_variants pv
			LEFT JOIN LATERAL (
				SELECT pp.price::BIGINT AS price
				FROM public.product_prices pp
				WHERE pp.variant_id = pv.id
				  AND pp.valid_from <= now()
				  AND (pp.valid_to IS NULL OR pp.valid_to >= now())
				ORDER BY pp.valid_from DESC, pp.created_at DESC
				LIMIT 1
			) ap ON true
			LEFT JOIN LATERAL (
				SELECT COALESCE(sum(i.quantity), 0)::INT AS stock_qty
				FROM public.inventory i
				INNER JOIN public.warehouses w ON w.id = i.warehouse_id AND w.is_active = true
				WHERE i.variant_id = pv.id
			) inv ON true
			WHERE pv.product_id = $1 AND pv.deleted_at IS NULL
			ORDER BY pv.created_at ASC
		`, productID)
		if err != nil {
			return err
		}
		for varRows.Next() {
			var v ToolProductVariantDetail
			if err := varRows.Scan(
				&v.VariantID, &v.SKU, &v.Material, &v.Color,
				&v.WidthMM, &v.HeightMM, &v.DepthMM,
				&v.PriceVND, &v.TotalStock,
			); err != nil {
				varRows.Close()
				return err
			}
			out.Variants = append(out.Variants, v)
		}
		varRows.Close()
		if err := varRows.Err(); err != nil {
			return err
		}

		for i := range out.Variants {
			whRows, err := tx.Query(ctx, `
				SELECT w.id, w.code, w.name, i.quantity
				FROM public.inventory i
				INNER JOIN public.warehouses w ON w.id = i.warehouse_id AND w.is_active = true
				WHERE i.variant_id = $1
				ORDER BY w.code ASC
			`, out.Variants[i].VariantID)
			if err != nil {
				return err
			}
			for whRows.Next() {
				var ws WarehouseStockDetail
				if err := whRows.Scan(&ws.WarehouseID, &ws.Code, &ws.Name, &ws.Quantity); err != nil {
					whRows.Close()
					return err
				}
				out.Variants[i].Warehouses = append(out.Variants[i].Warehouses, ws)
			}
			whRows.Close()
			if err := whRows.Err(); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *ToolGatewayRepository) GetProductPrice(ctx context.Context, tenantID uuid.UUID, variantIDs []uuid.UUID) (*GetProductPriceToolOutput, error) {
	idStrings := uuidSliceToStrings(variantIDs)
	out := &GetProductPriceToolOutput{Prices: make([]ToolPriceItem, 0)}
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT pv.id, pv.product_id, pv.sku, ap.price, ap.valid_from, ap.valid_to
			FROM public.product_variants pv
			INNER JOIN LATERAL (
				SELECT pp.price::BIGINT AS price, pp.valid_from, pp.valid_to
				FROM public.product_prices pp
				WHERE pp.variant_id = pv.id
				  AND pp.valid_from <= now()
				  AND (pp.valid_to IS NULL OR pp.valid_to >= now())
				ORDER BY pp.valid_from DESC, pp.created_at DESC
				LIMIT 1
			) ap ON true
			WHERE pv.id = ANY($1::uuid[]) AND pv.deleted_at IS NULL
			ORDER BY pv.sku ASC
		`, idStrings)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p ToolPriceItem
			p.Currency = "VND"
			if err := rows.Scan(&p.VariantID, &p.ProductID, &p.SKU, &p.PriceVND, &p.ValidFrom, &p.ValidTo); err != nil {
				return err
			}
			out.Prices = append(out.Prices, p)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("tool get_product_price: %w", err)
	}
	return out, nil
}

func (r *ToolGatewayRepository) CheckInventory(ctx context.Context, tenantID uuid.UUID, variantIDs []uuid.UUID, warehouseCode string) (*CheckInventoryToolOutput, error) {
	idStrings := uuidSliceToStrings(variantIDs)
	out := &CheckInventoryToolOutput{Items: make([]ToolInventoryItem, 0)}
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		varRows, err := tx.Query(ctx, `
			SELECT id, sku FROM public.product_variants
			WHERE id = ANY($1::uuid[]) AND deleted_at IS NULL
			ORDER BY sku ASC
		`, idStrings)
		if err != nil {
			return err
		}
		var baseItems []ToolInventoryItem
		for varRows.Next() {
			var item ToolInventoryItem
			item.Warehouses = make([]WarehouseStockDetail, 0)
			if err := varRows.Scan(&item.VariantID, &item.SKU); err != nil {
				varRows.Close()
				return err
			}
			baseItems = append(baseItems, item)
		}
		varRows.Close()
		if err := varRows.Err(); err != nil {
			return err
		}

		whFilter := strings.TrimSpace(warehouseCode)
		for i := range baseItems {
			var rows pgx.Rows
			if whFilter != "" {
				rows, err = tx.Query(ctx, `
					SELECT w.id, w.code, w.name, i.quantity
					FROM public.inventory i
					INNER JOIN public.warehouses w ON w.id = i.warehouse_id AND w.is_active = true
					WHERE i.variant_id = $1 AND w.code = $2
					ORDER BY w.code ASC
				`, baseItems[i].VariantID, whFilter)
			} else {
				rows, err = tx.Query(ctx, `
					SELECT w.id, w.code, w.name, i.quantity
					FROM public.inventory i
					INNER JOIN public.warehouses w ON w.id = i.warehouse_id AND w.is_active = true
					WHERE i.variant_id = $1
					ORDER BY w.code ASC
				`, baseItems[i].VariantID)
			}
			if err != nil {
				return err
			}
			totalQty := 0
			for rows.Next() {
				var ws WarehouseStockDetail
				if err := rows.Scan(&ws.WarehouseID, &ws.Code, &ws.Name, &ws.Quantity); err != nil {
					rows.Close()
					return err
				}
				totalQty += ws.Quantity
				baseItems[i].Warehouses = append(baseItems[i].Warehouses, ws)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			baseItems[i].TotalQuantity = totalQty
			baseItems[i].InStock = totalQty > 0
		}

		out.Items = baseItems
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("tool check_inventory: %w", err)
	}
	return out, nil
}

func (r *ToolGatewayRepository) CreateLeadFromTool(
	ctx context.Context,
	tenantID, conversationID uuid.UUID,
	reqID string,
	in CreateLeadToolInput,
) (map[string]any, string, error) {
	var result map[string]any
	toolStatus := "ok"

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var customerID *uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT customer_id FROM public.conversations WHERE id = $1`, conversationID).Scan(&customerID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}

		if customerID == nil {
			toolStatus = "rejected"
			result = map[string]any{
				"status":     "rejected",
				"error_code": "CONSENT_REQUIRED",
				"message":    "Customer has not granted personal data consent (customers.consent_at IS NULL). Prompt user to accept consent first.",
			}
			return nil
		}

		var consentAt *time.Time
		if err := tx.QueryRow(ctx, `SELECT consent_at FROM public.customers WHERE id = $1 AND deleted_at IS NULL`, *customerID).Scan(&consentAt); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				toolStatus = "rejected"
				result = map[string]any{
					"status":     "rejected",
					"error_code": "CONSENT_REQUIRED",
					"message":    "Customer record not found or consent missing.",
				}
				return nil
			}
			return err
		}
		if consentAt == nil {
			toolStatus = "rejected"
			result = map[string]any{
				"status":     "rejected",
				"error_code": "CONSENT_REQUIRED",
				"message":    "Customer has not granted personal data consent (customers.consent_at IS NULL). Prompt user to accept consent first.",
			}
			return nil
		}

		if in.CustomerName != nil || in.Phone != nil || in.Email != nil {
			if _, err := tx.Exec(ctx, `
				UPDATE public.customers
				SET name = COALESCE($1, name),
					phone = COALESCE($2, phone),
					email = COALESCE($3, email)
				WHERE id = $4 AND deleted_at IS NULL
			`, in.CustomerName, in.Phone, in.Email, *customerID); err != nil {
				return err
			}
		}

		reasons := in.ScoreReason
		if reasons == nil {
			reasons = []string{}
		}
		reasonsBytes, err := json.Marshal(reasons)
		if err != nil {
			return err
		}

		var leadID uuid.UUID
		var leadStatus string
		var score int
		var rawReasons []byte
		var createdAt time.Time

		err = tx.QueryRow(ctx, `
			INSERT INTO public.leads (
				tenant_id, customer_id, conversation_id, status, interest, budget,
				timeline, score, score_reason, idempotency_key
			)
			VALUES ($1, $2, $3, 'new', $4, $5, $6, $7, $8::jsonb, $9)
			ON CONFLICT (tenant_id, idempotency_key) DO NOTHING
			RETURNING id, status, score, score_reason, created_at
		`, tenantID, *customerID, conversationID, strings.TrimSpace(in.Interest), in.Budget, in.Timeline, in.Score, string(reasonsBytes), strings.TrimSpace(in.IdempotencyKey)).Scan(
			&leadID, &leadStatus, &score, &rawReasons, &createdAt,
		)
		respStatus := "created"
		if errors.Is(err, pgx.ErrNoRows) {
			respStatus = "idempotent_replay"
			if err := tx.QueryRow(ctx, `
				SELECT id, status, score, score_reason, created_at
				FROM public.leads
				WHERE idempotency_key = $1
			`, strings.TrimSpace(in.IdempotencyKey)).Scan(&leadID, &leadStatus, &score, &rawReasons, &createdAt); err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else {
			if err := InsertAuditLog(ctx, tx, AuditLogEntry{
				TenantID:     tenantID,
				ActorID:      nil,
				Action:       "tool.create_lead",
				ResourceType: "lead",
				ResourceID:   &leadID,
				Metadata:     map[string]any{"conversation_id": conversationID.String(), "score": score},
				RequestID:    reqID,
			}); err != nil {
				return err
			}
		}

		result = map[string]any{
			"status":       respStatus,
			"lead_id":      leadID,
			"customer_id":  *customerID,
			"lead_status":  leadStatus,
			"score":        score,
			"score_reason": decodeScoreReason(rawReasons),
			"created_at":   createdAt.UTC().Format(time.RFC3339),
		}
		return nil
	})
	if err != nil {
		return nil, "error", err
	}
	return result, toolStatus, nil
}

func (r *ToolGatewayRepository) UpdateLeadFromTool(
	ctx context.Context,
	tenantID, conversationID uuid.UUID,
	reqID string,
	in UpdateLeadToolInput,
) (map[string]any, error) {
	var result map[string]any

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var lead Lead
		var curRawReason []byte
		if err := tx.QueryRow(ctx, `
			SELECT id, customer_id, conversation_id, status, interest, budget::BIGINT, timeline, score, score_reason, assignee_id, idempotency_key, created_at, updated_at
			FROM public.leads
			WHERE conversation_id = $1 AND deleted_at IS NULL
			ORDER BY created_at DESC
			LIMIT 1
			FOR UPDATE
		`, conversationID).Scan(
			&lead.ID, &lead.CustomerID, &lead.ConversationID, &lead.Status, &lead.Interest,
			&lead.Budget, &lead.Timeline, &lead.Score, &curRawReason, &lead.AssigneeID,
			&lead.IdempotencyKey, &lead.CreatedAt, &lead.UpdatedAt,
		); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}

		lead.ScoreReason = decodeScoreReason(curRawReason)
		if in.Interest != nil {
			lead.Interest = in.Interest
		}
		if in.Budget != nil {
			lead.Budget = in.Budget
		}
		if in.Timeline != nil {
			lead.Timeline = in.Timeline
		}
		if in.Status != nil {
			lead.Status = *in.Status
		}
		if in.Score != nil {
			lead.Score = *in.Score
		}
		if in.ScoreReason != nil {
			lead.ScoreReason = *in.ScoreReason
		}

		reasonBytes, err := json.Marshal(lead.ScoreReason)
		if err != nil {
			return err
		}

		var updatedAt time.Time
		if err := tx.QueryRow(ctx, `
			UPDATE public.leads
			SET interest = $1, budget = $2, timeline = $3, status = $4, score = $5, score_reason = $6::jsonb
			WHERE id = $7 AND conversation_id = $8 AND deleted_at IS NULL
			RETURNING updated_at
		`, lead.Interest, lead.Budget, lead.Timeline, lead.Status, lead.Score, string(reasonBytes), lead.ID, conversationID).Scan(&updatedAt); err != nil {
			return err
		}

		if in.Note != nil && strings.TrimSpace(*in.Note) != "" {
			if _, err := tx.Exec(ctx, `
				INSERT INTO public.sales_activities (tenant_id, lead_id, actor_id, activity_type, content)
				VALUES ($1, $2, NULL, 'note', $3)
			`, tenantID, lead.ID, strings.TrimSpace(*in.Note)); err != nil {
				return err
			}
		}

		if err := InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      nil,
			Action:       "tool.update_lead",
			ResourceType: "lead",
			ResourceID:   &lead.ID,
			Metadata:     map[string]any{"conversation_id": conversationID.String(), "status": lead.Status, "score": lead.Score},
			RequestID:    reqID,
		}); err != nil {
			return err
		}

		result = map[string]any{
			"status":       "updated",
			"lead_id":      lead.ID,
			"lead_status":  lead.Status,
			"interest":     lead.Interest,
			"budget":       lead.Budget,
			"timeline":     lead.Timeline,
			"score":        lead.Score,
			"score_reason": lead.ScoreReason,
			"updated_at":   updatedAt.UTC().Format(time.RFC3339),
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (r *ToolGatewayRepository) RequestHandoffFromTool(
	ctx context.Context,
	tenantID, conversationID uuid.UUID,
	reqID string,
	triggeredBy, reason, summary string,
) (*RequestHandoffToolResult, error) {
	var out RequestHandoffToolResult

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var fromStatus string
		var newVersion int
		if err := tx.QueryRow(ctx, `
			WITH prev AS (
				SELECT status FROM public.conversations WHERE id = $1
			),
			updated AS (
				UPDATE public.conversations
				SET status = 'waiting_human',
					version = version + 1
				WHERE id = $1 AND status <> 'closed'
				RETURNING version
			)
			SELECT prev.status, updated.version
			FROM prev CROSS JOIN updated
		`, conversationID).Scan(&fromStatus, &newVersion); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}

		eventReason := reason
		if strings.TrimSpace(summary) != "" {
			eventReason = reason + ": " + strings.TrimSpace(summary)
		}

		var eventID uuid.UUID
		if err := tx.QueryRow(ctx, `
			INSERT INTO public.handoff_events (tenant_id, conversation_id, from_status, to_status, reason, triggered_by)
			VALUES ($1, $2, $3, 'waiting_human', $4, $5)
			RETURNING id
		`, tenantID, conversationID, fromStatus, eventReason, triggeredBy).Scan(&eventID); err != nil {
			return err
		}

		waitSec := 300
		_ = tx.QueryRow(ctx, `SELECT handoff_timeout_sec FROM public.tenant_settings LIMIT 1`).Scan(&waitSec)

		if err := InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      nil,
			Action:       "conversation.request_handoff",
			ResourceType: "conversation",
			ResourceID:   &conversationID,
			Metadata:     map[string]any{"from_status": fromStatus, "reason": reason, "version": newVersion},
			RequestID:    reqID,
		}); err != nil {
			return err
		}

		out = RequestHandoffToolResult{
			Status:             "queued",
			ConversationStatus: "waiting_human",
			HandoffEventID:     eventID,
			EstimatedWaitSec:   waitSec,
			FromStatus:         fromStatus,
			NewVersion:         newVersion,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (r *ToolGatewayRepository) SaveAIMessageIfActive(
	ctx context.Context,
	tenantID, conversationID, agentRunID uuid.UUID,
	content string,
	metadata map[string]any,
	finalRunStatus string,
	inputTokens, outputTokens, latencyMS int,
) (*Message, bool, error) {
	if metadata == nil {
		metadata = map[string]any{}
	}
	metaBytes, err := json.Marshal(metadata)
	if err != nil {
		return nil, false, err
	}

	var msg Message
	saved := false

	err = db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var convStatus string
		if err := tx.QueryRow(ctx, `
			SELECT status FROM public.conversations WHERE id = $1 FOR UPDATE
		`, conversationID).Scan(&convStatus); err != nil {
			return err
		}
		if convStatus != "ai_active" {
			_, err := tx.Exec(ctx, `
				UPDATE public.agent_runs
				SET status = 'cancelled', input_tokens = $1, output_tokens = $2, latency_ms = $3
				WHERE id = $4
			`, inputTokens, outputTokens, latencyMS, agentRunID)
			return err
		}

		var rawMeta []byte
		if err := tx.QueryRow(ctx, `
			INSERT INTO public.messages (tenant_id, conversation_id, sender_type, sender_id, content, metadata, client_msg_id)
			VALUES ($1, $2, 'ai', NULL, $3, $4::jsonb, NULL)
			RETURNING id, conversation_id, sender_type, sender_id, content, metadata, client_msg_id, created_at, updated_at
		`, tenantID, conversationID, content, string(metaBytes)).Scan(
			&msg.ID, &msg.ConversationID, &msg.SenderType, &msg.SenderID,
			&msg.Content, &rawMeta, &msg.ClientMsgID, &msg.CreatedAt, &msg.UpdatedAt,
		); err != nil {
			return err
		}
		msg.Metadata = metadata
		saved = true

		if _, err := tx.Exec(ctx, `UPDATE public.conversations SET updated_at = now() WHERE id = $1`, conversationID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			UPDATE public.agent_runs
			SET status = $1, input_tokens = $2, output_tokens = $3, latency_ms = $4
			WHERE id = $5
		`, finalRunStatus, inputTokens, outputTokens, latencyMS, agentRunID)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return &msg, saved, nil
}

func uuidSliceToStrings(ids []uuid.UUID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return out
}
