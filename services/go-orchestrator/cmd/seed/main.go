package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vietsales-ai/go-orchestrator/internal/auth"
	"github.com/vietsales-ai/go-orchestrator/internal/db"
)

var (
	tenantID       = uuid.MustParse("10000000-0000-4000-8000-000000000001")
	adminUserID    = uuid.MustParse("10000000-0000-4000-8000-000000000011")
	managerUserID  = uuid.MustParse("10000000-0000-4000-8000-000000000012")
	salesUserID    = uuid.MustParse("10000000-0000-4000-8000-000000000013")
	catSofaID      = uuid.MustParse("10000000-0000-4000-8000-000000000101")
	catDiningID    = uuid.MustParse("10000000-0000-4000-8000-000000000102")
	prodOsloID     = uuid.MustParse("10000000-0000-4000-8000-000000000201")
	prodNordicID   = uuid.MustParse("10000000-0000-4000-8000-000000000202")
	varOsloID      = uuid.MustParse("10000000-0000-4000-8000-000000000301")
	varNordicID    = uuid.MustParse("10000000-0000-4000-8000-000000000302")
	priceOsloID    = uuid.MustParse("10000000-0000-4000-8000-000000000401")
	priceNordicID  = uuid.MustParse("10000000-0000-4000-8000-000000000402")
	warehouseTDID  = uuid.MustParse("10000000-0000-4000-8000-000000000501")
	warehouseHNID  = uuid.MustParse("10000000-0000-4000-8000-000000000502")
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if strings.EqualFold(strings.TrimSpace(os.Getenv("APP_ENV")), "production") {
		logger.Error("seed_refused_in_production", "app_env", "production")
		os.Exit(1)
	}
	dsn := strings.TrimSpace(os.Getenv("MIGRATION_DATABASE_URL"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("DATABASE_URL"))
	}
	if dsn == "" {
		logger.Error("missing_database_url")
		os.Exit(1)
	}

	devPassword := strings.TrimSpace(os.Getenv("SEED_DEV_PASSWORD"))
	if devPassword == "" {
		devPassword = "DevPassword!2026"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := db.NewPool(ctx, dsn)
	if err != nil {
		logger.Error("seed_db_connect_failed", "error", err.Error())
		os.Exit(1)
	}
	defer pool.Close()

	adminHash, err := auth.HashPassword(devPassword)
	if err != nil {
		logger.Error("hash_failed", "error", err.Error())
		os.Exit(1)
	}
	managerHash, err := auth.HashPassword(devPassword)
	if err != nil {
		logger.Error("hash_failed", "error", err.Error())
		os.Exit(1)
	}
	salesHash, err := auth.HashPassword(devPassword)
	if err != nil {
		logger.Error("hash_failed", "error", err.Error())
		os.Exit(1)
	}

	workingHoursJSON, _ := json.Marshal(map[string]string{
		"timezone": "Asia/Ho_Chi_Minh",
		"mon_sat":  "08:30-21:00",
		"sun":      "09:00-19:00",
	})

	err = db.WithTx(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO public.tenants (id, name, slug, status)
			VALUES ($1, 'Minh Khang Interiors', 'minh-khang', 'active')
			ON CONFLICT (slug) DO UPDATE SET name = EXCLUDED.name, status = 'active'
		`, tenantID); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, "SELECT set_config('app.current_tenant_id', $1, true)", tenantID.String()); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO public.tenant_settings (tenant_id, working_hours, handoff_timeout_sec, allowed_domains, consent_text)
			VALUES ($1, $2::jsonb, 300, $3, $4)
			ON CONFLICT (tenant_id) DO UPDATE
			SET working_hours = EXCLUDED.working_hours,
				handoff_timeout_sec = EXCLUDED.handoff_timeout_sec,
				allowed_domains = EXCLUDED.allowed_domains,
				consent_text = EXCLUDED.consent_text
		`, tenantID, string(workingHoursJSON), []string{"https://minhkhanginteriors.vn", "http://localhost:3000"},
			"Tôi đồng ý cho Minh Khang Interiors xử lý dữ liệu liên hệ nhằm mục đích tư vấn nội thất theo Luật 91/2025/QH15."); err != nil {
			return err
		}

		seedUsers := []struct {
			id       uuid.UUID
			email    string
			hash     string
			fullName string
			role     string
		}{
			{adminUserID, "admin@minhkhang.vn", adminHash, "Nguyễn Minh Khang", "admin"},
			{managerUserID, "manager@minhkhang.vn", managerHash, "Lê Hoàng Nam", "sales_manager"},
			{salesUserID, "sales@minhkhang.vn", salesHash, "Trần Thu Thảo", "sales"},
		}

		for _, u := range seedUsers {
			if _, err := tx.Exec(ctx, `
				INSERT INTO public.users (id, email, password_hash, full_name, status)
				VALUES ($1, $2, $3, $4, 'active')
				ON CONFLICT (email) DO UPDATE
				SET password_hash = EXCLUDED.password_hash, full_name = EXCLUDED.full_name, status = 'active'
			`, u.id, u.email, u.hash, u.fullName); err != nil {
				return err
			}

			if _, err := tx.Exec(ctx, `
				INSERT INTO public.tenant_members (tenant_id, user_id, role)
				VALUES ($1, (SELECT id FROM public.users WHERE email = $2), $3)
				ON CONFLICT (tenant_id, user_id) DO UPDATE SET role = EXCLUDED.role
			`, tenantID, u.email, u.role); err != nil {
				return err
			}
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO public.warehouses (id, tenant_id, code, name, address, is_active)
			VALUES
				($1, $2, 'KHO-TD', 'Showroom & Kho Thủ Đức', '128 Xa Lộ Hà Nội, TP. Thủ Đức, TP. Hồ Chí Minh', true),
				($3, $2, 'KHO-HN', 'Kho Long Biên', '45 Cổ Linh, Quận Long Biên, Hà Nội', true)
			ON CONFLICT (tenant_id, code) DO UPDATE
			SET name = EXCLUDED.name, address = EXCLUDED.address, is_active = true
		`, warehouseTDID, tenantID, warehouseHNID); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO public.categories (id, tenant_id, name)
			VALUES
				($1, $2, 'Sofa phòng khách'),
				($3, $2, 'Bàn ăn')
			ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name, deleted_at = NULL
		`, catSofaID, tenantID, catDiningID); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO public.products (id, tenant_id, category_id, name, style, room_type, description, status)
			VALUES
				($1, $2, $3, 'Oslo L-Shaped Sofa', 'Scandinavian Modern', 'living_room', 'Sofa góc chữ L bọc da bò Ý cao cấp, khung gỗ sồi tự nhiên sấy chống cong vênh.', 'active'),
				($4, $2, $5, 'Nordic 6-Seater Oak Dining Table', 'Nordic Minimalist', 'dining_room', 'Bàn ăn 6 ghế mặt gỗ sồi Mỹ nguyên khối dày 40mm phủ dầu lau tự nhiên.', 'active')
			ON CONFLICT (id) DO UPDATE
			SET name = EXCLUDED.name, style = EXCLUDED.style, room_type = EXCLUDED.room_type, description = EXCLUDED.description, status = 'active', deleted_at = NULL
		`, prodOsloID, tenantID, catSofaID, prodNordicID, catDiningID); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO public.product_variants (id, tenant_id, product_id, sku, material, color, width_mm, height_mm, depth_mm)
			VALUES
				($1, $2, $3, 'SOFA-OSLO-L-280', 'Da bò Ý cao cấp', 'Nâu Cognac', 2800, 850, 1750),
				($4, $2, $5, 'TABLE-NORDIC-OAK-180', 'Gỗ sồi Mỹ tự nhiên', 'Sồi sáng tự nhiên', 1800, 750, 900)
			ON CONFLICT (id) DO UPDATE
			SET sku = EXCLUDED.sku, material = EXCLUDED.material, color = EXCLUDED.color,
				width_mm = EXCLUDED.width_mm, height_mm = EXCLUDED.height_mm, depth_mm = EXCLUDED.depth_mm, deleted_at = NULL
		`, varOsloID, tenantID, prodOsloID, varNordicID, prodNordicID); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO public.product_prices (id, tenant_id, variant_id, price, valid_from, valid_to)
			VALUES
				($1, $2, $3, 38500000, '2026-01-01T00:00:00Z', NULL),
				($4, $2, $5, 18900000, '2026-01-01T00:00:00Z', NULL)
			ON CONFLICT (id) DO UPDATE SET price = EXCLUDED.price, valid_to = NULL
		`, priceOsloID, tenantID, varOsloID, priceNordicID, varNordicID); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO public.inventory (tenant_id, variant_id, warehouse_id, quantity)
			VALUES
				($1, $2, $3, 5),
				($1, $2, $4, 2),
				($1, $5, $3, 8),
				($1, $5, $4, 4)
			ON CONFLICT (tenant_id, variant_id, warehouse_id) DO UPDATE SET quantity = EXCLUDED.quantity
		`, tenantID, varOsloID, warehouseTDID, warehouseHNID, varNordicID); err != nil {
			return err
		}

		return nil
	})
	if err != nil {
		logger.Error("seed_failed", "error", err.Error())
		os.Exit(1)
	}

	logger.Info("seed_completed", "tenant_slug", "minh-khang", "users", 3, "warehouses", 2, "products", 2)
}
