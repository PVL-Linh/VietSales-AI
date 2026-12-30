package tests

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/vietsales-ai/go-orchestrator/internal/api"
	"github.com/vietsales-ai/go-orchestrator/internal/auth"
	"github.com/vietsales-ai/go-orchestrator/internal/db"
	"github.com/vietsales-ai/go-orchestrator/internal/orchestrator"
	"github.com/vietsales-ai/go-orchestrator/internal/pkg/storage"
	"github.com/vietsales-ai/go-orchestrator/internal/realtime"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
	"github.com/vietsales-ai/go-orchestrator/internal/service"
)

func assertStrictlyEnglishText(t *testing.T, text string) {
	t.Helper()
	if strings.TrimSpace(text) == "" {
		t.Fatalf("expected non-empty English text")
	}
	for _, r := range text {
		if (r >= 0x00C0 && r <= 0x024F) || (r >= 0x1E00 && r <= 0x1EFF) {
			t.Fatalf("expected strictly English text with no Vietnamese diacritics, got %q", text)
		}
	}
}

func TestEnglishCatalogSearchAndImportSuite(t *testing.T) {
	if os.Getenv("DATABASE_URL") == "" || os.Getenv("MIGRATION_DATABASE_URL") == "" || os.Getenv("VALKEY_URL") == "" {
		t.Skip("DATABASE_URL, MIGRATION_DATABASE_URL, and VALKEY_URL are required for integration tests")
	}
	env := setupTestEnv(t)
	ctx := context.Background()

	suffix := uuid.NewString()[:8]
	tenantID := uuid.New()
	adminEmail := "en-cat-admin-" + suffix + "@showroom.example"
	password := "EnglishCat!2026"

	seedTenantAndUsers(t, ctx, env.ownerPool, tenantID, "Nordic Living Interiors "+suffix, "en-cat-"+suffix, "I consent to data processing under PDPL.", []seedUserSpec{
		{email: adminEmail, fullName: "Claire Bennett", role: "admin", password: password},
	})
	t.Cleanup(func() {
		cleanupTenantAndUsers(env.ownerPool, tenantID, []string{adminEmail})
	})

	st, adminAuth := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{
		"email":    adminEmail,
		"password": password,
	})
	if st != http.StatusOK {
		t.Fatalf("expected 200 login, got %d", st)
	}

	catSt, cat := doJSONRequest[repository.Category](t, http.MethodPost, env.server.URL+"/api/v1/categories", adminAuth.AccessToken, map[string]any{
		"name": "Living Room Seating",
	})
	if catSt != http.StatusCreated || cat.Name != "Living Room Seating" {
		t.Fatalf("expected 201 category, got %d %+v", catSt, cat)
	}

	whSt, whTD := doJSONRequest[repository.Warehouse](t, http.MethodPost, env.server.URL+"/api/v1/warehouses", adminAuth.AccessToken, map[string]any{
		"code":    "KHO-TD",
		"name":    "Thu Duc Showroom Warehouse",
		"address": "128 Hanoi Highway, Thu Duc City",
	})
	if whSt != http.StatusCreated {
		t.Fatalf("expected 201 KHO-TD warehouse, got %d", whSt)
	}
	whTempSt, whTemp := doJSONRequest[repository.Warehouse](t, http.MethodPost, env.server.URL+"/api/v1/warehouses", adminAuth.AccessToken, map[string]any{
		"code": "KHO-TMP",
		"name": "Temporary Pop-Up Showroom",
	})
	if whTempSt != http.StatusCreated {
		t.Fatalf("expected 201 temporary warehouse, got %d", whTempSt)
	}
	delWhSt, _ := doJSONRequest[map[string]any](t, http.MethodDelete, env.server.URL+"/api/v1/warehouses/"+whTemp.ID.String(), adminAuth.AccessToken, nil)
	if delWhSt != http.StatusNoContent {
		t.Fatalf("expected 204 DELETE /warehouses/{id}, got %d", delWhSt)
	}

	pSt, sofa := doJSONRequest[repository.Product](t, http.MethodPost, env.server.URL+"/api/v1/products", adminAuth.AccessToken, map[string]any{
		"category_id": cat.ID,
		"name":        "Oslo L-Shaped Italian Leather Sofa",
		"style":       "Scandinavian Modern",
		"room_type":   "living_room",
		"description": "Full-grain Italian leather sectional built on a solid oak frame.",
		"status":      "active",
	})
	if pSt != http.StatusCreated {
		t.Fatalf("expected 201 product, got %d", pSt)
	}
	vSt, sofaVar := doJSONRequest[repository.ProductVariant](t, http.MethodPost, env.server.URL+"/api/v1/products/"+sofa.ID.String()+"/variants", adminAuth.AccessToken, map[string]any{
		"sku":        "EN-SOFA-OSLO-280",
		"material":   "Italian Leather",
		"color":      "Cognac Brown",
		"width_mm":   2800,
		"height_mm":  850,
		"depth_mm":   1750,
		"price":      38500000,
		"valid_from": "2026-01-01T00:00:00Z",
	})
	if vSt != http.StatusCreated {
		t.Fatalf("expected 201 variant, got %d", vSt)
	}
	invSt, inv := doJSONRequest[repository.InventoryRecord](t, http.MethodPut, env.server.URL+"/api/v1/inventory", adminAuth.AccessToken, map[string]any{
		"variant_id":   sofaVar.ID,
		"warehouse_id": whTD.ID,
		"quantity":     7,
	})
	if invSt != http.StatusOK || inv.Quantity != 7 {
		t.Fatalf("expected 200 inventory upsert qty 7, got %d %+v", invSt, inv)
	}

	xlsxBytes := buildTestXLSX(t, [][]string{
		{"sku", "product_name", "category_name", "style", "room_type", "material", "color", "width_mm", "height_mm", "depth_mm", "price", "valid_from", "valid_to", "warehouse_code", "quantity"},
		{"EN-TABLE-OAK-180", "Nordic 6-Seater Solid Oak Dining Table", "Dining Tables", "Nordic Minimalist", "dining_room", "Solid White Oak", "Natural Oak", "1800", "750", "900", "18900000", "2026-01-01", "", "KHO-TD", "10"},
		{"EN-TABLE-BAD-PRICE", "Invalid Decimal Price Table", "Dining Tables", "Nordic", "dining_room", "Oak", "Natural", "1800", "750", "900", "18900000.75", "2026-01-01", "", "KHO-TD", "2"},
		{"EN-TABLE-BAD-WH", "Unknown Warehouse Table", "Dining Tables", "Nordic", "dining_room", "Oak", "Natural", "1800", "750", "900", "18900000", "2026-01-01", "", "KHO-MISSING", "2"},
	})
	impSt, impJob := uploadImportFile(t, env.server.URL+"/api/v1/imports?mode=commit", adminAuth.AccessToken, "english_catalog.xlsx", xlsxBytes)
	if impSt != http.StatusAccepted || impJob.Status != "completed" || impJob.TotalRows != 3 || impJob.ValidRows != 1 || impJob.ErrorRows != 2 {
		t.Fatalf("unexpected English XLSX import result: %d %+v", impSt, impJob)
	}
	getJobSt, fetchedJob := doJSONRequest[service.ImportJob](t, http.MethodGet, env.server.URL+"/api/v1/imports/"+impJob.ID.String(), adminAuth.AccessToken, nil)
	if getJobSt != http.StatusOK || len(fetchedJob.ErrorReport) != 2 {
		t.Fatalf("expected GET /imports/{id} with 2 row errors, got %d %+v", getJobSt, fetchedJob)
	}

	csvData := "sku,product_name,width_mm,height_mm,depth_mm,price,warehouse_code,quantity\n" +
		"EN-CONSOLE-180,Milan Oak TV Console,1800,520,420,11500000,KHO-TD,5\n" +
		"EN-CONSOLE-NEG,Negative Price Console,1800,520,420,-100,KHO-TD,1\n"
	csvSt, csvJob := uploadImportFile(t, env.server.URL+"/api/v1/imports?mode=commit", adminAuth.AccessToken, "english_consoles.csv", []byte(csvData))
	if csvSt != http.StatusAccepted || csvJob.ValidRows != 1 || csvJob.ErrorRows != 1 {
		t.Fatalf("unexpected English CSV import result: %d %+v", csvSt, csvJob)
	}

	_, searchSofa := doJSONRequest[struct {
		Items []repository.ProductListItem `json:"items"`
	}](t, http.MethodGet, env.server.URL+"/api/v1/products?q=oslo+sofa", adminAuth.AccessToken, nil)
	if len(searchSofa.Items) != 1 || searchSofa.Items[0].ID != sofa.ID {
		t.Fatalf("expected English fuzzy search 'oslo sofa' to return Oslo sofa, got %+v", searchSofa.Items)
	}

	_, searchTable := doJSONRequest[struct {
		Items []repository.ProductListItem `json:"items"`
	}](t, http.MethodGet, env.server.URL+"/api/v1/products?q=oak+dining+table", adminAuth.AccessToken, nil)
	if len(searchTable.Items) != 1 || searchTable.Items[0].TotalStock != 10 {
		t.Fatalf("expected English fuzzy search 'oak dining table' to return imported dining table, got %+v", searchTable.Items)
	}
}

func TestEnglishWidgetConsentInboxTakeoverAndCRM(t *testing.T) {
	if os.Getenv("DATABASE_URL") == "" || os.Getenv("MIGRATION_DATABASE_URL") == "" || os.Getenv("VALKEY_URL") == "" {
		t.Skip("DATABASE_URL, MIGRATION_DATABASE_URL, and VALKEY_URL are required for integration tests")
	}
	env := setupTestEnv(t)
	ctx := context.Background()

	suffix := uuid.NewString()[:8]
	tenantID := uuid.New()
	slug := "en-crm-" + suffix
	sales1Email := "en-sales1-" + suffix + "@showroom.example"
	sales2Email := "en-sales2-" + suffix + "@showroom.example"
	password := "EnglishInbox!2026"

	seedTenantAndUsers(t, ctx, env.ownerPool, tenantID, "English Showroom "+suffix, slug, "I agree to personal data processing under PDPL 91/2025/QH15.", []seedUserSpec{
		{email: sales1Email, fullName: "Daniel Brooks", role: "sales", password: password},
		{email: sales2Email, fullName: "Hannah Scott", role: "sales", password: password},
	})
	t.Cleanup(func() {
		cleanupTenantAndUsers(env.ownerPool, tenantID, []string{sales1Email, sales2Email})
	})

	_, sales1 := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{"email": sales1Email, "password": password})
	_, sales2 := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{"email": sales2Email, "password": password})

	badOriginSt, _ := doJSONRequestWithHeaders[map[string]any](t, http.MethodPost, env.server.URL+"/api/v1/widget/sessions",
		map[string]string{"Origin": "https://untrusted.example.org"}, map[string]any{"tenant_slug": slug})
	if badOriginSt != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthorized origin, got %d", badOriginSt)
	}

	sessSt, sess := doJSONRequestWithHeaders[widgetSessionResp](t, http.MethodPost, env.server.URL+"/api/v1/widget/sessions",
		map[string]string{"Origin": "https://example.vn"}, map[string]any{"tenant_slug": slug})
	if sessSt != http.StatusCreated {
		t.Fatalf("expected 201 widget session, got %d", sessSt)
	}

	_, custNoConsent := doJSONRequest[repository.Customer](t, http.MethodPost, env.server.URL+"/api/v1/customers", sales1.AccessToken, map[string]any{
		"name":  "Oliver Grant",
		"phone": "+84909000111",
		"email": "oliver@client.example",
	})
	pdplSt, _ := doJSONRequest[map[string]any](t, http.MethodPost, env.server.URL+"/api/v1/leads", sales1.AccessToken, map[string]any{
		"customer_id":     custNoConsent.ID,
		"conversation_id": sess.ConversationID,
		"interest":        "Oslo L-Shaped Italian Leather Sofa",
		"budget":          40000000,
		"timeline":        "Next month",
		"idempotency_key": "en-lead-no-consent-" + suffix,
	})
	if pdplSt != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 CONSENT_REQUIRED before consent, got %d", pdplSt)
	}

	rejectConsentSt, _ := doJSONRequestWithHeaders[map[string]any](t, http.MethodPost, env.server.URL+"/api/v1/widget/consent",
		map[string]string{"Origin": "https://example.vn", "Authorization": "Bearer " + sess.SessionToken},
		map[string]any{"accepted": false, "name": "Oliver Grant"})
	if rejectConsentSt != http.StatusBadRequest {
		t.Fatalf("expected 400 when consent accepted=false, got %d", rejectConsentSt)
	}

	consentSt, consentResp := doJSONRequestWithHeaders[struct {
		CustomerID uuid.UUID `json:"customer_id"`
	}](t, http.MethodPost, env.server.URL+"/api/v1/widget/consent",
		map[string]string{"Origin": "https://example.vn", "Authorization": "Bearer " + sess.SessionToken},
		map[string]any{"accepted": true, "name": "Oliver Grant", "phone": "+84909000222", "email": "oliver.consent@client.example"})
	if consentSt != http.StatusOK || consentResp.CustomerID == uuid.Nil {
		t.Fatalf("expected 200 widget consent, got %d %+v", consentSt, consentResp)
	}

	wsURL := "ws" + strings.TrimPrefix(env.server.URL, "http") + "/api/v1/widget/ws?token=" + sess.SessionToken
	dialCtx, dialCancel := context.WithTimeout(ctx, 10*time.Second)
	defer dialCancel()
	conn, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": []string{"https://example.vn"}}})
	if err != nil {
		t.Fatalf("dial english widget ws: %v", err)
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	dupPayload := `{"type":"message.send","client_msg_id":"en-idemp-001","content":"Hello, I am interested in your oak dining tables."}`
	if err := conn.Write(dialCtx, websocket.MessageText, []byte(dupPayload)); err != nil {
		t.Fatalf("write ws msg 1: %v", err)
	}
	ev1 := readWSJSON(t, conn)
	if err := conn.Write(dialCtx, websocket.MessageText, []byte(dupPayload)); err != nil {
		t.Fatalf("write ws msg 2: %v", err)
	}
	ev2 := readWSJSON(t, conn)
	if ev1["message_id"] != ev2["message_id"] {
		t.Fatalf("expected idempotent duplicate message_id, got %v vs %v", ev1["message_id"], ev2["message_id"])
	}

	var wg sync.WaitGroup
	results := make([]int, 2)
	tokens := []string{sales1.AccessToken, sales2.AccessToken}
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			code, _ := doJSONRequest[map[string]any](t, http.MethodPost, env.server.URL+"/api/v1/conversations/"+sess.ConversationID.String()+"/takeover", tokens[idx], map[string]any{
				"version": 1,
				"reason":  "Specialist taking over English consultation",
			})
			results[idx] = code
		}(i)
	}
	wg.Wait()

	okCount, conflictCount := 0, 0
	winnerToken := ""
	for i, code := range results {
		if code == http.StatusOK {
			okCount++
			winnerToken = tokens[i]
		} else if code == http.StatusConflict {
			conflictCount++
		}
	}
	if okCount != 1 || conflictCount != 1 {
		t.Fatalf("expected exactly one 200 and one 409 on concurrent takeover, got %+v", results)
	}

	replySt, _ := doJSONRequest[repository.Message](t, http.MethodPost, env.server.URL+"/api/v1/conversations/"+sess.ConversationID.String()+"/messages", winnerToken, map[string]any{
		"content":       "Hi Oliver, I am happy to help you choose the right oak dining table.",
		"client_msg_id": "en-agent-reply-001",
	})
	if replySt != http.StatusCreated {
		t.Fatalf("expected 201 agent message, got %d", replySt)
	}

	leadSt, lead := doJSONRequest[repository.Lead](t, http.MethodPost, env.server.URL+"/api/v1/leads", winnerToken, map[string]any{
		"customer_id":     consentResp.CustomerID,
		"conversation_id": sess.ConversationID,
		"interest":        "Nordic 6-Seater Solid Oak Dining Table",
		"budget":          20000000,
		"timeline":        "Within 2 weeks",
		"score":           88,
		"score_reason":    []string{"Verified PDPL consent (+25)", "Clear product and budget match (+40)"},
		"idempotency_key": "en-lead-ok-" + suffix,
	})
	if leadSt != http.StatusCreated || lead.Score != 88 {
		t.Fatalf("expected 201 lead after consent, got %d %+v", leadSt, lead)
	}

	actSt, act := doJSONRequest[repository.SalesActivity](t, http.MethodPost, env.server.URL+"/api/v1/leads/"+lead.ID.String()+"/activities", winnerToken, map[string]any{
		"activity_type": "call",
		"content":       "Scheduled showroom visit for Saturday morning to inspect the oak finish.",
	})
	if actSt != http.StatusCreated || act.ActivityType != "call" {
		t.Fatalf("expected 201 English sales activity, got %d %+v", actSt, act)
	}
}

func TestEnglishFallbackLanguageSelection(t *testing.T) {
	if os.Getenv("DATABASE_URL") == "" || os.Getenv("MIGRATION_DATABASE_URL") == "" || os.Getenv("VALKEY_URL") == "" {
		t.Skip("DATABASE_URL, MIGRATION_DATABASE_URL, and VALKEY_URL are required for integration tests")
	}

	ctx := context.Background()
	ownerPool, err := db.NewPool(ctx, os.Getenv("MIGRATION_DATABASE_URL"))
	if err != nil {
		t.Fatalf("owner pool: %v", err)
	}
	defer ownerPool.Close()
	appPool, err := db.NewPool(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	defer appPool.Close()

	opt, err := redis.ParseURL(os.Getenv("VALKEY_URL"))
	if err != nil {
		t.Fatalf("parse valkey url: %v", err)
	}
	valkey := redis.NewClient(opt)
	defer func() { _ = valkey.Close() }()

	tokens := auth.NewTokenManager("en-fallback-jwt-secret-32-bytes-minimum", 15*time.Minute, time.Hour)
	hub := realtime.NewHub(valkey)
	toolRepo := repository.NewToolGatewayRepository(appPool)
	convRepo := repository.NewConversationRepository(appPool)

	alwaysWrongClient := mockAgentClientFunc(func(ctx context.Context, req orchestrator.AgentClientRequest) (*orchestrator.AgentClientResult, error) {
		return &orchestrator.AgentClientResult{
			Response: orchestrator.AgentResponse{
				Text:            "The Oslo sofa costs 99,000,000 VND.",
				Intent:          "price_inquiry",
				ProductIDs:      []uuid.UUID{uuid.New()},
				VariantIDs:      []uuid.UUID{uuid.New()},
				MentionedPrices: []orchestrator.MentionedPrice{{VariantID: uuid.New(), Price: 99000000}},
				Handoff:         orchestrator.HandoffDecision{Required: false},
			},
			InputTokens:  50,
			OutputTokens: 20,
		}, nil
	})
	orch := orchestrator.NewAgentOrchestrator(toolRepo, convRepo, tokens, valkey, hub, alwaysWrongClient)
	router := api.NewRouter(api.RouterDeps{
		Pool:         appPool,
		Valkey:       valkey,
		TokenManager: tokens,
		Logger:       slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Hub:          hub,
		Orchestrator: orch,
	})
	srv := httptest.NewServer(router)
	defer srv.Close()

	suffix := uuid.NewString()[:8]
	tenantID := uuid.New()
	slug := "en-fb-" + suffix
	adminEmail := "en-fb-" + suffix + "@showroom.example"
	seedTenantAndUsers(t, ctx, ownerPool, tenantID, "English Fallback "+suffix, slug, "Consent", []seedUserSpec{
		{email: adminEmail, fullName: "Fallback Admin", role: "admin", password: "FallbackPass!2026"},
	})
	t.Cleanup(func() {
		cleanupTenantAndUsers(ownerPool, tenantID, []string{adminEmail})
	})

	_, sess := doJSONRequestWithHeaders[widgetSessionResp](t, http.MethodPost, srv.URL+"/api/v1/widget/sessions",
		map[string]string{"Origin": "https://example.vn"}, map[string]any{"tenant_slug": slug})

	if err := orch.HandleCustomerMessage(ctx, orchestrator.AIRunRequest{
		TenantID:       tenantID,
		ConversationID: sess.ConversationID,
		MessageID:      uuid.New(),
		Content:        "How much is the Oslo L-Shaped Sofa in VND?",
	}); err != nil {
		t.Fatalf("fallback run failed: %v", err)
	}

	msgs, _, err := convRepo.ListMessages(ctx, tenantID, sess.ConversationID, 1, 10)
	if err != nil || len(msgs) == 0 {
		t.Fatalf("expected persisted English fallback message, got err=%v len=%d", err, len(msgs))
	}
	assertStrictlyEnglishText(t, msgs[len(msgs)-1].Content)
	if !strings.Contains(strings.ToLower(msgs[len(msgs)-1].Content), "specialist") {
		t.Fatalf("expected English fallback mentioning specialist, got %q", msgs[len(msgs)-1].Content)
	}

	conv, err := convRepo.GetConversation(ctx, tenantID, sess.ConversationID)
	if err != nil || conv.Status != "waiting_human" {
		t.Fatalf("expected conversation transitioned to waiting_human after fallback, got %+v err=%v", conv, err)
	}
}

func TestEnglishLiveCrossServiceGoPythonE2E(t *testing.T) {
	pythonURL := strings.TrimSpace(os.Getenv("PYTHON_AI_E2E_URL"))
	if pythonURL == "" {
		t.Skip("PYTHON_AI_E2E_URL not set; skipping English live cross-service Go<->Python E2E test")
	}
	if os.Getenv("DATABASE_URL") == "" || os.Getenv("MIGRATION_DATABASE_URL") == "" || os.Getenv("VALKEY_URL") == "" {
		t.Skip("DATABASE_URL, MIGRATION_DATABASE_URL, and VALKEY_URL required")
	}

	ctx := context.Background()
	ownerPool, err := db.NewPool(ctx, os.Getenv("MIGRATION_DATABASE_URL"))
	if err != nil {
		t.Fatalf("owner pool: %v", err)
	}
	defer ownerPool.Close()
	appPool, err := db.NewPool(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	defer appPool.Close()

	opt, err := redis.ParseURL(os.Getenv("VALKEY_URL"))
	if err != nil {
		t.Fatalf("parse valkey url: %v", err)
	}
	valkey := redis.NewClient(opt)
	defer func() { _ = valkey.Close() }()

	minioEndpoint := os.Getenv("MINIO_ENDPOINT")
	if minioEndpoint == "" {
		minioEndpoint = "localhost:9000"
	}
	minioAccess := os.Getenv("MINIO_ACCESS_KEY")
	if minioAccess == "" {
		minioAccess = "vietsales_minio"
	}
	minioSecret := os.Getenv("MINIO_SECRET_KEY")
	if minioSecret == "" {
		minioSecret = "vietsales_minio_dev_pass"
	}
	minioBucket := os.Getenv("MINIO_BUCKET")
	if minioBucket == "" {
		minioBucket = "vietsales-documents"
	}
	minioStore, err := storage.NewMinIOStore(storage.MinIOConfig{
		Endpoint:  minioEndpoint,
		Region:    "ap-southeast-1",
		Bucket:    minioBucket,
		AccessKey: minioAccess,
		SecretKey: minioSecret,
		UseSSL:    false,
	})
	if err != nil {
		t.Fatalf("init minio: %v", err)
	}

	internalSecret := os.Getenv("INTERNAL_SERVICE_SECRET")
	if internalSecret == "" {
		internalSecret = "test-internal-secret"
	}
	goListenAddr := os.Getenv("GO_E2E_LISTEN_ADDR")
	if goListenAddr == "" {
		goListenAddr = "127.0.0.1:8089"
	}

	tokens := auth.NewTokenManager("en-e2e-jwt-secret-32-bytes-minimum", 15*time.Minute, time.Hour)
	hub := realtime.NewHub(valkey)
	toolRepo := repository.NewToolGatewayRepository(appPool)
	convRepo := repository.NewConversationRepository(appPool)

	goBaseURL := "http://" + goListenAddr
	agentClient := orchestrator.NewHTTPAgentClient(pythonURL, goBaseURL, internalSecret)
	kbSearcher := repository.NewHTTPKnowledgeSearcher(pythonURL, internalSecret)
	orch := orchestrator.NewAgentOrchestrator(toolRepo, convRepo, tokens, valkey, hub, agentClient)

	router := api.NewRouter(api.RouterDeps{
		Pool:                  appPool,
		Valkey:                valkey,
		TokenManager:          tokens,
		Logger:                slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Hub:                   hub,
		Orchestrator:          orch,
		ObjectStore:           minioStore,
		KnowledgeSearcher:     kbSearcher,
		InternalServiceSecret: internalSecret,
	})

	srv := httptest.NewUnstartedServer(router)
	ln, err := listenTCP(goListenAddr)
	if err != nil {
		t.Fatalf("listen %s: %v", goListenAddr, err)
	}
	srv.Listener = ln
	srv.Start()
	defer srv.Close()

	suffix := uuid.NewString()[:8]
	tenantID := uuid.New()
	slug := "en-e2e-" + suffix
	adminEmail := "en-e2e-" + suffix + "@showroom.example"
	password := "EnglishE2E!2026"

	seedTenantAndUsers(t, ctx, ownerPool, tenantID, "English Live E2E "+suffix, slug, "I consent to data processing.", []seedUserSpec{
		{email: adminEmail, fullName: "Emily Parker", role: "admin", password: password},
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
		"name": "Thu Duc Showroom Warehouse",
	})
	_, prod := doJSONRequest[repository.Product](t, http.MethodPost, srv.URL+"/api/v1/products", adminAuth.AccessToken, map[string]any{
		"name":      "Oslo L-Shaped Italian Leather Sofa",
		"room_type": "living_room",
		"style":     "Scandinavian Modern",
		"status":    "active",
	})
	_, variant := doJSONRequest[repository.ProductVariant](t, http.MethodPost, srv.URL+"/api/v1/products/"+prod.ID.String()+"/variants", adminAuth.AccessToken, map[string]any{
		"sku":        "EN-SOFA-OSLO-E2E",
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
		t.Fatalf("dial english live ws: %v", err)
	}
	defer func() { _ = widgetConn.Close(websocket.StatusNormalClosure, "") }()

	if err := widgetConn.Write(dialCtx, websocket.MessageText, []byte(`{"type":"message.send","client_msg_id":"en-e2e-msg-01","content":"How much is the Oslo L-Shaped Italian Leather Sofa and how many units are in stock?"}`)); err != nil {
		t.Fatalf("write english inquiry: %v", err)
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
		t.Fatalf("did not receive grounded English AI reply on widget websocket")
	}
	aiText, _ := aiEvent["content"].(string)
	assertStrictlyEnglishText(t, aiText)
	if !strings.Contains(aiText, "38,500,000") || !strings.Contains(aiText, "7") {
		t.Fatalf("expected grounded English price 38,500,000 and stock 7, got %q", aiText)
	}

	if err := widgetConn.Write(dialCtx, websocket.MessageText, []byte(`{"type":"message.send","client_msg_id":"en-e2e-msg-02","content":"[HALLUCINATE_PRICE_ONCE] How much is the Oslo L-Shaped Italian Leather Sofa?"}`)); err != nil {
		t.Fatalf("write english hallucination trigger: %v", err)
	}
	var retriedEvent map[string]any
	for i := 0; i < 10; i++ {
		ev := readWSJSON(t, widgetConn)
		if ev["type"] == "message.completed" && ev["sender_type"] == "ai" {
			retriedEvent = ev
			break
		}
	}
	if retriedEvent == nil {
		t.Fatalf("did not receive retried English AI reply")
	}
	retriedText, _ := retriedEvent["content"].(string)
	assertStrictlyEnglishText(t, retriedText)
	if !strings.Contains(retriedText, "38,500,000") {
		t.Fatalf("expected Go verifier retry to enforce exact 38,500,000 VND in English reply, got %q", retriedText)
	}

	docxBytes := buildMinimalDOCXBytes(t, "Solid hardwood frames carry a 5-year structural warranty and complimentary white-glove delivery applies to orders from 15,000,000 VND.")
	upSt, kbDoc := uploadKnowledgeFile(t, srv.URL+"/api/v1/knowledge/documents", adminAuth.AccessToken, "english_warranty_policy.docx", "2026 English Warranty Policy", "warranty", docxBytes)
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
		t.Fatalf("expected Python worker to transition English docx to pending_review, got %+v", latestDoc)
	}

	appSt, appDoc := doJSONRequest[repository.KnowledgeDocument](t, http.MethodPost, srv.URL+"/api/v1/knowledge/documents/"+kbDoc.ID.String()+"/approve", adminAuth.AccessToken, nil)
	if appSt != http.StatusOK || appDoc.Status != "approved" {
		t.Fatalf("expected 200 approved English doc, got %d %+v", appSt, appDoc)
	}

	var foundChunks []repository.KnowledgeChunkHit
	searchDeadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(searchDeadline) {
		kbRun, err := toolRepo.CreateAgentRun(ctx, tenantID, sess.ConversationID, "e2e-en-model", "v1.0")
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
			map[string]any{"query": "5-year structural warranty white-glove delivery", "top_k": 3},
		)
		if st == http.StatusOK && len(res.Chunks) > 0 {
			foundChunks = res.Chunks
			break
		}
		time.Sleep(400 * time.Millisecond)
	}
	if len(foundChunks) == 0 || foundChunks[0].DocumentID != kbDoc.ID {
		t.Fatalf("expected Go search_knowledge to return approved English chunk %s, got %+v", kbDoc.ID, foundChunks)
	}
	assertStrictlyEnglishText(t, foundChunks[0].Content)
}
