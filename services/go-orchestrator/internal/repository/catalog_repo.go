package repository

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vietsales-ai/go-orchestrator/internal/db"
)

var (
	ErrNotFound               = errors.New("resource not found")
	ErrSelfParentCategory     = errors.New("category cannot be its own parent")
	ErrDuplicateSKU           = errors.New("duplicate active sku")
	ErrDuplicateWarehouseCode = errors.New("duplicate warehouse code")
	ErrInvalidPriceWindow     = errors.New("valid_to must be greater than or equal to valid_from")
	ErrInvalidReference       = errors.New("referenced resource does not exist")
)

type PageMeta struct {
	Page       int `json:"page"`
	PageSize   int `json:"page_size"`
	TotalItems int `json:"total_items"`
	TotalPages int `json:"total_pages"`
}

func BuildPageMeta(page, pageSize, total int) PageMeta {
	totalPages := 0
	if total > 0 && pageSize > 0 {
		totalPages = int(math.Ceil(float64(total) / float64(pageSize)))
	}
	return PageMeta{
		Page:       page,
		PageSize:   pageSize,
		TotalItems: total,
		TotalPages: totalPages,
	}
}

type Category struct {
	ID        uuid.UUID  `json:"id"`
	ParentID  *uuid.UUID `json:"parent_id"`
	Name      string     `json:"name"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

type CreateCategoryInput struct {
	ParentID *uuid.UUID `json:"parent_id"`
	Name     string     `json:"name"`
}

type UpdateCategoryInput struct {
	ParentIDSet bool
	ParentID    *uuid.UUID
	Name        *string
}

type Product struct {
	ID          uuid.UUID  `json:"id"`
	CategoryID  *uuid.UUID `json:"category_id"`
	Name        string     `json:"name"`
	Style       *string    `json:"style"`
	RoomType    *string    `json:"room_type"`
	Description *string    `json:"description"`
	Status      string     `json:"status"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

type ProductListItem struct {
	Product
	VariantCount int    `json:"variant_count"`
	MinPrice     *int64 `json:"min_price"`
	MaxPrice     *int64 `json:"max_price"`
	TotalStock   int    `json:"total_stock"`
}

type ProductImage struct {
	ID        uuid.UUID  `json:"id"`
	ProductID uuid.UUID  `json:"product_id"`
	VariantID *uuid.UUID `json:"variant_id"`
	URL       string     `json:"url"`
	SortOrder int        `json:"sort_order"`
}

type ProductPrice struct {
	ID        uuid.UUID  `json:"id"`
	VariantID uuid.UUID  `json:"variant_id"`
	Price     int64      `json:"price"`
	ValidFrom time.Time  `json:"valid_from"`
	ValidTo   *time.Time `json:"valid_to"`
}

type ProductVariant struct {
	ID          uuid.UUID      `json:"id"`
	ProductID   uuid.UUID      `json:"product_id"`
	SKU         string         `json:"sku"`
	Material    *string        `json:"material"`
	Color       *string        `json:"color"`
	WidthMM     *int           `json:"width_mm"`
	HeightMM    *int           `json:"height_mm"`
	DepthMM     *int           `json:"depth_mm"`
	ActivePrice *int64         `json:"active_price"`
	TotalStock  int            `json:"total_stock"`
	Prices      []ProductPrice `json:"prices,omitempty"`
	Images      []ProductImage `json:"images"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

type ProductDetail struct {
	Product
	Variants []ProductVariant `json:"variants"`
	Images   []ProductImage   `json:"images"`
}

type ProductListFilter struct {
	Query      string
	CategoryID *uuid.UUID
	RoomType   string
	Style      string
	Status     string
	Page       int
	PageSize   int
}

type CreateProductInput struct {
	CategoryID  *uuid.UUID `json:"category_id"`
	Name        string     `json:"name"`
	Style       *string    `json:"style"`
	RoomType    *string    `json:"room_type"`
	Description *string    `json:"description"`
	Status      string     `json:"status"`
}

type UpdateProductInput struct {
	CategoryIDSet bool
	CategoryID    *uuid.UUID
	Name          *string
	Style         *string
	RoomType      *string
	Description   *string
	Status        *string
}

type CreateVariantInput struct {
	SKU       string
	Material  *string
	Color     *string
	WidthMM   *int
	HeightMM  *int
	DepthMM   *int
	Price     int64
	ValidFrom *time.Time
	ValidTo   *time.Time
	ImageURLs []string
}

type UpdateVariantInput struct {
	SKU       *string
	Material  *string
	Color     *string
	WidthMM   *int
	HeightMM  *int
	DepthMM   *int
	Price     *int64
	ValidFrom *time.Time
	ValidTo   *time.Time
	ImageURLs *[]string
}

type Warehouse struct {
	ID        uuid.UUID `json:"id"`
	Code      string    `json:"code"`
	Name      string    `json:"name"`
	Address   *string   `json:"address"`
	IsActive  bool      `json:"is_active"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type CreateWarehouseInput struct {
	Code     string  `json:"code"`
	Name     string  `json:"name"`
	Address  *string `json:"address"`
	IsActive *bool   `json:"is_active"`
}

type UpdateWarehouseInput struct {
	Code     *string `json:"code"`
	Name     *string `json:"name"`
	Address  *string `json:"address"`
	IsActive *bool   `json:"is_active"`
}

type UpsertInventoryInput struct {
	VariantID   uuid.UUID `json:"variant_id"`
	WarehouseID uuid.UUID `json:"warehouse_id"`
	Quantity    int       `json:"quantity"`
}

type InventoryRecord struct {
	ID          uuid.UUID `json:"id"`
	VariantID   uuid.UUID `json:"variant_id"`
	WarehouseID uuid.UUID `json:"warehouse_id"`
	Quantity    int       `json:"quantity"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type CatalogRepository struct {
	pool *pgxpool.Pool
}

func NewCatalogRepository(pool *pgxpool.Pool) *CatalogRepository {
	return &CatalogRepository{pool: pool}
}

func (r *CatalogRepository) ListCategories(ctx context.Context, tenantID uuid.UUID, parentID *uuid.UUID, page, pageSize int) ([]Category, PageMeta, error) {
	items := make([]Category, 0)
	var total int

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		if parentID != nil {
			if err := tx.QueryRow(ctx, `
				SELECT count(*) FROM public.categories
				WHERE deleted_at IS NULL AND parent_id = $1
			`, *parentID).Scan(&total); err != nil {
				return err
			}
			rows, err := tx.Query(ctx, `
				SELECT id, parent_id, name, created_at, updated_at
				FROM public.categories
				WHERE deleted_at IS NULL AND parent_id = $1
				ORDER BY name ASC
				LIMIT $2 OFFSET $3
			`, *parentID, pageSize, (page-1)*pageSize)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var c Category
				if err := rows.Scan(&c.ID, &c.ParentID, &c.Name, &c.CreatedAt, &c.UpdatedAt); err != nil {
					return err
				}
				items = append(items, c)
			}
			return rows.Err()
		}

		if err := tx.QueryRow(ctx, `
			SELECT count(*) FROM public.categories WHERE deleted_at IS NULL
		`).Scan(&total); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			SELECT id, parent_id, name, created_at, updated_at
			FROM public.categories
			WHERE deleted_at IS NULL
			ORDER BY name ASC
			LIMIT $1 OFFSET $2
		`, pageSize, (page-1)*pageSize)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c Category
			if err := rows.Scan(&c.ID, &c.ParentID, &c.Name, &c.CreatedAt, &c.UpdatedAt); err != nil {
				return err
			}
			items = append(items, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, PageMeta{}, fmt.Errorf("list categories: %w", err)
	}
	return items, BuildPageMeta(page, pageSize, total), nil
}

func (r *CatalogRepository) GetCategory(ctx context.Context, tenantID, id uuid.UUID) (*Category, error) {
	var c Category
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT id, parent_id, name, created_at, updated_at
			FROM public.categories
			WHERE id = $1 AND deleted_at IS NULL
		`, id).Scan(&c.ID, &c.ParentID, &c.Name, &c.CreatedAt, &c.UpdatedAt)
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get category: %w", err)
	}
	return &c, nil
}

func (r *CatalogRepository) CreateCategory(ctx context.Context, tenantID, actorID uuid.UUID, reqID string, in CreateCategoryInput) (*Category, error) {
	var c Category
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		if in.ParentID != nil {
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.categories WHERE id = $1 AND deleted_at IS NULL)`, *in.ParentID).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return ErrInvalidReference
			}
		}

		if err := tx.QueryRow(ctx, `
			INSERT INTO public.categories (tenant_id, parent_id, name)
			VALUES ($1, $2, $3)
			RETURNING id, parent_id, name, created_at, updated_at
		`, tenantID, in.ParentID, strings.TrimSpace(in.Name)).Scan(&c.ID, &c.ParentID, &c.Name, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return err
		}

		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "category.create",
			ResourceType: "category",
			ResourceID:   &c.ID,
			Metadata:     map[string]any{"name": c.Name},
			RequestID:    reqID,
		})
	})
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (r *CatalogRepository) UpdateCategory(ctx context.Context, tenantID, actorID uuid.UUID, reqID string, id uuid.UUID, in UpdateCategoryInput) (*Category, error) {
	if in.ParentIDSet && in.ParentID != nil && *in.ParentID == id {
		return nil, ErrSelfParentCategory
	}

	var c Category
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var curParent *uuid.UUID
		var curName string
		if err := tx.QueryRow(ctx, `
			SELECT parent_id, name FROM public.categories
			WHERE id = $1 AND deleted_at IS NULL
			FOR UPDATE
		`, id).Scan(&curParent, &curName); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}

		nextParent := curParent
		if in.ParentIDSet {
			if in.ParentID != nil {
				var exists bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.categories WHERE id = $1 AND deleted_at IS NULL)`, *in.ParentID).Scan(&exists); err != nil {
					return err
				}
				if !exists {
					return ErrInvalidReference
				}
			}
			nextParent = in.ParentID
		}

		nextName := curName
		if in.Name != nil {
			nextName = strings.TrimSpace(*in.Name)
		}

		if err := tx.QueryRow(ctx, `
			UPDATE public.categories
			SET parent_id = $1, name = $2
			WHERE id = $3 AND deleted_at IS NULL
			RETURNING id, parent_id, name, created_at, updated_at
		`, nextParent, nextName, id).Scan(&c.ID, &c.ParentID, &c.Name, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return err
		}

		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "category.update",
			ResourceType: "category",
			ResourceID:   &c.ID,
			Metadata:     map[string]any{"name": c.Name},
			RequestID:    reqID,
		})
	})
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (r *CatalogRepository) DeleteCategory(ctx context.Context, tenantID, actorID uuid.UUID, reqID string, id uuid.UUID) error {
	return db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE public.categories
			SET deleted_at = now()
			WHERE id = $1 AND deleted_at IS NULL
		`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "category.delete",
			ResourceType: "category",
			ResourceID:   &id,
			RequestID:    reqID,
		})
	})
}

func (r *CatalogRepository) ListProducts(ctx context.Context, tenantID uuid.UUID, filter ProductListFilter) ([]ProductListItem, PageMeta, error) {
	items := make([]ProductListItem, 0)
	var total int

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		conditions := []string{"p.deleted_at IS NULL"}
		args := make([]any, 0, 8)
		argIdx := 1

		if q := strings.TrimSpace(filter.Query); q != "" {
			conditions = append(conditions, fmt.Sprintf(`(
				public.immutable_unaccent(lower(p.name)) LIKE '%%' || public.immutable_unaccent(lower($%d)) || '%%'
				OR similarity(public.immutable_unaccent(lower(p.name)), public.immutable_unaccent(lower($%d))) >= 0.25
				OR EXISTS (
					SELECT 1 FROM public.product_variants pv_q
					WHERE pv_q.product_id = p.id
					  AND pv_q.deleted_at IS NULL
					  AND lower(pv_q.sku) LIKE '%%' || lower($%d) || '%%'
				)
			)`, argIdx, argIdx, argIdx))
			args = append(args, q)
			argIdx++
		}
		if filter.CategoryID != nil {
			conditions = append(conditions, fmt.Sprintf("p.category_id = $%d", argIdx))
			args = append(args, *filter.CategoryID)
			argIdx++
		}
		if rt := strings.TrimSpace(filter.RoomType); rt != "" {
			conditions = append(conditions, fmt.Sprintf("p.room_type = $%d", argIdx))
			args = append(args, rt)
			argIdx++
		}
		if st := strings.TrimSpace(filter.Style); st != "" {
			conditions = append(conditions, fmt.Sprintf("p.style = $%d", argIdx))
			args = append(args, st)
			argIdx++
		}
		if status := strings.TrimSpace(filter.Status); status != "" {
			conditions = append(conditions, fmt.Sprintf("p.status = $%d", argIdx))
			args = append(args, status)
			argIdx++
		}

		whereClause := strings.Join(conditions, " AND ")
		countSQL := "SELECT count(*) FROM public.products p WHERE " + whereClause
		if err := tx.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
			return err
		}

		limitIdx := argIdx
		offsetIdx := argIdx + 1
		queryArgs := append(append([]any{}, args...), filter.PageSize, (filter.Page-1)*filter.PageSize)

		listSQL := fmt.Sprintf(`
			WITH filtered AS (
				SELECT p.id, p.category_id, p.name, p.style, p.room_type, p.description, p.status, p.created_at, p.updated_at
				FROM public.products p
				WHERE %s
				ORDER BY p.updated_at DESC, p.created_at DESC
				LIMIT $%d OFFSET $%d
			),
			variant_metrics AS (
				SELECT
					pv.product_id,
					count(pv.id)::INT AS variant_count,
					min(ap.price)::BIGINT AS min_price,
					max(ap.price)::BIGINT AS max_price,
					COALESCE(sum(inv.stock_qty), 0)::INT AS total_stock
				FROM public.product_variants pv
				INNER JOIN filtered f ON f.id = pv.product_id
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
					WHERE i.variant_id = pv.id
				) inv ON true
				WHERE pv.deleted_at IS NULL
				GROUP BY pv.product_id
			)
			SELECT
				f.id, f.category_id, f.name, f.style, f.room_type, f.description, f.status, f.created_at, f.updated_at,
				COALESCE(vm.variant_count, 0),
				vm.min_price,
				vm.max_price,
				COALESCE(vm.total_stock, 0)
			FROM filtered f
			LEFT JOIN variant_metrics vm ON vm.product_id = f.id
			ORDER BY f.updated_at DESC, f.created_at DESC
		`, whereClause, limitIdx, offsetIdx)

		rows, err := tx.Query(ctx, listSQL, queryArgs...)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var item ProductListItem
			if err := rows.Scan(
				&item.ID, &item.CategoryID, &item.Name, &item.Style, &item.RoomType,
				&item.Description, &item.Status, &item.CreatedAt, &item.UpdatedAt,
				&item.VariantCount, &item.MinPrice, &item.MaxPrice, &item.TotalStock,
			); err != nil {
				return err
			}
			items = append(items, item)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, PageMeta{}, fmt.Errorf("list products: %w", err)
	}
	return items, BuildPageMeta(filter.Page, filter.PageSize, total), nil
}

func (r *CatalogRepository) GetProductDetail(ctx context.Context, tenantID, id uuid.UUID) (*ProductDetail, error) {
	detail := &ProductDetail{
		Variants: make([]ProductVariant, 0),
		Images:   make([]ProductImage, 0),
	}

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
			SELECT id, category_id, name, style, room_type, description, status, created_at, updated_at
			FROM public.products
			WHERE id = $1 AND deleted_at IS NULL
		`, id).Scan(
			&detail.ID, &detail.CategoryID, &detail.Name, &detail.Style,
			&detail.RoomType, &detail.Description, &detail.Status, &detail.CreatedAt, &detail.UpdatedAt,
		); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}

		variants, err := loadProductVariants(ctx, tx, id)
		if err != nil {
			return err
		}
		detail.Variants = variants

		imgRows, err := tx.Query(ctx, `
			SELECT id, product_id, variant_id, url, sort_order
			FROM public.product_images
			WHERE product_id = $1
			ORDER BY sort_order ASC, created_at ASC
		`, id)
		if err != nil {
			return err
		}
		defer imgRows.Close()

		variantImages := map[uuid.UUID][]ProductImage{}
		for imgRows.Next() {
			var img ProductImage
			if err := imgRows.Scan(&img.ID, &img.ProductID, &img.VariantID, &img.URL, &img.SortOrder); err != nil {
				return err
			}
			if img.VariantID != nil {
				variantImages[*img.VariantID] = append(variantImages[*img.VariantID], img)
			} else {
				detail.Images = append(detail.Images, img)
			}
		}
		if err := imgRows.Err(); err != nil {
			return err
		}

		for i := range detail.Variants {
			if imgs, ok := variantImages[detail.Variants[i].ID]; ok {
				detail.Variants[i].Images = imgs
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return detail, nil
}

func (r *CatalogRepository) CreateProduct(ctx context.Context, tenantID, actorID uuid.UUID, reqID string, in CreateProductInput) (*Product, error) {
	status := in.Status
	if status == "" {
		status = "active"
	}

	var p Product
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		if in.CategoryID != nil {
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.categories WHERE id = $1 AND deleted_at IS NULL)`, *in.CategoryID).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return ErrInvalidReference
			}
		}

		if err := tx.QueryRow(ctx, `
			INSERT INTO public.products (tenant_id, category_id, name, style, room_type, description, status)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			RETURNING id, category_id, name, style, room_type, description, status, created_at, updated_at
		`, tenantID, in.CategoryID, strings.TrimSpace(in.Name), in.Style, in.RoomType, in.Description, status).Scan(
			&p.ID, &p.CategoryID, &p.Name, &p.Style, &p.RoomType, &p.Description, &p.Status, &p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			return err
		}

		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "product.create",
			ResourceType: "product",
			ResourceID:   &p.ID,
			Metadata:     map[string]any{"name": p.Name, "status": p.Status},
			RequestID:    reqID,
		})
	})
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (r *CatalogRepository) UpdateProduct(ctx context.Context, tenantID, actorID uuid.UUID, reqID string, id uuid.UUID, in UpdateProductInput) (*Product, error) {
	var p Product
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var cur Product
		if err := tx.QueryRow(ctx, `
			SELECT id, category_id, name, style, room_type, description, status, created_at, updated_at
			FROM public.products
			WHERE id = $1 AND deleted_at IS NULL
			FOR UPDATE
		`, id).Scan(
			&cur.ID, &cur.CategoryID, &cur.Name, &cur.Style, &cur.RoomType, &cur.Description, &cur.Status, &cur.CreatedAt, &cur.UpdatedAt,
		); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}

		if in.CategoryIDSet {
			if in.CategoryID != nil {
				var exists bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.categories WHERE id = $1 AND deleted_at IS NULL)`, *in.CategoryID).Scan(&exists); err != nil {
					return err
				}
				if !exists {
					return ErrInvalidReference
				}
			}
			cur.CategoryID = in.CategoryID
		}
		if in.Name != nil {
			cur.Name = strings.TrimSpace(*in.Name)
		}
		if in.Style != nil {
			cur.Style = in.Style
		}
		if in.RoomType != nil {
			cur.RoomType = in.RoomType
		}
		if in.Description != nil {
			cur.Description = in.Description
		}
		if in.Status != nil {
			cur.Status = *in.Status
		}

		if err := tx.QueryRow(ctx, `
			UPDATE public.products
			SET category_id = $1, name = $2, style = $3, room_type = $4, description = $5, status = $6
			WHERE id = $7 AND deleted_at IS NULL
			RETURNING id, category_id, name, style, room_type, description, status, created_at, updated_at
		`, cur.CategoryID, cur.Name, cur.Style, cur.RoomType, cur.Description, cur.Status, id).Scan(
			&p.ID, &p.CategoryID, &p.Name, &p.Style, &p.RoomType, &p.Description, &p.Status, &p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			return err
		}

		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "product.update",
			ResourceType: "product",
			ResourceID:   &p.ID,
			Metadata:     map[string]any{"name": p.Name, "status": p.Status},
			RequestID:    reqID,
		})
	})
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (r *CatalogRepository) DeleteProduct(ctx context.Context, tenantID, actorID uuid.UUID, reqID string, id uuid.UUID) error {
	return db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE public.products
			SET deleted_at = now()
			WHERE id = $1 AND deleted_at IS NULL
		`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if _, err := tx.Exec(ctx, `
			UPDATE public.product_variants
			SET deleted_at = now()
			WHERE product_id = $1 AND deleted_at IS NULL
		`, id); err != nil {
			return err
		}
		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "product.delete",
			ResourceType: "product",
			ResourceID:   &id,
			RequestID:    reqID,
		})
	})
}

func (r *CatalogRepository) ListVariants(ctx context.Context, tenantID, productID uuid.UUID) ([]ProductVariant, error) {
	var variants []ProductVariant
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.products WHERE id = $1 AND deleted_at IS NULL)`, productID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		var err error
		variants, err = loadProductVariants(ctx, tx, productID)
		if err != nil {
			return err
		}
		imgRows, err := tx.Query(ctx, `
			SELECT id, product_id, variant_id, url, sort_order
			FROM public.product_images
			WHERE product_id = $1 AND variant_id IS NOT NULL
			ORDER BY sort_order ASC, created_at ASC
		`, productID)
		if err != nil {
			return err
		}
		defer imgRows.Close()
		byVariant := map[uuid.UUID][]ProductImage{}
		for imgRows.Next() {
			var img ProductImage
			if err := imgRows.Scan(&img.ID, &img.ProductID, &img.VariantID, &img.URL, &img.SortOrder); err != nil {
				return err
			}
			byVariant[*img.VariantID] = append(byVariant[*img.VariantID], img)
		}
		if err := imgRows.Err(); err != nil {
			return err
		}
		for i := range variants {
			if imgs, ok := byVariant[variants[i].ID]; ok {
				variants[i].Images = imgs
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return variants, nil
}

func (r *CatalogRepository) GetVariant(ctx context.Context, tenantID, productID, variantID uuid.UUID) (*ProductVariant, error) {
	var v *ProductVariant
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var err error
		v, err = loadSingleVariant(ctx, tx, productID, variantID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return v, nil
}

func (r *CatalogRepository) CreateVariant(ctx context.Context, tenantID, actorID uuid.UUID, reqID string, productID uuid.UUID, in CreateVariantInput) (*ProductVariant, error) {
	validFrom := time.Now().UTC()
	if in.ValidFrom != nil {
		validFrom = in.ValidFrom.UTC()
	}
	if in.ValidTo != nil && in.ValidTo.UTC().Before(validFrom) {
		return nil, ErrInvalidPriceWindow
	}

	var result *ProductVariant
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.products WHERE id = $1 AND deleted_at IS NULL)`, productID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}

		var variantID uuid.UUID
		if err := tx.QueryRow(ctx, `
			INSERT INTO public.product_variants (tenant_id, product_id, sku, material, color, width_mm, height_mm, depth_mm)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			RETURNING id
		`, tenantID, productID, strings.TrimSpace(in.SKU), in.Material, in.Color, in.WidthMM, in.HeightMM, in.DepthMM).Scan(&variantID); err != nil {
			if isUniqueViolation(err) {
				return ErrDuplicateSKU
			}
			return err
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO public.product_prices (tenant_id, variant_id, price, valid_from, valid_to)
			VALUES ($1, $2, $3, $4, $5)
		`, tenantID, variantID, in.Price, validFrom, in.ValidTo); err != nil {
			return err
		}

		for idx, rawURL := range in.ImageURLs {
			cleanURL := strings.TrimSpace(rawURL)
			if cleanURL == "" {
				continue
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO public.product_images (tenant_id, product_id, variant_id, url, sort_order)
				VALUES ($1, $2, $3, $4, $5)
			`, tenantID, productID, variantID, cleanURL, idx); err != nil {
				return err
			}
		}

		if err := InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "variant.create",
			ResourceType: "product_variant",
			ResourceID:   &variantID,
			Metadata:     map[string]any{"product_id": productID.String(), "sku": strings.TrimSpace(in.SKU), "price": in.Price},
			RequestID:    reqID,
		}); err != nil {
			return err
		}

		var err error
		result, err = loadSingleVariant(ctx, tx, productID, variantID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (r *CatalogRepository) UpdateVariant(ctx context.Context, tenantID, actorID uuid.UUID, reqID string, productID, variantID uuid.UUID, in UpdateVariantInput) (*ProductVariant, error) {
	if in.Price != nil && in.ValidFrom != nil && in.ValidTo != nil && in.ValidTo.UTC().Before(in.ValidFrom.UTC()) {
		return nil, ErrInvalidPriceWindow
	}

	var result *ProductVariant
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var curSKU string
		var curMat, curCol *string
		var curW, curH, curD *int
		if err := tx.QueryRow(ctx, `
			SELECT sku, material, color, width_mm, height_mm, depth_mm
			FROM public.product_variants
			WHERE id = $1 AND product_id = $2 AND deleted_at IS NULL
			FOR UPDATE
		`, variantID, productID).Scan(&curSKU, &curMat, &curCol, &curW, &curH, &curD); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}

		if in.SKU != nil {
			curSKU = strings.TrimSpace(*in.SKU)
		}
		if in.Material != nil {
			curMat = in.Material
		}
		if in.Color != nil {
			curCol = in.Color
		}
		if in.WidthMM != nil {
			curW = in.WidthMM
		}
		if in.HeightMM != nil {
			curH = in.HeightMM
		}
		if in.DepthMM != nil {
			curD = in.DepthMM
		}

		if _, err := tx.Exec(ctx, `
			UPDATE public.product_variants
			SET sku = $1, material = $2, color = $3, width_mm = $4, height_mm = $5, depth_mm = $6
			WHERE id = $7 AND product_id = $8 AND deleted_at IS NULL
		`, curSKU, curMat, curCol, curW, curH, curD, variantID, productID); err != nil {
			if isUniqueViolation(err) {
				return ErrDuplicateSKU
			}
			return err
		}

		if in.Price != nil {
			validFrom := time.Now().UTC()
			if in.ValidFrom != nil {
				validFrom = in.ValidFrom.UTC()
			}
			if in.ValidTo != nil && in.ValidTo.UTC().Before(validFrom) {
				return ErrInvalidPriceWindow
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO public.product_prices (tenant_id, variant_id, price, valid_from, valid_to)
				VALUES ($1, $2, $3, $4, $5)
			`, tenantID, variantID, *in.Price, validFrom, in.ValidTo); err != nil {
				return err
			}
		}

		if in.ImageURLs != nil {
			if _, err := tx.Exec(ctx, `DELETE FROM public.product_images WHERE product_id = $1 AND variant_id = $2`, productID, variantID); err != nil {
				return err
			}
			for idx, rawURL := range *in.ImageURLs {
				cleanURL := strings.TrimSpace(rawURL)
				if cleanURL == "" {
					continue
				}
				if _, err := tx.Exec(ctx, `
					INSERT INTO public.product_images (tenant_id, product_id, variant_id, url, sort_order)
					VALUES ($1, $2, $3, $4, $5)
				`, tenantID, productID, variantID, cleanURL, idx); err != nil {
					return err
				}
			}
		}

		if err := InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "variant.update",
			ResourceType: "product_variant",
			ResourceID:   &variantID,
			Metadata:     map[string]any{"product_id": productID.String(), "sku": curSKU},
			RequestID:    reqID,
		}); err != nil {
			return err
		}

		var err error
		result, err = loadSingleVariant(ctx, tx, productID, variantID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (r *CatalogRepository) DeleteVariant(ctx context.Context, tenantID, actorID uuid.UUID, reqID string, productID, variantID uuid.UUID) error {
	return db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE public.product_variants
			SET deleted_at = now()
			WHERE id = $1 AND product_id = $2 AND deleted_at IS NULL
		`, variantID, productID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "variant.delete",
			ResourceType: "product_variant",
			ResourceID:   &variantID,
			Metadata:     map[string]any{"product_id": productID.String()},
			RequestID:    reqID,
		})
	})
}

func (r *CatalogRepository) ListWarehouses(ctx context.Context, tenantID uuid.UUID, isActive *bool, page, pageSize int) ([]Warehouse, PageMeta, error) {
	items := make([]Warehouse, 0)
	var total int

	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		if isActive != nil {
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM public.warehouses WHERE is_active = $1`, *isActive).Scan(&total); err != nil {
				return err
			}
			rows, err := tx.Query(ctx, `
				SELECT id, code, name, address, is_active, created_at, updated_at
				FROM public.warehouses
				WHERE is_active = $1
				ORDER BY code ASC
				LIMIT $2 OFFSET $3
			`, *isActive, pageSize, (page-1)*pageSize)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var w Warehouse
				if err := rows.Scan(&w.ID, &w.Code, &w.Name, &w.Address, &w.IsActive, &w.CreatedAt, &w.UpdatedAt); err != nil {
					return err
				}
				items = append(items, w)
			}
			return rows.Err()
		}

		if err := tx.QueryRow(ctx, `SELECT count(*) FROM public.warehouses`).Scan(&total); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			SELECT id, code, name, address, is_active, created_at, updated_at
			FROM public.warehouses
			ORDER BY code ASC
			LIMIT $1 OFFSET $2
		`, pageSize, (page-1)*pageSize)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var w Warehouse
			if err := rows.Scan(&w.ID, &w.Code, &w.Name, &w.Address, &w.IsActive, &w.CreatedAt, &w.UpdatedAt); err != nil {
				return err
			}
			items = append(items, w)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, PageMeta{}, fmt.Errorf("list warehouses: %w", err)
	}
	return items, BuildPageMeta(page, pageSize, total), nil
}

func (r *CatalogRepository) GetWarehouse(ctx context.Context, tenantID, id uuid.UUID) (*Warehouse, error) {
	var w Warehouse
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT id, code, name, address, is_active, created_at, updated_at
			FROM public.warehouses
			WHERE id = $1
		`, id).Scan(&w.ID, &w.Code, &w.Name, &w.Address, &w.IsActive, &w.CreatedAt, &w.UpdatedAt)
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get warehouse: %w", err)
	}
	return &w, nil
}

func (r *CatalogRepository) CreateWarehouse(ctx context.Context, tenantID, actorID uuid.UUID, reqID string, in CreateWarehouseInput) (*Warehouse, error) {
	active := true
	if in.IsActive != nil {
		active = *in.IsActive
	}
	var w Warehouse
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
			INSERT INTO public.warehouses (tenant_id, code, name, address, is_active)
			VALUES ($1, $2, $3, $4, $5)
			RETURNING id, code, name, address, is_active, created_at, updated_at
		`, tenantID, strings.TrimSpace(in.Code), strings.TrimSpace(in.Name), in.Address, active).Scan(
			&w.ID, &w.Code, &w.Name, &w.Address, &w.IsActive, &w.CreatedAt, &w.UpdatedAt,
		); err != nil {
			if isUniqueViolation(err) {
				return ErrDuplicateWarehouseCode
			}
			return err
		}

		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "warehouse.create",
			ResourceType: "warehouse",
			ResourceID:   &w.ID,
			Metadata:     map[string]any{"code": w.Code, "name": w.Name},
			RequestID:    reqID,
		})
	})
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func (r *CatalogRepository) UpdateWarehouse(ctx context.Context, tenantID, actorID uuid.UUID, reqID string, id uuid.UUID, in UpdateWarehouseInput) (*Warehouse, error) {
	var w Warehouse
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var cur Warehouse
		if err := tx.QueryRow(ctx, `
			SELECT id, code, name, address, is_active, created_at, updated_at
			FROM public.warehouses
			WHERE id = $1
			FOR UPDATE
		`, id).Scan(&cur.ID, &cur.Code, &cur.Name, &cur.Address, &cur.IsActive, &cur.CreatedAt, &cur.UpdatedAt); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}

		if in.Code != nil {
			cur.Code = strings.TrimSpace(*in.Code)
		}
		if in.Name != nil {
			cur.Name = strings.TrimSpace(*in.Name)
		}
		if in.Address != nil {
			cur.Address = in.Address
		}
		if in.IsActive != nil {
			cur.IsActive = *in.IsActive
		}

		if err := tx.QueryRow(ctx, `
			UPDATE public.warehouses
			SET code = $1, name = $2, address = $3, is_active = $4
			WHERE id = $5
			RETURNING id, code, name, address, is_active, created_at, updated_at
		`, cur.Code, cur.Name, cur.Address, cur.IsActive, id).Scan(
			&w.ID, &w.Code, &w.Name, &w.Address, &w.IsActive, &w.CreatedAt, &w.UpdatedAt,
		); err != nil {
			if isUniqueViolation(err) {
				return ErrDuplicateWarehouseCode
			}
			return err
		}

		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "warehouse.update",
			ResourceType: "warehouse",
			ResourceID:   &w.ID,
			Metadata:     map[string]any{"code": w.Code, "is_active": w.IsActive},
			RequestID:    reqID,
		})
	})
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func (r *CatalogRepository) DeleteWarehouse(ctx context.Context, tenantID, actorID uuid.UUID, reqID string, id uuid.UUID) error {
	return db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var code string
		if err := tx.QueryRow(ctx, `
			DELETE FROM public.warehouses
			WHERE id = $1
			RETURNING code
		`, id).Scan(&code); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "warehouse.delete",
			ResourceType: "warehouse",
			ResourceID:   &id,
			Metadata:     map[string]any{"code": code},
			RequestID:    reqID,
		})
	})
}

func (r *CatalogRepository) UpsertInventory(ctx context.Context, tenantID, actorID uuid.UUID, reqID string, in UpsertInventoryInput) (*InventoryRecord, error) {
	var rec InventoryRecord
	err := db.WithTenantTx(ctx, r.pool, tenantID, func(tx pgx.Tx) error {
		var variantExists, warehouseExists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.product_variants WHERE id = $1 AND deleted_at IS NULL)`, in.VariantID).Scan(&variantExists); err != nil {
			return err
		}
		if !variantExists {
			return ErrNotFound
		}
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.warehouses WHERE id = $1)`, in.WarehouseID).Scan(&warehouseExists); err != nil {
			return err
		}
		if !warehouseExists {
			return ErrNotFound
		}

		if err := tx.QueryRow(ctx, `
			INSERT INTO public.inventory (tenant_id, variant_id, warehouse_id, quantity)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (tenant_id, variant_id, warehouse_id)
			DO UPDATE SET quantity = EXCLUDED.quantity
			RETURNING id, variant_id, warehouse_id, quantity, created_at, updated_at
		`, tenantID, in.VariantID, in.WarehouseID, in.Quantity).Scan(
			&rec.ID, &rec.VariantID, &rec.WarehouseID, &rec.Quantity, &rec.CreatedAt, &rec.UpdatedAt,
		); err != nil {
			return err
		}

		return InsertAuditLog(ctx, tx, AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "inventory.upsert",
			ResourceType: "inventory",
			ResourceID:   &rec.ID,
			Metadata:     map[string]any{"variant_id": in.VariantID.String(), "warehouse_id": in.WarehouseID.String(), "quantity": in.Quantity},
			RequestID:    reqID,
		})
	})
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

func loadProductVariants(ctx context.Context, tx pgx.Tx, productID uuid.UUID) ([]ProductVariant, error) {
	rows, err := tx.Query(ctx, `
		SELECT
			pv.id, pv.product_id, pv.sku, pv.material, pv.color,
			pv.width_mm, pv.height_mm, pv.depth_mm,
			ap.price,
			COALESCE(inv.stock_qty, 0),
			pv.created_at, pv.updated_at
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
			WHERE i.variant_id = pv.id
		) inv ON true
		WHERE pv.product_id = $1 AND pv.deleted_at IS NULL
		ORDER BY pv.created_at ASC
	`, productID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	variants := make([]ProductVariant, 0)
	for rows.Next() {
		var v ProductVariant
		v.Images = make([]ProductImage, 0)
		if err := rows.Scan(
			&v.ID, &v.ProductID, &v.SKU, &v.Material, &v.Color,
			&v.WidthMM, &v.HeightMM, &v.DepthMM,
			&v.ActivePrice, &v.TotalStock, &v.CreatedAt, &v.UpdatedAt,
		); err != nil {
			return nil, err
		}
		variants = append(variants, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return variants, nil
}

func loadSingleVariant(ctx context.Context, tx pgx.Tx, productID, variantID uuid.UUID) (*ProductVariant, error) {
	v := &ProductVariant{
		Prices: make([]ProductPrice, 0),
		Images: make([]ProductImage, 0),
	}
	if err := tx.QueryRow(ctx, `
		SELECT
			pv.id, pv.product_id, pv.sku, pv.material, pv.color,
			pv.width_mm, pv.height_mm, pv.depth_mm,
			ap.price,
			COALESCE(inv.stock_qty, 0),
			pv.created_at, pv.updated_at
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
			WHERE i.variant_id = pv.id
		) inv ON true
		WHERE pv.id = $1 AND pv.product_id = $2 AND pv.deleted_at IS NULL
	`, variantID, productID).Scan(
		&v.ID, &v.ProductID, &v.SKU, &v.Material, &v.Color,
		&v.WidthMM, &v.HeightMM, &v.DepthMM,
		&v.ActivePrice, &v.TotalStock, &v.CreatedAt, &v.UpdatedAt,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}

	priceRows, err := tx.Query(ctx, `
		SELECT id, variant_id, price::BIGINT, valid_from, valid_to
		FROM public.product_prices
		WHERE variant_id = $1
		ORDER BY valid_from DESC, created_at DESC
	`, variantID)
	if err != nil {
		return nil, err
	}
	defer priceRows.Close()
	for priceRows.Next() {
		var pp ProductPrice
		if err := priceRows.Scan(&pp.ID, &pp.VariantID, &pp.Price, &pp.ValidFrom, &pp.ValidTo); err != nil {
			return nil, err
		}
		v.Prices = append(v.Prices, pp)
	}
	if err := priceRows.Err(); err != nil {
		return nil, err
	}

	imgRows, err := tx.Query(ctx, `
		SELECT id, product_id, variant_id, url, sort_order
		FROM public.product_images
		WHERE product_id = $1 AND variant_id = $2
		ORDER BY sort_order ASC, created_at ASC
	`, productID, variantID)
	if err != nil {
		return nil, err
	}
	defer imgRows.Close()
	for imgRows.Next() {
		var img ProductImage
		if err := imgRows.Scan(&img.ID, &img.ProductID, &img.VariantID, &img.URL, &img.SortOrder); err != nil {
			return nil, err
		}
		v.Images = append(v.Images, img)
	}
	if err := imgRows.Err(); err != nil {
		return nil, err
	}
	return v, nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
