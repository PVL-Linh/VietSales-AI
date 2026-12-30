package tests

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/vietsales-ai/go-orchestrator/internal/api"
	"github.com/vietsales-ai/go-orchestrator/internal/auth"
	"github.com/vietsales-ai/go-orchestrator/internal/db"
	"github.com/vietsales-ai/go-orchestrator/internal/orchestrator"
	apierr "github.com/vietsales-ai/go-orchestrator/internal/pkg/errors"
	"github.com/vietsales-ai/go-orchestrator/internal/pkg/storage"
	"github.com/vietsales-ai/go-orchestrator/internal/realtime"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
)

func TestInternalIngestionStatusCallbackAuthAndUpdate(t *testing.T) {
	appDSN := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	ownerDSN := strings.TrimSpace(os.Getenv("MIGRATION_DATABASE_URL"))
	valkeyURL := strings.TrimSpace(os.Getenv("VALKEY_URL"))
	if appDSN == "" || ownerDSN == "" || valkeyURL == "" {
		t.Skip("DATABASE_URL, MIGRATION_DATABASE_URL, and VALKEY_URL required")
	}

	ctx := context.Background()
	appPool, err := db.NewPool(ctx, appDSN)
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	ownerPool, err := db.NewPool(ctx, ownerDSN)
	if err != nil {
		t.Fatalf("owner pool: %v", err)
	}
	redisOpts, _ := redis.ParseURL(valkeyURL)
	valkey := redis.NewClient(redisOpts)
	t.Cleanup(func() {
		_ = valkey.Close()
		appPool.Close()
		ownerPool.Close()
	})

	secret := "cb-internal-secret-32-bytes-minimum"
	tokens := auth.NewTokenManager("test_jwt_secret_key_for_vietsales_ai_cb_32bytes", 15*time.Minute, 24*time.Hour)
	router := api.NewRouter(api.RouterDeps{
		Pool:                  appPool,
		Valkey:                valkey,
		TokenManager:          tokens,
		Logger:                slog.New(slog.NewJSONHandler(io.Discard, nil)),
		InternalServiceSecret: secret,
	})
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)

	suffix := uuid.NewString()[:8]
	tenantID := uuid.New()
	adminEmail := "cb-admin-" + suffix + "@test.vn"
	seedTenantAndUsers(t, ctx, ownerPool, tenantID, "CB Tenant "+suffix, "cb-"+suffix, "Consent", []seedUserSpec{
		{email: adminEmail, fullName: "CB Admin", role: "admin", password: "CBPassword!2026"},
	})
	t.Cleanup(func() {
		cleanupTenantAndUsers(ownerPool, tenantID, []string{adminEmail})
	})

	docID := uuid.New()
	if _, err := ownerPool.Exec(ctx, `
		INSERT INTO public.knowledge_documents (id, tenant_id, title, category, file_key, file_sha256, version, status, chunk_count)
		VALUES ($1, $2, 'Policy Callback Test', 'warranty', 'k.docx', 'sha', 1, 'indexing', 0)
	`, docID, tenantID); err != nil {
		t.Fatalf("seed doc: %v", err)
	}

	unauthSt, _ := doJSONRequestWithHeaders[apierr.ErrorResponse](
		t, http.MethodPatch, srv.URL+"/internal/v1/knowledge/documents/"+docID.String()+"/ingestion-status",
		map[string]string{"X-Internal-Service-Token": "wrong-token"},
		map[string]any{"tenant_id": tenantID, "status": "pending_review", "chunk_count": 4},
	)
	if unauthSt != http.StatusUnauthorized {
		t.Fatalf("expected 401 with wrong X-Internal-Service-Token, got %d", unauthSt)
	}

	okSt, updated := doJSONRequestWithHeaders[repository.KnowledgeDocument](
		t, http.MethodPatch, srv.URL+"/internal/v1/knowledge/documents/"+docID.String()+"/ingestion-status",
		map[string]string{"X-Internal-Service-Token": secret},
		map[string]any{
			"tenant_id":   tenantID,
			"status":      "pending_review",
			"chunk_count": 4,
			"preview_key": tenantID.String() + "/" + docID.String() + "/v1/preview.json",
		},
	)
	if okSt != http.StatusOK || updated.Status != "pending_review" || updated.ChunkCount != 4 {
		t.Fatalf("expected 200 pending_review chunk_count=4, got %d %+v", okSt, updated)
	}
}

func TestCrossServiceGoPythonLiveE2E(t *testing.T) {
	pythonURL := strings.TrimSpace(os.Getenv("PYTHON_AI_E2E_URL"))
	if pythonURL == "" {
		t.Skip("PYTHON_AI_E2E_URL not set; skipping live cross-service Go<->Python E2E test")
	}

	appDSN := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	ownerDSN := strings.TrimSpace(os.Getenv("MIGRATION_DATABASE_URL"))
	valkeyURL := strings.TrimSpace(os.Getenv("VALKEY_URL"))
	internalSecret := strings.TrimSpace(os.Getenv("INTERNAL_SERVICE_SECRET"))
	if internalSecret == "" {
		internalSecret = "e2e-internal-service-secret-32-bytes"
	}

	ctx := context.Background()
	appPool, err := db.NewPool(ctx, appDSN)
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	ownerPool, err := db.NewPool(ctx, ownerDSN)
	if err != nil {
		t.Fatalf("owner pool: %v", err)
	}
	redisOpts, err := redis.ParseURL(valkeyURL)
	if err != nil {
		t.Fatalf("valkey url: %v", err)
	}
	valkey := redis.NewClient(redisOpts)

	minioStore, err := storage.NewMinIOStore(storage.MinIOConfig{
		Endpoint:  "http://localhost:9000",
		Region:    "ap-southeast-1",
		Bucket:    "vietsales-documents",
		AccessKey: "vietsales_minio",
		SecretKey: "vietsales_minio_dev_pass",
		UseSSL:    false,
	})
	if err != nil {
		t.Fatalf("minio init: %v", err)
	}

	tokens := auth.NewTokenManager("test_jwt_secret_key_for_vietsales_ai_e2e_32bytes", 15*time.Minute, 24*time.Hour)
	hub := realtime.NewHub(valkey)
	toolRepo := repository.NewToolGatewayRepository(appPool)
	convRepo := repository.NewConversationRepository(appPool)
	kbSearcher := repository.NewHTTPKnowledgeSearcher(pythonURL, internalSecret)

	var srv *httptest.Server
	dynamicClient := mockAgentClientFunc(func(ctx context.Context, req orchestrator.AgentClientRequest) (*orchestrator.AgentClientResult, error) {
		httpClient := orchestrator.NewHTTPAgentClient(pythonURL, srv.URL, internalSecret)
		return httpClient.RunAgent(ctx, req)
	})
	agentOrch := orchestrator.NewAgentOrchestrator(toolRepo, convRepo, tokens, valkey, hub, dynamicClient)

	router := api.NewRouter(api.RouterDeps{
		Pool:                  appPool,
		Valkey:                valkey,
		TokenManager:          tokens,
		Logger:                slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Hub:                   hub,
		Orchestrator:          agentOrch,
		ObjectStore:           minioStore,
		KnowledgeSearcher:     kbSearcher,
		InternalServiceSecret: internalSecret,
	})

	goListenAddr := strings.TrimSpace(os.Getenv("GO_E2E_LISTEN_ADDR"))
	if goListenAddr != "" {
		srv = httptest.NewUnstartedServer(router)
		srv.Listener.Close()
		ln, lErr := listenTCP(goListenAddr)
		if lErr != nil {
			t.Fatalf("listen %s: %v", goListenAddr, lErr)
		}
		srv.Listener = ln
		srv.Start()
	} else {
		srv = httptest.NewServer(router)
	}
	t.Cleanup(func() {
		srv.Close()
		_ = valkey.Close()
		appPool.Close()
		ownerPool.Close()
	})

	suffix := uuid.NewString()[:8]
	tenantID := uuid.New()
	slug := "e2e-" + suffix
	adminEmail := "e2e-admin-" + suffix + "@test.vn"
	password := "E2EPass!2026"

	seedTenantAndUsers(t, ctx, ownerPool, tenantID, "E2E Tenant "+suffix, slug, "Consent E2E", []seedUserSpec{
		{email: adminEmail, fullName: "E2E Admin", role: "admin", password: password},
	})
	t.Cleanup(func() {
		cleanupTenantAndUsers(ownerPool, tenantID, []string{adminEmail})
	})

	_, adminAuth := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, srv.URL+"/api/v1/auth/login", "", map[string]string{
		"email":    adminEmail,
		"password": password,
	})
	_, wh := doJSONRequest[repository.Warehouse](t, http.MethodPost, srv.URL+"/api/v1/warehouses", adminAuth.AccessToken, map[string]any{
		"code": "KHO-TD",
		"name": "Kho Thủ Đức",
	})
	_, prod := doJSONRequest[repository.Product](t, http.MethodPost, srv.URL+"/api/v1/products", adminAuth.AccessToken, map[string]any{
		"name":      "Oslo L-Shaped Sofa",
		"room_type": "living_room",
		"style":     "Scandinavian Modern",
		"status":    "active",
	})
	_, variant := doJSONRequest[repository.ProductVariant](t, http.MethodPost, srv.URL+"/api/v1/products/"+prod.ID.String()+"/variants", adminAuth.AccessToken, map[string]any{
		"sku":        "SOFA-OSLO-E2E",
		"width_mm":   2800,
		"height_mm":  850,
		"depth_mm":   1750,
		"price":      38500000,
		"valid_from": "2026-01-01T00:00:00Z",
	})
	_, _ = doJSONRequest[repository.InventoryRecord](t, http.MethodPut, srv.URL+"/api/v1/inventory", adminAuth.AccessToken, map[string]any{
		"variant_id":   variant.ID,
		"warehouse_id": wh.ID,
		"quantity":     7,
	})

	_, sess := doJSONRequestWithHeaders[widgetSessionResp](t, http.MethodPost, srv.URL+"/api/v1/widget/sessions",
		map[string]string{"Origin": "https://example.vn"}, map[string]any{"tenant_slug": slug})

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/v1/widget/ws?token=" + sess.SessionToken
	dialCtx, dialCancel := context.WithTimeout(ctx, 10*time.Second)
	defer dialCancel()
	widgetConn, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": []string{"https://example.vn"}},
	})
	if err != nil {
		t.Fatalf("dial widget ws: %v", err)
	}
	defer func() {
		_ = widgetConn.Close(websocket.StatusNormalClosure, "")
	}()

	if err := widgetConn.Write(dialCtx, websocket.MessageText, []byte(`{"type":"message.send","client_msg_id":"e2e-msg-0001","content":"Sofa Oslo giá bao nhiêu và còn bao nhiêu bộ?"}`)); err != nil {
		t.Fatalf("write ws message: %v", err)
	}

	var aiEvent map[string]any
	for i := 0; i < 10; i++ {
		ev := readWSJSON(t, widgetConn)
		if ev["type"] == "message.completed" && ev["sender_type"] == "ai" {
			aiEvent = ev
			break
		}
	}
	if aiEvent == nil {
		t.Fatalf("did not receive grounded AI reply on widget websocket")
	}
	aiText, _ := aiEvent["content"].(string)
	if !strings.Contains(aiText, "38.500.000") || !strings.Contains(aiText, "7") {
		t.Fatalf("expected grounded price 38.500.000 and stock 7 in AI reply, got %q", aiText)
	}

	if err := widgetConn.Write(dialCtx, websocket.MessageText, []byte(`{"type":"message.send","client_msg_id":"e2e-msg-0002","content":"[HALLUCINATE_PRICE_ONCE] Sofa Oslo giá bao nhiêu?"}`)); err != nil {
		t.Fatalf("write hallucinate message: %v", err)
	}
	var retriedEvent map[string]any
	for i := 0; i < 10; i++ {
		ev := readWSJSON(t, widgetConn)
		if ev["type"] == "message.completed" && ev["sender_type"] == "ai" {
			retriedEvent = ev
			break
		}
	}
	if retriedEvent == nil || !strings.Contains(retriedEvent["content"].(string), "38.500.000") {
		t.Fatalf("expected Go verifier retry to correct Python hallucinated price, got %+v", retriedEvent)
	}

	docxBytes := buildMinimalDOCXBytes(t, "Bao hanh khung go soi 5 nam va mien phi van chuyen noi thanh TP HCM cho don tu 15 trieu VND.")
	upSt, kbDoc := uploadKnowledgeFile(t, srv.URL+"/api/v1/knowledge/documents", adminAuth.AccessToken, "warranty_e2e.docx", "Chính sách bảo hành E2E", "warranty", docxBytes)
	if upSt != http.StatusAccepted {
		t.Fatalf("expected 202 kb upload, got %d", upSt)
	}
	t.Cleanup(func() {
		_ = minioStore.DeleteObject(context.Background(), kbDoc.FileKey)
		_ = minioStore.DeleteObject(context.Background(), tenantID.String()+"/"+kbDoc.ID.String()+"/v1/preview.json")
	})

	deadline := time.Now().Add(12 * time.Second)
	var latestDoc repository.KnowledgeDocument
	for time.Now().Before(deadline) {
		st, d := doJSONRequest[repository.KnowledgeDocument](t, http.MethodGet, srv.URL+"/api/v1/knowledge/documents/"+kbDoc.ID.String(), adminAuth.AccessToken, nil)
		if st == http.StatusOK && d.Status == "pending_review" {
			latestDoc = d
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if latestDoc.Status != "pending_review" || latestDoc.ChunkCount < 1 {
		t.Fatalf("expected Python ingestion worker to transition doc to pending_review with chunk_count>=1, got %+v", latestDoc)
	}

	appSt, appDoc := doJSONRequest[repository.KnowledgeDocument](t, http.MethodPost, srv.URL+"/api/v1/knowledge/documents/"+kbDoc.ID.String()+"/approve", adminAuth.AccessToken, nil)
	if appSt != http.StatusOK || appDoc.Status != "approved" {
		t.Fatalf("expected 200 approved doc, got %d %+v", appSt, appDoc)
	}

	var foundChunks []repository.KnowledgeChunkHit
	searchDeadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(searchDeadline) {
		kbRun, err := toolRepo.CreateAgentRun(ctx, tenantID, sess.ConversationID, "e2e-model", "v1.0")
		if err != nil {
			t.Fatalf("create kb run: %v", err)
		}
		kbRunToken, err := tokens.GenerateRunToken(kbRun.ID, tenantID, sess.ConversationID, nil, 60*time.Second)
		if err != nil {
			t.Fatalf("sign kb run token: %v", err)
		}
		st, res := doJSONRequestWithHeaders[struct {
			Chunks []repository.KnowledgeChunkHit `json:"chunks"`
		}](
			t, http.MethodPost, srv.URL+"/internal/v1/tools/search_knowledge",
			map[string]string{"Authorization": "Bearer " + kbRunToken},
			map[string]any{"query": "bao hanh khung go soi 5 nam", "top_k": 3},
		)
		if st == http.StatusOK && len(res.Chunks) > 0 {
			foundChunks = res.Chunks
			break
		}
		time.Sleep(400 * time.Millisecond)
	}
	if len(foundChunks) == 0 || foundChunks[0].DocumentID != kbDoc.ID {
		t.Fatalf("expected Go search_knowledge via Python VectorStore to return approved chunk for %s, got %+v", kbDoc.ID, foundChunks)
	}
}

func buildMinimalDOCXBytes(t *testing.T, paragraph string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	files := map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
  <Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
  <Default Extension="xml" ContentType="application/xml"/>
  <Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>
</Types>`,
		"_rels/.rels": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>
</Relationships>`,
		"word/document.xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>
    <w:p><w:r><w:t>` + paragraph + `</w:t></w:r></w:p>
  </w:body>
</w:document>`,
	}
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create zip entry %s: %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("write zip entry %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close docx zip: %v", err)
	}
	return buf.Bytes()
}

func listenTCP(addr string) (net.Listener, error) {
	return net.Listen("tcp", addr)
}
