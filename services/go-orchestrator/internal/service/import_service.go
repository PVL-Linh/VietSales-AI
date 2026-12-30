package service

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/xuri/excelize/v2"

	"github.com/vietsales-ai/go-orchestrator/internal/db"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
)

var (
	ErrUnsupportedFileType = errors.New("unsupported file type; only .xlsx and .csv are allowed")
	ErrInvalidImportMode   = errors.New("invalid import mode; expected validate or commit")
	ErrEmptyImportFile     = errors.New("import file contains no header or data rows")
	ErrMissingColumns      = errors.New("import file missing required columns: sku, product_name, price")
)

type ImportRowError struct {
	Row     int    `json:"row"`
	SKU     string `json:"sku"`
	Message string `json:"message"`
}

type ImportJob struct {
	ID          uuid.UUID        `json:"id"`
	CreatedBy   *uuid.UUID       `json:"created_by"`
	FileName    string           `json:"file_name"`
	Mode        string           `json:"mode,omitempty"`
	Status      string           `json:"status"`
	TotalRows   int              `json:"total_rows"`
	ValidRows   int              `json:"valid_rows"`
	ErrorRows   int              `json:"error_rows"`
	ErrorReport []ImportRowError `json:"error_report"`
	CreatedAt   time.Time        `json:"created_at"`
	UpdatedAt   time.Time        `json:"updated_at"`
}

type parsedImportRow struct {
	RowNum        int
	SKU           string
	ProductName   string
	CategoryName  string
	Style         *string
	RoomType      *string
	Description   *string
	Material      *string
	Color         *string
	WidthMM       *int
	HeightMM      *int
	DepthMM       *int
	Price         int64
	ValidFrom     time.Time
	ValidTo       *time.Time
	WarehouseID   *uuid.UUID
	WarehouseCode string
	Quantity      int
	ImageURL      string
}

type ImportService struct {
	pool *pgxpool.Pool
}

func NewImportService(pool *pgxpool.Pool) *ImportService {
	return &ImportService{pool: pool}
}

func (s *ImportService) ProcessUpload(ctx context.Context, tenantID, actorID uuid.UUID, reqID, fileName, mode string, content []byte) (*ImportJob, error) {
	if mode == "" {
		mode = "commit"
	}
	if mode != "validate" && mode != "commit" {
		return nil, ErrInvalidImportMode
	}

	rawRows, err := readTabularFile(fileName, content)
	if err != nil {
		return nil, err
	}
	if len(rawRows) < 2 {
		return nil, ErrEmptyImportFile
	}

	colIndex := map[string]int{}
	for i, col := range rawRows[0] {
		key := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(col, "\ufeff")))
		if key != "" {
			colIndex[key] = i
		}
	}
	if _, ok := colIndex["sku"]; !ok {
		return nil, ErrMissingColumns
	}
	if _, ok := colIndex["product_name"]; !ok {
		return nil, ErrMissingColumns
	}
	if _, ok := colIndex["price"]; !ok {
		return nil, ErrMissingColumns
	}

	var job ImportJob
	err = db.WithTenantTx(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		existingSKUs := map[string]struct{}{}
		skuRows, err := tx.Query(ctx, `SELECT sku FROM public.product_variants WHERE deleted_at IS NULL`)
		if err != nil {
			return err
		}
		for skuRows.Next() {
			var sku string
			if err := skuRows.Scan(&sku); err != nil {
				skuRows.Close()
				return err
			}
			existingSKUs[sku] = struct{}{}
		}
		skuRows.Close()
		if err := skuRows.Err(); err != nil {
			return err
		}

		warehousesByCode := map[string]uuid.UUID{}
		whRows, err := tx.Query(ctx, `SELECT id, code FROM public.warehouses`)
		if err != nil {
			return err
		}
		for whRows.Next() {
			var id uuid.UUID
			var code string
			if err := whRows.Scan(&id, &code); err != nil {
				whRows.Close()
				return err
			}
			warehousesByCode[code] = id
		}
		whRows.Close()
		if err := whRows.Err(); err != nil {
			return err
		}

		seenInFile := map[string]struct{}{}
		validRows := make([]parsedImportRow, 0, len(rawRows)-1)
		rowErrors := make([]ImportRowError, 0)
		totalRows := 0
		now := time.Now().UTC()

		for idx := 1; idx < len(rawRows); idx++ {
			row := rawRows[idx]
			if isBlankRow(row) {
				continue
			}
			totalRows++
			rowNum := idx + 1

			parsed, rowErrs := validateImportRow(rowNum, row, colIndex, existingSKUs, seenInFile, warehousesByCode, now)
			if len(rowErrs) > 0 {
				rowErrors = append(rowErrors, rowErrs...)
				continue
			}
			seenInFile[parsed.SKU] = struct{}{}
			validRows = append(validRows, parsed)
		}

		if mode == "commit" && len(validRows) > 0 {
			if err := commitValidImportRows(ctx, tx, tenantID, validRows); err != nil {
				return err
			}
		}

		jobStatus := "validating"
		if mode == "commit" {
			if totalRows > 0 && len(validRows) == 0 {
				jobStatus = "failed"
			} else {
				jobStatus = "completed"
			}
		}

		reportJSON, err := json.Marshal(rowErrors)
		if err != nil {
			return fmt.Errorf("marshal error_report: %w", err)
		}

		var rawReport []byte
		if err := tx.QueryRow(ctx, `
			INSERT INTO public.import_jobs (tenant_id, created_by, file_name, status, total_rows, valid_rows, error_rows, error_report)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb)
			RETURNING id, created_by, file_name, status, total_rows, valid_rows, error_rows, error_report, created_at, updated_at
		`, tenantID, actorID, fileName, jobStatus, totalRows, len(validRows), len(rowErrors), string(reportJSON)).Scan(
			&job.ID, &job.CreatedBy, &job.FileName, &job.Status,
			&job.TotalRows, &job.ValidRows, &job.ErrorRows, &rawReport,
			&job.CreatedAt, &job.UpdatedAt,
		); err != nil {
			return err
		}

		job.Mode = mode
		job.ErrorReport = make([]ImportRowError, 0)
		if len(rawReport) > 0 {
			if err := json.Unmarshal(rawReport, &job.ErrorReport); err != nil {
				return fmt.Errorf("unmarshal error_report: %w", err)
			}
		}

		return repository.InsertAuditLog(ctx, tx, repository.AuditLogEntry{
			TenantID:     tenantID,
			ActorID:      &actorID,
			Action:       "catalog.import." + mode,
			ResourceType: "import_job",
			ResourceID:   &job.ID,
			Metadata: map[string]any{
				"file_name":  fileName,
				"mode":       mode,
				"status":     job.Status,
				"total_rows": job.TotalRows,
				"valid_rows": job.ValidRows,
				"error_rows": job.ErrorRows,
			},
			RequestID: reqID,
		})
	})
	if err != nil {
		return nil, err
	}

	return &job, nil
}

func (s *ImportService) GetImportJob(ctx context.Context, tenantID, id uuid.UUID) (*ImportJob, error) {
	var job ImportJob
	err := db.WithTenantTx(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		var rawReport []byte
		if err := tx.QueryRow(ctx, `
			SELECT id, created_by, file_name, status, total_rows, valid_rows, error_rows, error_report, created_at, updated_at
			FROM public.import_jobs
			WHERE id = $1
		`, id).Scan(
			&job.ID, &job.CreatedBy, &job.FileName, &job.Status,
			&job.TotalRows, &job.ValidRows, &job.ErrorRows, &rawReport,
			&job.CreatedAt, &job.UpdatedAt,
		); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return repository.ErrNotFound
			}
			return err
		}
		job.ErrorReport = make([]ImportRowError, 0)
		if len(rawReport) > 0 {
			if err := json.Unmarshal(rawReport, &job.ErrorReport); err != nil {
				return fmt.Errorf("unmarshal error_report: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &job, nil
}

func readTabularFile(fileName string, content []byte) ([][]string, error) {
	ext := strings.ToLower(filepath.Ext(fileName))
	switch ext {
	case ".xlsx":
		wb, err := excelize.OpenReader(bytes.NewReader(content))
		if err != nil {
			return nil, fmt.Errorf("parse xlsx: %w", err)
		}
		defer func() {
			_ = wb.Close()
		}()
		sheets := wb.GetSheetList()
		if len(sheets) == 0 {
			return nil, ErrEmptyImportFile
		}
		rows, err := wb.GetRows(sheets[0])
		if err != nil {
			return nil, fmt.Errorf("read xlsx rows: %w", err)
		}
		return rows, nil
	case ".csv":
		cleaned := bytes.TrimPrefix(content, []byte{0xEF, 0xBB, 0xBF})
		reader := csv.NewReader(bytes.NewReader(cleaned))
		reader.FieldsPerRecord = -1
		var rows [][]string
		for {
			rec, err := reader.Read()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, fmt.Errorf("parse csv: %w", err)
			}
			rows = append(rows, rec)
		}
		return rows, nil
	default:
		return nil, ErrUnsupportedFileType
	}
}

func validateImportRow(
	rowNum int,
	row []string,
	colIndex map[string]int,
	existingSKUs map[string]struct{},
	seenInFile map[string]struct{},
	warehousesByCode map[string]uuid.UUID,
	now time.Time,
) (parsedImportRow, []ImportRowError) {
	cell := func(name string) string {
		i, ok := colIndex[name]
		if !ok || i >= len(row) {
			return ""
		}
		return strings.TrimSpace(row[i])
	}

	sku := cell("sku")
	productName := cell("product_name")
	errs := make([]ImportRowError, 0)

	addErr := func(msg string) {
		errs = append(errs, ImportRowError{
			Row:     rowNum,
			SKU:     sku,
			Message: msg,
		})
	}

	if sku == "" {
		addErr("sku is required")
	} else {
		if _, dupFile := seenInFile[sku]; dupFile {
			addErr("duplicate sku in file")
		}
		if _, dupDB := existingSKUs[sku]; dupDB {
			addErr("sku already exists in active catalog")
		}
	}

	if productName == "" {
		addErr("product_name is required")
	}

	priceStr := cell("price")
	var price int64
	if priceStr == "" {
		addErr("price is required")
	} else {
		parsedPrice, err := strconv.ParseInt(priceStr, 10, 64)
		if err != nil || parsedPrice < 0 {
			addErr("price must be a non-negative integer in VND")
		} else {
			price = parsedPrice
		}
	}

	parseDim := func(col string) *int {
		raw := cell(col)
		if raw == "" {
			return nil
		}
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			addErr(col + " must be a positive integer in millimeters")
			return nil
		}
		return &v
	}

	widthMM := parseDim("width_mm")
	heightMM := parseDim("height_mm")
	depthMM := parseDim("depth_mm")

	validFrom := now
	if rawFrom := cell("valid_from"); rawFrom != "" {
		parsedFrom, err := parseFlexibleTime(rawFrom)
		if err != nil {
			addErr("valid_from must be RFC3339 or YYYY-MM-DD")
		} else {
			validFrom = parsedFrom
		}
	}

	var validTo *time.Time
	if rawTo := cell("valid_to"); rawTo != "" {
		parsedTo, err := parseFlexibleTime(rawTo)
		if err != nil {
			addErr("valid_to must be RFC3339 or YYYY-MM-DD")
		} else {
			if parsedTo.Before(validFrom) {
				addErr("valid_to must be greater than or equal to valid_from")
			} else {
				validTo = &parsedTo
			}
		}
	}

	warehouseCode := cell("warehouse_code")
	var warehouseID *uuid.UUID
	quantity := 0
	if warehouseCode != "" {
		id, ok := warehousesByCode[warehouseCode]
		if !ok {
			addErr("unknown warehouse_code: " + warehouseCode)
		} else {
			warehouseID = &id
		}
		if rawQty := cell("quantity"); rawQty != "" {
			q, err := strconv.Atoi(rawQty)
			if err != nil || q < 0 {
				addErr("quantity must be a non-negative integer")
			} else {
				quantity = q
			}
		}
	} else if rawQty := cell("quantity"); rawQty != "" {
		q, err := strconv.Atoi(rawQty)
		if err != nil || q < 0 {
			addErr("quantity must be a non-negative integer")
		} else {
			quantity = q
		}
	}

	if len(errs) > 0 {
		return parsedImportRow{}, errs
	}

	return parsedImportRow{
		RowNum:        rowNum,
		SKU:           sku,
		ProductName:   productName,
		CategoryName:  cell("category_name"),
		Style:         nullableString(cell("style")),
		RoomType:      nullableString(cell("room_type")),
		Description:   nullableString(cell("description")),
		Material:      nullableString(cell("material")),
		Color:         nullableString(cell("color")),
		WidthMM:       widthMM,
		HeightMM:      heightMM,
		DepthMM:       depthMM,
		Price:         price,
		ValidFrom:     validFrom,
		ValidTo:       validTo,
		WarehouseID:   warehouseID,
		WarehouseCode: warehouseCode,
		Quantity:      quantity,
		ImageURL:      cell("image_url"),
	}, nil
}

func commitValidImportRows(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, rows []parsedImportRow) error {
	categoriesByName := map[string]uuid.UUID{}
	catRows, err := tx.Query(ctx, `SELECT id, lower(name) FROM public.categories WHERE deleted_at IS NULL`)
	if err != nil {
		return err
	}
	for catRows.Next() {
		var id uuid.UUID
		var name string
		if err := catRows.Scan(&id, &name); err != nil {
			catRows.Close()
			return err
		}
		categoriesByName[name] = id
	}
	catRows.Close()
	if err := catRows.Err(); err != nil {
		return err
	}

	productsByName := map[string]uuid.UUID{}
	prodRows, err := tx.Query(ctx, `SELECT id, lower(name) FROM public.products WHERE deleted_at IS NULL`)
	if err != nil {
		return err
	}
	for prodRows.Next() {
		var id uuid.UUID
		var name string
		if err := prodRows.Scan(&id, &name); err != nil {
			prodRows.Close()
			return err
		}
		productsByName[name] = id
	}
	prodRows.Close()
	if err := prodRows.Err(); err != nil {
		return err
	}

	for _, r := range rows {
		var categoryID *uuid.UUID
		if r.CategoryName != "" {
			key := strings.ToLower(r.CategoryName)
			if existingID, ok := categoriesByName[key]; ok {
				categoryID = &existingID
			} else {
				var newCatID uuid.UUID
				if err := tx.QueryRow(ctx, `
					INSERT INTO public.categories (tenant_id, name)
					VALUES ($1, $2)
					RETURNING id
				`, tenantID, r.CategoryName).Scan(&newCatID); err != nil {
					return err
				}
				categoriesByName[key] = newCatID
				categoryID = &newCatID
			}
		}

		prodKey := strings.ToLower(r.ProductName)
		productID, ok := productsByName[prodKey]
		if !ok {
			if err := tx.QueryRow(ctx, `
				INSERT INTO public.products (tenant_id, category_id, name, style, room_type, description, status)
				VALUES ($1, $2, $3, $4, $5, $6, 'active')
				RETURNING id
			`, tenantID, categoryID, r.ProductName, r.Style, r.RoomType, r.Description).Scan(&productID); err != nil {
				return err
			}
			productsByName[prodKey] = productID
		}

		var variantID uuid.UUID
		if err := tx.QueryRow(ctx, `
			INSERT INTO public.product_variants (tenant_id, product_id, sku, material, color, width_mm, height_mm, depth_mm)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			RETURNING id
		`, tenantID, productID, r.SKU, r.Material, r.Color, r.WidthMM, r.HeightMM, r.DepthMM).Scan(&variantID); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO public.product_prices (tenant_id, variant_id, price, valid_from, valid_to)
			VALUES ($1, $2, $3, $4, $5)
		`, tenantID, variantID, r.Price, r.ValidFrom, r.ValidTo); err != nil {
			return err
		}

		if r.ImageURL != "" {
			if _, err := tx.Exec(ctx, `
				INSERT INTO public.product_images (tenant_id, product_id, variant_id, url, sort_order)
				VALUES ($1, $2, $3, $4, 0)
			`, tenantID, productID, variantID, r.ImageURL); err != nil {
				return err
			}
		}

		if r.WarehouseID != nil {
			if _, err := tx.Exec(ctx, `
				INSERT INTO public.inventory (tenant_id, variant_id, warehouse_id, quantity)
				VALUES ($1, $2, $3, $4)
				ON CONFLICT (tenant_id, variant_id, warehouse_id)
				DO UPDATE SET quantity = EXCLUDED.quantity
			`, tenantID, variantID, *r.WarehouseID, r.Quantity); err != nil {
				return err
			}
		}
	}

	return nil
}

func parseFlexibleTime(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse("2006-01-02", raw); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("invalid date/time format")
}

func isBlankRow(row []string) bool {
	for _, c := range row {
		if strings.TrimSpace(c) != "" {
			return false
		}
	}
	return true
}

func nullableString(val string) *string {
	if val == "" {
		return nil
	}
	return &val
}
