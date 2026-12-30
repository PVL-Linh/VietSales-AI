package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"testing"

	"github.com/google/uuid"
	"github.com/xuri/excelize/v2"

	"github.com/vietsales-ai/go-orchestrator/internal/auth"
	apierr "github.com/vietsales-ai/go-orchestrator/internal/pkg/errors"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
	"github.com/vietsales-ai/go-orchestrator/internal/service"
)

func TestCatalogCRUDAndVietnameseSearch(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	suffix := uuid.NewString()[:8]
	tenantID := uuid.New()
	adminEmail := "cat-admin-" + suffix + "@test.vn"
	password := "CatalogPass!2026"

	seedTenantAndUsers(t, ctx, env.ownerPool, tenantID, "Catalog Tenant "+suffix, "cat-"+suffix, "Consent", []seedUserSpec{
		{email: adminEmail, fullName: "Cat Admin", role: "admin", password: password},
	})
	t.Cleanup(func() {
		cleanupTenantAndUsers(env.ownerPool, tenantID, []string{adminEmail})
	})

	_, adminAuth := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{
		"email":    adminEmail,
		"password": password,
	})

	catStatus, cat := doJSONRequest[repository.Category](t, http.MethodPost, env.server.URL+"/api/v1/categories", adminAuth.AccessToken, map[string]any{
		"name": "Bàn ăn gỗ tự nhiên",
	})
	if catStatus != http.StatusCreated || cat.ID == uuid.Nil {
		t.Fatalf("expected 201 category, got %d %+v", catStatus, cat)
	}

	selfParentStatus, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodPatch, env.server.URL+"/api/v1/categories/"+cat.ID.String(), adminAuth.AccessToken, map[string]any{
		"parent_id": cat.ID,
	})
	if selfParentStatus != http.StatusBadRequest {
		t.Fatalf("expected 400 preventing self-parent category, got %d", selfParentStatus)
	}

	wh1Status, wh1 := doJSONRequest[repository.Warehouse](t, http.MethodPost, env.server.URL+"/api/v1/warehouses", adminAuth.AccessToken, map[string]any{
		"code": "KHO-TD",
		"name": "Kho Thủ Đức",
	})
	if wh1Status != http.StatusCreated {
		t.Fatalf("expected 201 warehouse 1, got %d", wh1Status)
	}
	wh2Status, wh2 := doJSONRequest[repository.Warehouse](t, http.MethodPost, env.server.URL+"/api/v1/warehouses", adminAuth.AccessToken, map[string]any{
		"code": "KHO-HN",
		"name": "Kho Long Biên",
	})
	if wh2Status != http.StatusCreated {
		t.Fatalf("expected 201 warehouse 2, got %d", wh2Status)
	}

	whPatchStatus, wh1Updated := doJSONRequest[repository.Warehouse](t, http.MethodPatch, env.server.URL+"/api/v1/warehouses/"+wh1.ID.String(), adminAuth.AccessToken, map[string]any{
		"name": "Showroom & Kho Thủ Đức",
	})
	if whPatchStatus != http.StatusOK || wh1Updated.Name != "Showroom & Kho Thủ Đức" {
		t.Fatalf("expected 200 updated warehouse, got %d %+v", whPatchStatus, wh1Updated)
	}

	prodStatus, prod := doJSONRequest[repository.Product](t, http.MethodPost, env.server.URL+"/api/v1/products", adminAuth.AccessToken, map[string]any{
		"category_id": cat.ID,
		"name":        "Bàn ăn gỗ sồi 6 ghế Nordic",
		"style":       "Nordic Minimalist",
		"room_type":   "dining_room",
		"description": "Gỗ sồi Mỹ nguyên khối",
		"status":      "active",
	})
	if prodStatus != http.StatusCreated || prod.ID == uuid.Nil {
		t.Fatalf("expected 201 product, got %d %+v", prodStatus, prod)
	}

	badDimStatus, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodPost, env.server.URL+"/api/v1/products/"+prod.ID.String()+"/variants", adminAuth.AccessToken, map[string]any{
		"sku":       "TABLE-BAD-DIM",
		"width_mm":  0,
		"height_mm": 750,
		"depth_mm":  900,
		"price":     18900000,
	})
	if badDimStatus != http.StatusBadRequest {
		t.Fatalf("expected 400 for width_mm=0, got %d", badDimStatus)
	}

	badWindowStatus, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodPost, env.server.URL+"/api/v1/products/"+prod.ID.String()+"/variants", adminAuth.AccessToken, map[string]any{
		"sku":        "TABLE-BAD-WIN",
		"width_mm":   1800,
		"price":      18900000,
		"valid_from": "2026-06-01T00:00:00Z",
		"valid_to":   "2026-05-01T00:00:00Z",
	})
	if badWindowStatus != http.StatusBadRequest {
		t.Fatalf("expected 400 for valid_to < valid_from, got %d", badWindowStatus)
	}

	v1Status, v1 := doJSONRequest[repository.ProductVariant](t, http.MethodPost, env.server.URL+"/api/v1/products/"+prod.ID.String()+"/variants", adminAuth.AccessToken, map[string]any{
		"sku":        "TABLE-NORDIC-180",
		"material":   "Gỗ sồi Mỹ",
		"color":      "Sồi sáng",
		"width_mm":   1800,
		"height_mm":  750,
		"depth_mm":   900,
		"price":      18900000,
		"valid_from": "2026-01-01T00:00:00Z",
		"image_urls": []string{"https://cdn.vietsales.ai/table-180.webp"},
	})
	if v1Status != http.StatusCreated || v1.ActivePrice == nil || *v1.ActivePrice != 18900000 || len(v1.Images) != 1 {
		t.Fatalf("expected 201 variant 1 with active price and image, got %d %+v", v1Status, v1)
	}

	dupSKUStatus, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodPost, env.server.URL+"/api/v1/products/"+prod.ID.String()+"/variants", adminAuth.AccessToken, map[string]any{
		"sku":   "TABLE-NORDIC-180",
		"price": 19500000,
	})
	if dupSKUStatus != http.StatusConflict {
		t.Fatalf("expected 409 duplicate active SKU, got %d", dupSKUStatus)
	}

	v2Status, v2 := doJSONRequest[repository.ProductVariant](t, http.MethodPost, env.server.URL+"/api/v1/products/"+prod.ID.String()+"/variants", adminAuth.AccessToken, map[string]any{
		"sku":        "TABLE-NORDIC-220",
		"material":   "Gỗ sồi Mỹ",
		"color":      "Óc chó",
		"width_mm":   2200,
		"height_mm":  750,
		"depth_mm":   1000,
		"price":      21500000,
		"valid_from": "2026-01-01T00:00:00Z",
	})
	if v2Status != http.StatusCreated {
		t.Fatalf("expected 201 variant 2, got %d", v2Status)
	}

	inv1Status, inv1 := doJSONRequest[repository.InventoryRecord](t, http.MethodPut, env.server.URL+"/api/v1/inventory", adminAuth.AccessToken, map[string]any{
		"variant_id":   v1.ID,
		"warehouse_id": wh1.ID,
		"quantity":     5,
	})
	if inv1Status != http.StatusOK || inv1.Quantity != 5 {
		t.Fatalf("expected 200 inventory upsert 1, got %d %+v", inv1Status, inv1)
	}
	inv2Status, _ := doJSONRequest[repository.InventoryRecord](t, http.MethodPut, env.server.URL+"/api/v1/inventory", adminAuth.AccessToken, map[string]any{
		"variant_id":   v2.ID,
		"warehouse_id": wh2.ID,
		"quantity":     3,
	})
	if inv2Status != http.StatusOK {
		t.Fatalf("expected 200 inventory upsert 2, got %d", inv2Status)
	}

	searchURL := env.server.URL + "/api/v1/products?q=" + url.QueryEscape("ban an go soi")
	listStatus, listResp := doJSONRequest[struct {
		Items []repository.ProductListItem `json:"items"`
		Meta  repository.PageMeta          `json:"meta"`
	}](t, http.MethodGet, searchURL, adminAuth.AccessToken, nil)
	if listStatus != http.StatusOK || len(listResp.Items) != 1 {
		t.Fatalf("expected 1 Vietnamese unaccent match for 'ban an go soi', got status=%d count=%d", listStatus, len(listResp.Items))
	}
	found := listResp.Items[0]
	if found.ID != prod.ID || found.VariantCount != 2 || found.TotalStock != 8 {
		t.Fatalf("unexpected aggregated product metrics: %+v", found)
	}
	if found.MinPrice == nil || *found.MinPrice != 18900000 || found.MaxPrice == nil || *found.MaxPrice != 21500000 {
		t.Fatalf("unexpected min/max VND prices: min=%v max=%v", found.MinPrice, found.MaxPrice)
	}

	delVarStatus, _ := doJSONRequest[map[string]any](t, http.MethodDelete, env.server.URL+"/api/v1/products/"+prod.ID.String()+"/variants/"+v1.ID.String(), adminAuth.AccessToken, nil)
	if delVarStatus != http.StatusNoContent {
		t.Fatalf("expected 204 soft-delete variant, got %d", delVarStatus)
	}

	recreateStatus, recreated := doJSONRequest[repository.ProductVariant](t, http.MethodPost, env.server.URL+"/api/v1/products/"+prod.ID.String()+"/variants", adminAuth.AccessToken, map[string]any{
		"sku":        "TABLE-NORDIC-180",
		"width_mm":   1800,
		"height_mm":  750,
		"depth_mm":   900,
		"price":      19200000,
		"valid_from": "2026-01-01T00:00:00Z",
	})
	if recreateStatus != http.StatusCreated || recreated.ID == v1.ID {
		t.Fatalf("expected 201 re-creating soft-deleted SKU, got %d %+v", recreateStatus, recreated)
	}

	var auditCount int
	if err := env.ownerPool.QueryRow(ctx, `SELECT count(*) FROM public.audit_logs WHERE tenant_id = $1`, tenantID).Scan(&auditCount); err != nil {
		t.Fatalf("query audit_logs: %v", err)
	}
	if auditCount < 7 {
		t.Fatalf("expected immutable audit_logs entries for catalog writes, got %d", auditCount)
	}
}

func TestExcelAndCSVImportValidationAndCommit(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	suffix := uuid.NewString()[:8]
	tenantID := uuid.New()
	adminEmail := "imp-admin-" + suffix + "@test.vn"
	password := "ImportPass!2026"

	seedTenantAndUsers(t, ctx, env.ownerPool, tenantID, "Import Tenant "+suffix, "imp-"+suffix, "Consent", []seedUserSpec{
		{email: adminEmail, fullName: "Imp Admin", role: "admin", password: password},
	})
	t.Cleanup(func() {
		cleanupTenantAndUsers(env.ownerPool, tenantID, []string{adminEmail})
	})

	_, adminAuth := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{
		"email":    adminEmail,
		"password": password,
	})

	whStatus, _ := doJSONRequest[repository.Warehouse](t, http.MethodPost, env.server.URL+"/api/v1/warehouses", adminAuth.AccessToken, map[string]any{
		"code": "KHO-TD",
		"name": "Kho Thủ Đức",
	})
	if whStatus != http.StatusCreated {
		t.Fatalf("expected 201 warehouse, got %d", whStatus)
	}

	_, existingProd := doJSONRequest[repository.Product](t, http.MethodPost, env.server.URL+"/api/v1/products", adminAuth.AccessToken, map[string]any{
		"name": "Existing Active Sofa",
	})
	_, existingVar := doJSONRequest[repository.ProductVariant](t, http.MethodPost, env.server.URL+"/api/v1/products/"+existingProd.ID.String()+"/variants", adminAuth.AccessToken, map[string]any{
		"sku":   "SKU-EXISTING-ACTIVE",
		"price": 25000000,
	})
	_, deletedVar := doJSONRequest[repository.ProductVariant](t, http.MethodPost, env.server.URL+"/api/v1/products/"+existingProd.ID.String()+"/variants", adminAuth.AccessToken, map[string]any{
		"sku":   "SKU-SOFT-DELETED",
		"price": 22000000,
	})
	if existingVar.ID == uuid.Nil || deletedVar.ID == uuid.Nil {
		t.Fatalf("failed to seed baseline variants")
	}
	delStatus, _ := doJSONRequest[map[string]any](t, http.MethodDelete, env.server.URL+"/api/v1/products/"+existingProd.ID.String()+"/variants/"+deletedVar.ID.String(), adminAuth.AccessToken, nil)
	if delStatus != http.StatusNoContent {
		t.Fatalf("expected 204 soft-delete baseline variant, got %d", delStatus)
	}

	xlsxBytes := buildTestXLSX(t, [][]string{
		{"sku", "product_name", "category_name", "style", "room_type", "material", "color", "width_mm", "height_mm", "depth_mm", "price", "valid_from", "valid_to", "warehouse_code", "quantity"},
		{"SOFA-OSLO-NEW-01", "Sofa Oslo Nhập Excel", "Sofa", "Modern", "living_room", "Da bò Ý", "Cognac", "2800", "850", "1750", "38500000", "2026-01-01", "", "KHO-TD", "6"},
		{"SOFA-OSLO-NEW-01", "Sofa Trùng Trong File", "Sofa", "Modern", "living_room", "Da bò", "Đen", "2600", "850", "1700", "35000000", "2026-01-01", "", "KHO-TD", "2"},
		{"SKU-EXISTING-ACTIVE", "Sofa Trùng Active DB", "Sofa", "Modern", "living_room", "Da bò", "Xám", "2600", "850", "1700", "32000000", "2026-01-01", "", "KHO-TD", "1"},
		{"SKU-BAD-PRICE", "Bàn Giá Thập Phân", "Bàn", "Nordic", "dining_room", "Gỗ sồi", "Nâu", "1800", "750", "900", "18900000.5", "2026-01-01", "", "KHO-TD", "3"},
		{"SKU-BAD-DIM", "Bàn Kích Thước 0", "Bàn", "Nordic", "dining_room", "Gỗ sồi", "Nâu", "0", "750", "900", "18900000", "2026-01-01", "", "KHO-TD", "3"},
		{"SKU-BAD-WH", "Bàn Sai Mã Kho", "Bàn", "Nordic", "dining_room", "Gỗ sồi", "Nâu", "1800", "750", "900", "18900000", "2026-01-01", "", "KHO-UNKNOWN", "3"},
		{"SKU-BAD-WINDOW", "Bàn Sai Ngày Giá", "Bàn", "Nordic", "dining_room", "Gỗ sồi", "Nâu", "1800", "750", "900", "18900000", "2026-06-01", "2026-05-01", "KHO-TD", "3"},
	})

	valStatus, valJob := uploadImportFile(t, env.server.URL+"/api/v1/imports?mode=validate", adminAuth.AccessToken, "catalog.xlsx", xlsxBytes)
	if valStatus != http.StatusAccepted || valJob.Status != "validating" {
		t.Fatalf("expected 202 validating dry-run job, got %d %+v", valStatus, valJob)
	}
	if valJob.TotalRows != 7 || valJob.ValidRows != 1 || valJob.ErrorRows != 6 || len(valJob.ErrorReport) != 6 {
		t.Fatalf("unexpected dry-run summary: %+v", valJob)
	}

	_, afterValidate := doJSONRequest[struct {
		Items []repository.ProductListItem `json:"items"`
	}](t, http.MethodGet, env.server.URL+"/api/v1/products?q=SOFA-OSLO-NEW-01", adminAuth.AccessToken, nil)
	if len(afterValidate.Items) != 0 {
		t.Fatalf("mode=validate must not commit rows to catalog")
	}

	commitStatus, commitJob := uploadImportFile(t, env.server.URL+"/api/v1/imports?mode=commit", adminAuth.AccessToken, "catalog.xlsx", xlsxBytes)
	if commitStatus != http.StatusAccepted || commitJob.Status != "completed" {
		t.Fatalf("expected 202 completed commit job, got %d %+v", commitStatus, commitJob)
	}
	if commitJob.TotalRows != 7 || commitJob.ValidRows != 1 || commitJob.ErrorRows != 6 {
		t.Fatalf("unexpected commit summary: %+v", commitJob)
	}

	getJobStatus, fetchedJob := doJSONRequest[service.ImportJob](t, http.MethodGet, env.server.URL+"/api/v1/imports/"+commitJob.ID.String(), adminAuth.AccessToken, nil)
	if getJobStatus != http.StatusOK || fetchedJob.ID != commitJob.ID || len(fetchedJob.ErrorReport) != 6 {
		t.Fatalf("expected GET /imports/{id} to match committed job, got %d %+v", getJobStatus, fetchedJob)
	}

	_, afterCommit := doJSONRequest[struct {
		Items []repository.ProductListItem `json:"items"`
	}](t, http.MethodGet, env.server.URL+"/api/v1/products?q=SOFA-OSLO-NEW-01", adminAuth.AccessToken, nil)
	if len(afterCommit.Items) != 1 || afterCommit.Items[0].TotalStock != 6 || *afterCommit.Items[0].MinPrice != 38500000 {
		t.Fatalf("expected committed XLSX product with stock=6 price=38500000, got %+v", afterCommit.Items)
	}

	csvPayload := "\ufeffsku,product_name,width_mm,height_mm,depth_mm,price,warehouse_code,quantity\n" +
		"SKU-SOFT-DELETED,Sofa Tái Nhập Từ CSV,2400,820,1600,29500000,KHO-TD,4\n" +
		"SKU-NEG-PRICE,Ghế Giá Âm,600,850,600,-500000,KHO-TD,2\n"

	csvStatus, csvJob := uploadImportFile(t, env.server.URL+"/api/v1/imports?mode=commit", adminAuth.AccessToken, "reimport.csv", []byte(csvPayload))
	if csvStatus != http.StatusAccepted || csvJob.Status != "completed" || csvJob.TotalRows != 2 || csvJob.ValidRows != 1 || csvJob.ErrorRows != 1 {
		t.Fatalf("expected CSV re-import of soft-deleted SKU to succeed with 1 error, got %d %+v", csvStatus, csvJob)
	}
}

func TestCatalogRBACAndCrossTenantIsolation(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	suffix := uuid.NewString()[:8]
	tenantAID := uuid.New()
	tenantBID := uuid.New()
	adminAEmail := "rls-admin-a-" + suffix + "@test.vn"
	salesAEmail := "rls-sales-a-" + suffix + "@test.vn"
	adminBEmail := "rls-admin-b-" + suffix + "@test.vn"
	password := "RBACPass!2026"

	seedTenantAndUsers(t, ctx, env.ownerPool, tenantAID, "Tenant A "+suffix, "cat-a-"+suffix, "Consent A", []seedUserSpec{
		{email: adminAEmail, fullName: "Admin A", role: "admin", password: password},
		{email: salesAEmail, fullName: "Sales A", role: "sales", password: password},
	})
	seedTenantAndUsers(t, ctx, env.ownerPool, tenantBID, "Tenant B "+suffix, "cat-b-"+suffix, "Consent B", []seedUserSpec{
		{email: adminBEmail, fullName: "Admin B", role: "admin", password: password},
	})
	t.Cleanup(func() {
		cleanupTenantAndUsers(env.ownerPool, tenantAID, []string{adminAEmail, salesAEmail})
		cleanupTenantAndUsers(env.ownerPool, tenantBID, []string{adminBEmail})
	})

	_, authAdminA := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{"email": adminAEmail, "password": password})
	_, authSalesA := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{"email": salesAEmail, "password": password})
	_, authAdminB := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{"email": adminBEmail, "password": password})

	_, prodA := doJSONRequest[repository.Product](t, http.MethodPost, env.server.URL+"/api/v1/products", authAdminA.AccessToken, map[string]any{
		"name": "Secret Tenant A Sofa",
	})
	_, whA := doJSONRequest[repository.Warehouse](t, http.MethodPost, env.server.URL+"/api/v1/warehouses", authAdminA.AccessToken, map[string]any{
		"code": "KHO-A",
		"name": "Kho A",
	})
	_, varA := doJSONRequest[repository.ProductVariant](t, http.MethodPost, env.server.URL+"/api/v1/products/"+prodA.ID.String()+"/variants", authAdminA.AccessToken, map[string]any{
		"sku":   "SKU-TENANT-A",
		"price": 15000000,
	})

	salesReadStatus, _ := doJSONRequest[map[string]any](t, http.MethodGet, env.server.URL+"/api/v1/products", authSalesA.AccessToken, nil)
	if salesReadStatus != http.StatusOK {
		t.Fatalf("expected sales GET /products 200, got %d", salesReadStatus)
	}

	writeChecks := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/v1/categories", map[string]any{"name": "Forbidden Cat"}},
		{http.MethodPost, "/api/v1/products", map[string]any{"name": "Forbidden Product"}},
		{http.MethodPost, "/api/v1/warehouses", map[string]any{"code": "NO", "name": "Forbidden WH"}},
		{http.MethodPut, "/api/v1/inventory", map[string]any{"variant_id": varA.ID, "warehouse_id": whA.ID, "quantity": 10}},
	}
	for _, tc := range writeChecks {
		status, errResp := doJSONRequest[apierr.ErrorResponse](t, tc.method, env.server.URL+tc.path, authSalesA.AccessToken, tc.body)
		if status != http.StatusForbidden || errResp.Code != "FORBIDDEN" {
			t.Fatalf("expected 403 for sales %s %s, got %d %+v", tc.method, tc.path, status, errResp)
		}
	}

	salesImportStatus, _ := uploadImportFile(t, env.server.URL+"/api/v1/imports?mode=validate", authSalesA.AccessToken, "blocked.csv", []byte("sku,product_name,price\nA,B,1000\n"))
	if salesImportStatus != http.StatusForbidden {
		t.Fatalf("expected 403 for sales POST /imports, got %d", salesImportStatus)
	}

	_, listB := doJSONRequest[struct {
		Items []repository.ProductListItem `json:"items"`
	}](t, http.MethodGet, env.server.URL+"/api/v1/products", authAdminB.AccessToken, nil)
	if len(listB.Items) != 0 {
		t.Fatalf("cross-tenant leak: Tenant B saw %d Tenant A products", len(listB.Items))
	}

	getBStatus, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodGet, env.server.URL+"/api/v1/products/"+prodA.ID.String(), authAdminB.AccessToken, nil)
	if getBStatus != http.StatusNotFound {
		t.Fatalf("cross-tenant leak: expected 404 for Tenant B reading Tenant A product, got %d", getBStatus)
	}

	invCrossStatus, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodPut, env.server.URL+"/api/v1/inventory", authAdminB.AccessToken, map[string]any{
		"variant_id":   varA.ID,
		"warehouse_id": whA.ID,
		"quantity":     999,
	})
	if invCrossStatus != http.StatusNotFound {
		t.Fatalf("cross-tenant leak: expected 404 for Tenant B mutating Tenant A inventory, got %d", invCrossStatus)
	}
}

func buildTestXLSX(t *testing.T, rows [][]string) []byte {
	t.Helper()
	wb := excelize.NewFile()
	defer func() {
		_ = wb.Close()
	}()
	sheet := wb.GetSheetName(0)
	for rIdx, row := range rows {
		for cIdx, val := range row {
			cell, err := excelize.CoordinatesToCellName(cIdx+1, rIdx+1)
			if err != nil {
				t.Fatalf("cell coord: %v", err)
			}
			if err := wb.SetCellValue(sheet, cell, val); err != nil {
				t.Fatalf("set cell %s: %v", cell, err)
			}
		}
	}
	buf, err := wb.WriteToBuffer()
	if err != nil {
		t.Fatalf("write xlsx buffer: %v", err)
	}
	return buf.Bytes()
}

func uploadImportFile(t *testing.T, endpoint, bearerToken, fileName string, content []byte) (int, service.ImportJob) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", fileName)
	if err != nil {
		t.Fatalf("create multipart file: %v", err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatalf("write multipart file: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req, err := http.NewRequest(http.MethodPost, endpoint, &body)
	if err != nil {
		t.Fatalf("new multipart request: %v", err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+bearerToken)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("upload import request: %v", err)
	}
	defer resp.Body.Close()

	var job service.ImportJob
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(&job); err != nil {
			t.Fatalf("decode import response (status %d): %v", resp.StatusCode, err)
		}
	} else {
		var errBody apierr.ErrorResponse
		_ = json.NewDecoder(resp.Body).Decode(&errBody)
		if resp.StatusCode >= 500 {
			t.Fatalf("unexpected server error %d: %s", resp.StatusCode, fmt.Sprintf("%+v", errBody))
		}
	}
	return resp.StatusCode, job
}
