package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/vietsales-ai/go-orchestrator/internal/api"
	"github.com/vietsales-ai/go-orchestrator/internal/auth"
	"github.com/vietsales-ai/go-orchestrator/internal/db"
	apierr "github.com/vietsales-ai/go-orchestrator/internal/pkg/errors"
	"github.com/vietsales-ai/go-orchestrator/internal/pkg/storage"
	"github.com/vietsales-ai/go-orchestrator/internal/queue"
	"github.com/vietsales-ai/go-orchestrator/internal/realtime"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
)

type mockKnowledgeSearcher struct {
	hits []repository.KnowledgeChunkHit
}

func (m *mockKnowledgeSearcher) Search(ctx context.Context, req repository.KnowledgeSearchRequest) ([]repository.KnowledgeChunkHit, error) {
	return m.hits, nil
}

func setupSprint3BEnv(t *testing.T, searcher repository.KnowledgeSearcher) (*testEnv, *auth.TokenManager, *storage.MinIOStore) {
	t.Helper()

	appDSN := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	ownerDSN := strings.TrimSpace(os.Getenv("MIGRATION_DATABASE_URL"))
	valkeyURL := strings.TrimSpace(os.Getenv("VALKEY_URL"))
	if appDSN == "" || ownerDSN == "" || valkeyURL == "" {
		t.Skip("DATABASE_URL, MIGRATION_DATABASE_URL, and VALKEY_URL required")
	}

	s3Endpoint := strings.TrimSpace(os.Getenv("S3_ENDPOINT"))
	if s3Endpoint == "" {
		s3Endpoint = "http://localhost:9000"
	}
	s3Bucket := strings.TrimSpace(os.Getenv("S3_BUCKET"))
	if s3Bucket == "" {
		s3Bucket = "vietsales-documents"
	}
	s3Access := strings.TrimSpace(os.Getenv("S3_ACCESS_KEY"))
	if s3Access == "" {
		s3Access = "vietsales_minio"
	}
	s3Secret := strings.TrimSpace(os.Getenv("S3_SECRET_KEY"))
	if s3Secret == "" {
		s3Secret = "vietsales_minio_dev_pass"
	}

	ctx := context.Background()
	appPool, err := db.NewPool(ctx, appDSN)
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	ownerPool, err := db.NewPool(ctx, ownerDSN)
	if err != nil {
		appPool.Close()
		t.Fatalf("owner pool: %v", err)
	}
	redisOpts, err := redis.ParseURL(valkeyURL)
	if err != nil {
		appPool.Close()
		ownerPool.Close()
		t.Fatalf("valkey url: %v", err)
	}
	valkey := redis.NewClient(redisOpts)
	if err := valkey.Ping(ctx).Err(); err != nil {
		appPool.Close()
		ownerPool.Close()
		t.Fatalf("valkey ping: %v", err)
	}

	minioStore, err := storage.NewMinIOStore(storage.MinIOConfig{
		Endpoint:  s3Endpoint,
		Region:    "ap-southeast-1",
		Bucket:    s3Bucket,
		AccessKey: s3Access,
		SecretKey: s3Secret,
		UseSSL:    false,
	})
	if err != nil {
		appPool.Close()
		ownerPool.Close()
		_ = valkey.Close()
		t.Fatalf("minio init: %v", err)
	}

	tokens := auth.NewTokenManager("test_jwt_secret_key_for_vietsales_ai_sprint3b_32b", 15*time.Minute, 24*time.Hour)
	hub := realtime.NewHub(valkey)
	router := api.NewRouter(api.RouterDeps{
		Pool:              appPool,
		Valkey:            valkey,
		TokenManager:      tokens,
		Logger:            slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Hub:               hub,
		ObjectStore:       minioStore,
		KnowledgeSearcher: searcher,
	})

	srv := httptest.NewServer(router)
	t.Cleanup(func() {
		srv.Close()
		_ = valkey.Close()
		appPool.Close()
		ownerPool.Close()
	})

	return &testEnv{
		appPool:   appPool,
		ownerPool: ownerPool,
		valkey:    valkey,
		server:    srv,
	}, tokens, minioStore
}

func TestToolGatewaySecurityLimitsAndAll8Tools(t *testing.T) {
	searcher := &mockKnowledgeSearcher{}
	env, tokens, _ := setupSprint3BEnv(t, searcher)
	ctx := context.Background()

	suffix := uuid.NewString()[:8]
	tenantID := uuid.New()
	slug := "tg-" + suffix
	adminEmail := "tg-admin-" + suffix + "@test.vn"
	password := "ToolPass!2026"

	seedTenantAndUsers(t, ctx, env.ownerPool, tenantID, "Tool Tenant "+suffix, slug, "Consent Tool", []seedUserSpec{
		{email: adminEmail, fullName: "Tool Admin", role: "admin", password: password},
	})
	t.Cleanup(func() {
		cleanupTenantAndUsers(env.ownerPool, tenantID, []string{adminEmail})
	})

	_, adminAuth := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{
		"email":    adminEmail,
		"password": password,
	})

	_, wh1 := doJSONRequest[repository.Warehouse](t, http.MethodPost, env.server.URL+"/api/v1/warehouses", adminAuth.AccessToken, map[string]any{"code": "KHO-TD", "name": "Kho Thủ Đức"})
	_, wh2 := doJSONRequest[repository.Warehouse](t, http.MethodPost, env.server.URL+"/api/v1/warehouses", adminAuth.AccessToken, map[string]any{"code": "KHO-HN", "name": "Kho Hà Nội"})
	_, prod := doJSONRequest[repository.Product](t, http.MethodPost, env.server.URL+"/api/v1/products", adminAuth.AccessToken, map[string]any{
		"name":      "Bàn ăn gỗ sồi Nordic",
		"room_type": "dining_room",
		"style":     "Nordic",
		"status":    "active",
	})

	var variantIDs []uuid.UUID
	for i := 1; i <= 6; i++ {
		_, v := doJSONRequest[repository.ProductVariant](t, http.MethodPost, env.server.URL+"/api/v1/products/"+prod.ID.String()+"/variants", adminAuth.AccessToken, map[string]any{
			"sku":        fmt.Sprintf("TABLE-TG-%d-%s", i, suffix),
			"width_mm":   1600 + i*100,
			"height_mm":  750,
			"depth_mm":   900,
			"price":      int64(15000000 + i*1000000),
			"valid_from": "2026-01-01T00:00:00Z",
		})
		variantIDs = append(variantIDs, v.ID)
		_, _ = doJSONRequest[repository.InventoryRecord](t, http.MethodPut, env.server.URL+"/api/v1/inventory", adminAuth.AccessToken, map[string]any{
			"variant_id": v.ID, "warehouse_id": wh1.ID, "quantity": i,
		})
		_, _ = doJSONRequest[repository.InventoryRecord](t, http.MethodPut, env.server.URL+"/api/v1/inventory", adminAuth.AccessToken, map[string]any{
			"variant_id": v.ID, "warehouse_id": wh2.ID, "quantity": 2,
		})
	}

	approvedDocID := uuid.New()
	unapprovedDocID := uuid.New()
	if _, err := env.ownerPool.Exec(ctx, `
		INSERT INTO public.knowledge_documents (id, tenant_id, title, category, file_key, file_sha256, version, status, chunk_count)
		VALUES ($1, $2, 'Chính sách bảo hành 2026', 'warranty', 'k1.pdf', 'sha1', 2, 'approved', 5),
		       ($3, $2, 'Tài liệu nháp chưa duyệt', 'warranty', 'k2.pdf', 'sha2', 1, 'pending_review', 3)
	`, approvedDocID, tenantID, unapprovedDocID); err != nil {
		t.Fatalf("seed knowledge docs: %v", err)
	}
	searcher.hits = []repository.KnowledgeChunkHit{
		{DocumentID: unapprovedDocID, Title: "Draft", Version: 1, ChunkIndex: 0, Score: 0.99, Content: "Unapproved draft leak"},
		{DocumentID: approvedDocID, Title: "Outdated Title", Version: 1, ChunkIndex: 1, Score: 0.91, Content: "Bảo hành khung gỗ 5 năm"},
	}

	_, sess1 := doJSONRequestWithHeaders[widgetSessionResp](t, http.MethodPost, env.server.URL+"/api/v1/widget/sessions",
		map[string]string{"Origin": "https://example.vn"}, map[string]any{"tenant_slug": slug, "widget_session_id": "ws_tg1_" + suffix})
	_, sess2 := doJSONRequestWithHeaders[widgetSessionResp](t, http.MethodPost, env.server.URL+"/api/v1/widget/sessions",
		map[string]string{"Origin": "https://example.vn"}, map[string]any{"tenant_slug": slug, "widget_session_id": "ws_tg2_" + suffix})

	toolRepo := repository.NewToolGatewayRepository(env.appPool)
	run1, err := toolRepo.CreateAgentRun(ctx, tenantID, sess1.ConversationID, "test-model", "v1.0")
	if err != nil {
		t.Fatalf("create run1: %v", err)
	}
	runToken1, err := tokens.GenerateRunToken(run1.ID, tenantID, sess1.ConversationID, nil, 60*time.Second)
	if err != nil {
		t.Fatalf("sign runToken1: %v", err)
	}

	forbidSt, forbidErr := doJSONRequestWithHeaders[apierr.ErrorResponse](t, http.MethodPost, env.server.URL+"/internal/v1/tools/search_products",
		map[string]string{"Authorization": "Bearer " + runToken1},
		map[string]any{"tenant_id": tenantID.String(), "query": "ban an"})
	if forbidSt != http.StatusBadRequest || forbidErr.Code != "FORBIDDEN_TOOL_ARGUMENT" {
		t.Fatalf("expected 400 FORBIDDEN_TOOL_ARGUMENT for tenant_id, got %d %+v", forbidSt, forbidErr)
	}

	forbidConvSt, forbidConvErr := doJSONRequestWithHeaders[apierr.ErrorResponse](t, http.MethodPost, env.server.URL+"/internal/v1/tools/update_lead",
		map[string]string{"Authorization": "Bearer " + runToken1},
		map[string]any{"conversation_id": sess2.ConversationID.String(), "idempotency_key": "idem-forbid-01"})
	if forbidConvSt != http.StatusBadRequest || forbidConvErr.Code != "FORBIDDEN_TOOL_ARGUMENT" {
		t.Fatalf("expected 400 FORBIDDEN_TOOL_ARGUMENT for conversation_id, got %d %+v", forbidConvSt, forbidConvErr)
	}

	spSt, spOut := doJSONRequestWithHeaders[repository.SearchProductsToolOutput](t, http.MethodPost, env.server.URL+"/internal/v1/tools/search_products",
		map[string]string{"Authorization": "Bearer " + runToken1},
		map[string]any{"query": "ban an go soi", "width_mm_max": 2200, "budget_max": 25000000, "limit": 5})
	if spSt != http.StatusOK || spOut.TotalMatched != 6 || len(spOut.Variants) != 5 {
		t.Fatalf("expected max 5 variants from 6 matched, got status=%d total=%d len=%d", spSt, spOut.TotalMatched, len(spOut.Variants))
	}

	detSt, detOut := doJSONRequestWithHeaders[repository.GetProductDetailToolOutput](t, http.MethodPost, env.server.URL+"/internal/v1/tools/get_product_detail",
		map[string]string{"Authorization": "Bearer " + runToken1},
		map[string]any{"product_id": prod.ID})
	if detSt != http.StatusOK || detOut.ProductID != prod.ID || len(detOut.Variants) != 6 {
		t.Fatalf("expected 200 get_product_detail with 6 variants, got %d %+v", detSt, detOut)
	}

	prSt, prOut := doJSONRequestWithHeaders[repository.GetProductPriceToolOutput](t, http.MethodPost, env.server.URL+"/internal/v1/tools/get_product_price",
		map[string]string{"Authorization": "Bearer " + runToken1},
		map[string]any{"variant_ids": []uuid.UUID{variantIDs[0]}})
	if prSt != http.StatusOK || len(prOut.Prices) != 1 || prOut.Prices[0].PriceVND != 16000000 {
		t.Fatalf("expected exact VND price 16000000, got %d %+v", prSt, prOut)
	}

	invSt, invOut := doJSONRequestWithHeaders[repository.CheckInventoryToolOutput](t, http.MethodPost, env.server.URL+"/internal/v1/tools/check_inventory",
		map[string]string{"Authorization": "Bearer " + runToken1},
		map[string]any{"variant_ids": []uuid.UUID{variantIDs[0]}})
	if invSt != http.StatusOK || len(invOut.Items) != 1 || invOut.Items[0].TotalQuantity != 3 || len(invOut.Items[0].Warehouses) != 2 {
		t.Fatalf("expected total_quantity=3 across 2 warehouses, got %d %+v", invSt, invOut)
	}

	kbSt, kbOut := doJSONRequestWithHeaders[struct {
		Chunks []repository.KnowledgeChunkHit `json:"chunks"`
	}](t, http.MethodPost, env.server.URL+"/internal/v1/tools/search_knowledge",
		map[string]string{"Authorization": "Bearer " + runToken1},
		map[string]any{"query": "chính sách bảo hành", "category": "warranty", "top_k": 5})
	if kbSt != http.StatusOK || len(kbOut.Chunks) != 1 || kbOut.Chunks[0].DocumentID != approvedDocID || kbOut.Chunks[0].Version != 2 {
		t.Fatalf("expected only approved doc v2 returned, got %d %+v", kbSt, kbOut.Chunks)
	}

	sixthSt, sixthErr := doJSONRequestWithHeaders[apierr.ErrorResponse](t, http.MethodPost, env.server.URL+"/internal/v1/tools/search_products",
		map[string]string{"Authorization": "Bearer " + runToken1},
		map[string]any{"query": "ban an"})
	if sixthSt != http.StatusTooManyRequests || sixthErr.Code != "TOOL_LIMIT_EXCEEDED" {
		t.Fatalf("expected 429 TOOL_LIMIT_EXCEEDED on 6th tool call, got %d %+v", sixthSt, sixthErr)
	}

	run2, err := toolRepo.CreateAgentRun(ctx, tenantID, sess1.ConversationID, "test-model", "v1.0")
	if err != nil {
		t.Fatalf("create run2: %v", err)
	}
	runToken2, _ := tokens.GenerateRunToken(run2.ID, tenantID, sess1.ConversationID, nil, 60*time.Second)

	noConsentSt, noConsentOut := doJSONRequestWithHeaders[map[string]any](t, http.MethodPost, env.server.URL+"/internal/v1/tools/create_lead",
		map[string]string{"Authorization": "Bearer " + runToken2},
		map[string]any{"idempotency_key": "idem-noconsent-01", "interest": "Bàn ăn 6 ghế"})
	if noConsentSt != http.StatusOK || noConsentOut["status"] != "rejected" || noConsentOut["error_code"] != "CONSENT_REQUIRED" {
		t.Fatalf("expected structured CONSENT_REQUIRED rejection, got %d %+v", noConsentSt, noConsentOut)
	}

	_, _ = doJSONRequestWithHeaders[widgetConsentResp](t, http.MethodPost, env.server.URL+"/api/v1/widget/consent",
		map[string]string{"Origin": "https://example.vn", "Authorization": "Bearer " + sess1.SessionToken},
		map[string]any{"accepted": true, "name": "Lê Minh Quân", "phone": "0908888777"})

	leadSt, leadOut := doJSONRequestWithHeaders[map[string]any](t, http.MethodPost, env.server.URL+"/internal/v1/tools/create_lead",
		map[string]string{"Authorization": "Bearer " + runToken2},
		map[string]any{
			"idempotency_key": "idem-create-lead-01",
			"interest":        "Bàn ăn gỗ sồi Nordic",
			"budget":          20000000,
			"score":           80,
			"score_reason":    []string{"Ngân sách khớp (+40)"},
		})
	if leadSt != http.StatusOK || leadOut["status"] != "created" {
		t.Fatalf("expected create_lead status=created, got %d %+v", leadSt, leadOut)
	}

	replaySt, replayOut := doJSONRequestWithHeaders[map[string]any](t, http.MethodPost, env.server.URL+"/internal/v1/tools/create_lead",
		map[string]string{"Authorization": "Bearer " + runToken2},
		map[string]any{"idempotency_key": "idem-create-lead-01", "interest": "Bàn ăn gỗ sồi Nordic"})
	if replaySt != http.StatusOK || replayOut["status"] != "idempotent_replay" || replayOut["lead_id"] != leadOut["lead_id"] {
		t.Fatalf("expected idempotent_replay returning same lead_id, got %d %+v", replaySt, replayOut)
	}

	updSt, updOut := doJSONRequestWithHeaders[map[string]any](t, http.MethodPost, env.server.URL+"/internal/v1/tools/update_lead",
		map[string]string{"Authorization": "Bearer " + runToken2},
		map[string]any{"idempotency_key": "idem-upd-lead-01", "status": "showroom_visit", "score": 92})
	if updSt != http.StatusOK || updOut["lead_status"] != "showroom_visit" {
		t.Fatalf("expected update_lead showroom_visit, got %d %+v", updSt, updOut)
	}

	runOtherConv, _ := toolRepo.CreateAgentRun(ctx, tenantID, sess2.ConversationID, "test-model", "v1.0")
	runTokenOther, _ := tokens.GenerateRunToken(runOtherConv.ID, tenantID, sess2.ConversationID, nil, 60*time.Second)
	otherUpdSt, _ := doJSONRequestWithHeaders[apierr.ErrorResponse](t, http.MethodPost, env.server.URL+"/internal/v1/tools/update_lead",
		map[string]string{"Authorization": "Bearer " + runTokenOther},
		map[string]any{"idempotency_key": "idem-other-conv-01", "score": 10})
	if otherUpdSt != http.StatusNotFound {
		t.Fatalf("expected update_lead in conversation 2 to be blocked from modifying conversation 1 lead (404), got %d", otherUpdSt)
	}

	hoSt, hoOut := doJSONRequestWithHeaders[map[string]any](t, http.MethodPost, env.server.URL+"/internal/v1/tools/request_handoff",
		map[string]string{"Authorization": "Bearer " + runToken2},
		map[string]any{"idempotency_key": "idem-handoff-01", "reason": "complex_customization", "summary": "Khách cần đặt đóng bàn 3m2"})
	if hoSt != http.StatusOK || hoOut["conversation_status"] != "waiting_human" {
		t.Fatalf("expected request_handoff waiting_human, got %d %+v", hoSt, hoOut)
	}
}

func TestKnowledgeBaseMinIOStreamsRBACAndRLS(t *testing.T) {
	env, _, minioStore := setupSprint3BEnv(t, nil)
	ctx := context.Background()

	suffix := uuid.NewString()[:8]
	tenantAID := uuid.New()
	tenantBID := uuid.New()
	adminAEmail := "kb-admin-a-" + suffix + "@test.vn"
	salesAEmail := "kb-sales-a-" + suffix + "@test.vn"
	adminBEmail := "kb-admin-b-" + suffix + "@test.vn"
	password := "KBPass!2026"

	seedTenantAndUsers(t, ctx, env.ownerPool, tenantAID, "KB Tenant A "+suffix, "kb-a-"+suffix, "Consent A", []seedUserSpec{
		{email: adminAEmail, fullName: "KB Admin A", role: "admin", password: password},
		{email: salesAEmail, fullName: "KB Sales A", role: "sales", password: password},
	})
	seedTenantAndUsers(t, ctx, env.ownerPool, tenantBID, "KB Tenant B "+suffix, "kb-b-"+suffix, "Consent B", []seedUserSpec{
		{email: adminBEmail, fullName: "KB Admin B", role: "admin", password: password},
	})
	t.Cleanup(func() {
		cleanupTenantAndUsers(env.ownerPool, tenantAID, []string{adminAEmail, salesAEmail})
		cleanupTenantAndUsers(env.ownerPool, tenantBID, []string{adminBEmail})
	})

	_, authAdminA := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{"email": adminAEmail, "password": password})
	_, authSalesA := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{"email": salesAEmail, "password": password})
	_, authAdminB := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{"email": adminBEmail, "password": password})

	pdfBytes := []byte("%PDF-1.4\nVietSales AI Warranty Policy 2026 " + suffix + "\n%%EOF")

	salesUploadSt, _ := uploadKnowledgeFile(t, env.server.URL+"/api/v1/knowledge/documents", authSalesA.AccessToken, "policy.pdf", "Chính sách bảo hành", "warranty", pdfBytes)
	if salesUploadSt != http.StatusForbidden {
		t.Fatalf("expected 403 for sales uploading knowledge doc, got %d", salesUploadSt)
	}

	uploadSt, doc := uploadKnowledgeFile(t, env.server.URL+"/api/v1/knowledge/documents", authAdminA.AccessToken, "warranty_2026.pdf", "Chính sách bảo hành 2026", "warranty", pdfBytes)
	if uploadSt != http.StatusAccepted || doc.Status != "indexing" || doc.FileSHA256 == "" {
		t.Fatalf("expected 202 indexing document, got %d %+v", uploadSt, doc)
	}
	t.Cleanup(func() {
		_ = minioStore.DeleteObject(context.Background(), doc.FileKey)
		_ = minioStore.DeleteObject(context.Background(), fmt.Sprintf("%s/%s/v%d/chunks_preview.json", tenantAID.String(), doc.ID.String(), doc.Version))
	})

	storedBytes, err := minioStore.GetObject(ctx, doc.FileKey)
	if err != nil || !bytes.Equal(storedBytes, pdfBytes) {
		t.Fatalf("expected uploaded PDF in MinIO matching bytes, err=%v", err)
	}

	assertStreamEventExists(t, ctx, env.valkey, queue.EventKBIngest, doc.ID, "")

	previewKey := fmt.Sprintf("%s/%s/v%d/chunks_preview.json", tenantAID.String(), doc.ID.String(), doc.Version)
	if err := minioStore.PutObject(ctx, previewKey, "application/json", []byte(`[{"chunk_index":0,"heading":"Bảo hành","content":"Bảo hành 5 năm khung gỗ"}]`)); err != nil {
		t.Fatalf("put preview json: %v", err)
	}
	if _, err := env.ownerPool.Exec(ctx, `UPDATE public.knowledge_documents SET status = 'pending_review', chunk_count = 1 WHERE id = $1`, doc.ID); err != nil {
		t.Fatalf("transition to pending_review: %v", err)
	}

	getSt, detail := doJSONRequest[struct {
		repository.KnowledgeDocument
		ChunkPreviews []map[string]any `json:"chunk_previews"`
	}](t, http.MethodGet, env.server.URL+"/api/v1/knowledge/documents/"+doc.ID.String(), authSalesA.AccessToken, nil)
	if getSt != http.StatusOK || len(detail.ChunkPreviews) != 1 {
		t.Fatalf("expected sales GET /knowledge/documents/{id} 200 with 1 preview chunk, got %d %+v", getSt, detail)
	}

	if st, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodPost, env.server.URL+"/api/v1/knowledge/documents/"+doc.ID.String()+"/approve", authSalesA.AccessToken, nil); st != http.StatusForbidden {
		t.Fatalf("expected 403 for sales approving doc, got %d", st)
	}
	if st, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodGet, env.server.URL+"/api/v1/knowledge/documents/"+doc.ID.String(), authAdminB.AccessToken, nil); st != http.StatusNotFound {
		t.Fatalf("RLS leak: expected 404 for Tenant B reading Tenant A doc, got %d", st)
	}
	if st, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodPost, env.server.URL+"/api/v1/knowledge/documents/"+doc.ID.String()+"/approve", authAdminB.AccessToken, nil); st != http.StatusNotFound {
		t.Fatalf("RLS leak: expected 404 for Tenant B approving Tenant A doc, got %d", st)
	}

	approveSt, approved := doJSONRequest[repository.KnowledgeDocument](t, http.MethodPost, env.server.URL+"/api/v1/knowledge/documents/"+doc.ID.String()+"/approve", authAdminA.AccessToken, nil)
	if approveSt != http.StatusOK || approved.Status != "approved" || approved.ApprovedBy == nil || approved.ApprovedAt == nil {
		t.Fatalf("expected 200 approved document, got %d %+v", approveSt, approved)
	}
	assertStreamEventExists(t, ctx, env.valkey, queue.EventKBUpsert, doc.ID, doc.ID.String()+"#")

	if st, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodDelete, env.server.URL+"/api/v1/knowledge/documents/"+doc.ID.String(), authSalesA.AccessToken, nil); st != http.StatusForbidden {
		t.Fatalf("expected 403 for sales deleting doc, got %d", st)
	}
	delSt, _ := doJSONRequest[map[string]any](t, http.MethodDelete, env.server.URL+"/api/v1/knowledge/documents/"+doc.ID.String(), authAdminA.AccessToken, nil)
	if delSt != http.StatusNoContent {
		t.Fatalf("expected 204 delete document, got %d", delSt)
	}
	assertStreamEventExists(t, ctx, env.valkey, queue.EventKBDelete, doc.ID, doc.ID.String()+"#")
}

func uploadKnowledgeFile(t *testing.T, endpoint, bearerToken, fileName, title, category string, content []byte) (int, repository.KnowledgeDocument) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", fileName)
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	_, _ = part.Write(content)
	_ = writer.WriteField("title", title)
	_ = writer.WriteField("category", category)
	_ = writer.Close()

	req, err := http.NewRequest(http.MethodPost, endpoint, &body)
	if err != nil {
		t.Fatalf("new upload request: %v", err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+bearerToken)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do upload request: %v", err)
	}
	defer resp.Body.Close()

	var doc repository.KnowledgeDocument
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
			t.Fatalf("decode upload response: %v", err)
		}
	}
	return resp.StatusCode, doc
}

func assertStreamEventExists(t *testing.T, ctx context.Context, valkey *redis.Client, eventType string, docID uuid.UUID, expectedPrefix string) {
	t.Helper()
	entries, err := valkey.XRevRangeN(ctx, queue.KBStreamName, "+", "-", 50).Result()
	if err != nil {
		t.Fatalf("xrevrange kb stream: %v", err)
	}
	for _, entry := range entries {
		if entry.Values["event_type"] == eventType && entry.Values["document_id"] == docID.String() {
			if expectedPrefix != "" {
				var evt queue.KBEvent
				if raw, ok := entry.Values["payload"].(string); ok {
					_ = json.Unmarshal([]byte(raw), &evt)
				}
				if evt.VectorPrefix != expectedPrefix {
					t.Fatalf("expected vector_prefix=%q, got %q", expectedPrefix, evt.VectorPrefix)
				}
			}
			return
		}
	}
	t.Fatalf("expected %s event for document %s in stream %s", eventType, docID, queue.KBStreamName)
}
