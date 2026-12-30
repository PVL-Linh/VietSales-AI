package tests

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/vietsales-ai/go-orchestrator/internal/api"
	"github.com/vietsales-ai/go-orchestrator/internal/auth"
	"github.com/vietsales-ai/go-orchestrator/internal/db"
	"github.com/vietsales-ai/go-orchestrator/internal/orchestrator"
	"github.com/vietsales-ai/go-orchestrator/internal/realtime"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
)

func TestVerifyAgentResponseDeterministic(t *testing.T) {
	prodID := uuid.New()
	varID := uuid.New()
	docID := uuid.New()

	priceRes, _ := json.Marshal(repository.GetProductPriceToolOutput{
		Prices: []repository.ToolPriceItem{
			{VariantID: varID, ProductID: prodID, SKU: "SOFA-OSLO-280", PriceVND: 38500000, Currency: "VND"},
		},
	})
	invRes, _ := json.Marshal(repository.CheckInventoryToolOutput{
		Items: []repository.ToolInventoryItem{
			{VariantID: varID, SKU: "SOFA-OSLO-280", TotalQuantity: 7, InStock: true},
		},
	})
	kbRes, _ := json.Marshal(map[string]any{
		"chunks": []repository.KnowledgeChunkHit{
			{DocumentID: docID, Title: "Warranty 2026", Version: 2, ChunkIndex: 0, Score: 0.92, Content: "5 year warranty"},
		},
	})

	calls := []repository.ToolCallRecord{
		{ToolName: "get_product_price", Status: "ok", Result: priceRes},
		{ToolName: "check_inventory", Status: "ok", Result: invRes},
		{ToolName: "search_knowledge", Status: "ok", Result: kbRes},
	}

	validResp := orchestrator.AgentResponse{
		Text:            "Sofa Oslo 2m8 giá 38.500.000 VND, còn 7 bộ, bảo hành 5 năm.",
		Intent:          "price_inquiry",
		ProductIDs:      []uuid.UUID{prodID},
		VariantIDs:      []uuid.UUID{varID},
		MentionedPrices: []orchestrator.MentionedPrice{{VariantID: varID, Price: 38500000}},
		MentionedStocks: []orchestrator.MentionedStock{{VariantID: varID, Quantity: 7}},
		Citations:       []orchestrator.Citation{{DocumentID: docID, Title: "Warranty 2026", Version: 2}},
		Handoff:         orchestrator.HandoffDecision{Required: false},
	}
	if mismatches := orchestrator.VerifyAgentResponse(validResp, calls); len(mismatches) != 0 {
		t.Fatalf("expected 0 mismatches for grounded response, got %+v", mismatches)
	}

	badPrice := validResp
	badPrice.MentionedPrices = []orchestrator.MentionedPrice{{VariantID: varID, Price: 38500001}}
	if mismatches := orchestrator.VerifyAgentResponse(badPrice, calls); len(mismatches) != 1 || mismatches[0].Field != "mentioned_prices" {
		t.Fatalf("expected price mismatch with 0 tolerance, got %+v", mismatches)
	}

	badStock := validResp
	badStock.MentionedStocks = []orchestrator.MentionedStock{{VariantID: varID, Quantity: 8}}
	if mismatches := orchestrator.VerifyAgentResponse(badStock, calls); len(mismatches) != 1 || mismatches[0].Field != "mentioned_stocks" {
		t.Fatalf("expected stock mismatch with 0 tolerance, got %+v", mismatches)
	}

	badCitation := validResp
	badCitation.Citations = []orchestrator.Citation{{DocumentID: docID, Title: "Warranty 2026", Version: 99}}
	if mismatches := orchestrator.VerifyAgentResponse(badCitation, calls); len(mismatches) != 1 || mismatches[0].Field != "citations" {
		t.Fatalf("expected citation version mismatch, got %+v", mismatches)
	}

	badIntent := validResp
	badIntent.Intent = "unknown_intent"
	if mismatches := orchestrator.VerifyAgentResponse(badIntent, calls); len(mismatches) != 1 || mismatches[0].Field != "intent" {
		t.Fatalf("expected invalid intent mismatch, got %+v", mismatches)
	}
}

type mockAgentClientFunc func(ctx context.Context, req orchestrator.AgentClientRequest) (*orchestrator.AgentClientResult, error)

func (f mockAgentClientFunc) RunAgent(ctx context.Context, req orchestrator.AgentClientRequest) (*orchestrator.AgentClientResult, error) {
	return f(ctx, req)
}

func TestOrchestratorRetryFallbackAndTakeoverDiscard(t *testing.T) {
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
	redisOpts, err := redis.ParseURL(valkeyURL)
	if err != nil {
		t.Fatalf("valkey url: %v", err)
	}
	valkey := redis.NewClient(redisOpts)
	t.Cleanup(func() {
		_ = valkey.Close()
		appPool.Close()
		ownerPool.Close()
	})

	tokens := auth.NewTokenManager("test_jwt_secret_key_for_vietsales_ai_verifier_32b", 15*time.Minute, 24*time.Hour)
	hub := realtime.NewHub(valkey)
	toolRepo := repository.NewToolGatewayRepository(appPool)
	convRepo := repository.NewConversationRepository(appPool)

	var activeClient atomic.Pointer[mockAgentClientFunc]
	orch := orchestrator.NewAgentOrchestrator(toolRepo, convRepo, tokens, valkey, hub, mockAgentClientFunc(func(ctx context.Context, req orchestrator.AgentClientRequest) (*orchestrator.AgentClientResult, error) {
		fn := activeClient.Load()
		return (*fn)(ctx, req)
	}))

	router := api.NewRouter(api.RouterDeps{
		Pool:         appPool,
		Valkey:       valkey,
		TokenManager: tokens,
		Logger:       slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Hub:          hub,
		Orchestrator: orch,
	})
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)

	suffix := uuid.NewString()[:8]
	tenantID := uuid.New()
	slug := "ver-" + suffix
	adminEmail := "ver-admin-" + suffix + "@test.vn"
	password := "VerifierPass!2026"

	seedTenantAndUsers(t, ctx, ownerPool, tenantID, "Verifier Tenant "+suffix, slug, "Consent", []seedUserSpec{
		{email: adminEmail, fullName: "Verifier Admin", role: "admin", password: password},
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
		"name": "Sofa Oslo Da Bò Ý",
	})
	_, variant := doJSONRequest[repository.ProductVariant](t, http.MethodPost, srv.URL+"/api/v1/products/"+prod.ID.String()+"/variants", adminAuth.AccessToken, map[string]any{
		"sku":        "SOFA-OSLO-VER",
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

	callGateway := func(runToken, toolName string, payload any) int {
		st, _ := doJSONRequestWithHeaders[map[string]any](
			t, http.MethodPost, srv.URL+"/internal/v1/tools/"+toolName,
			map[string]string{"Authorization": "Bearer " + runToken},
			payload,
		)
		return st
	}

	_, sessRetry := doJSONRequestWithHeaders[widgetSessionResp](t, http.MethodPost, srv.URL+"/api/v1/widget/sessions",
		map[string]string{"Origin": "https://example.vn"}, map[string]any{"tenant_slug": slug, "widget_session_id": "ws_retry_" + suffix})

	var retryCalls atomic.Int32
	retryFn := mockAgentClientFunc(func(ctx context.Context, req orchestrator.AgentClientRequest) (*orchestrator.AgentClientResult, error) {
		retryCalls.Add(1)
		if req.RetryAttempt == 0 {
			if st := callGateway(req.RunToken, "get_product_price", map[string]any{"variant_ids": []uuid.UUID{variant.ID}}); st != http.StatusOK {
				t.Fatalf("expected 200 get_product_price, got %d", st)
			}
			return &orchestrator.AgentClientResult{
				Response: orchestrator.AgentResponse{
					Text:            "Giá sai 39.000.000 VND",
					Intent:          "price_inquiry",
					ProductIDs:      []uuid.UUID{prod.ID},
					VariantIDs:      []uuid.UUID{variant.ID},
					MentionedPrices: []orchestrator.MentionedPrice{{VariantID: variant.ID, Price: 39000000}},
					MentionedStocks: []orchestrator.MentionedStock{},
					Citations:       []orchestrator.Citation{},
					Handoff:         orchestrator.HandoffDecision{Required: false},
				},
				InputTokens:  100,
				OutputTokens: 40,
			}, nil
		}
		if len(req.Mismatches) == 0 {
			t.Fatalf("expected explicit mismatches passed on retry attempt")
		}
		return &orchestrator.AgentClientResult{
			Response: orchestrator.AgentResponse{
				Text:            "Sofa Oslo Da Bò Ý giá chính xác 38.500.000 VND.",
				Intent:          "price_inquiry",
				ProductIDs:      []uuid.UUID{prod.ID},
				VariantIDs:      []uuid.UUID{variant.ID},
				MentionedPrices: []orchestrator.MentionedPrice{{VariantID: variant.ID, Price: 38500000}},
				MentionedStocks: []orchestrator.MentionedStock{},
				Citations:       []orchestrator.Citation{},
				Handoff:         orchestrator.HandoffDecision{Required: false},
			},
			InputTokens:  120,
			OutputTokens: 45,
		}, nil
	})
	activeClient.Store(&retryFn)

	if err := orch.HandleCustomerMessage(ctx, orchestrator.AIRunRequest{
		TenantID:       tenantID,
		ConversationID: sessRetry.ConversationID,
		MessageID:      uuid.New(),
		Content:        "Sofa Oslo giá bao nhiêu?",
	}); err != nil {
		t.Fatalf("retry run failed: %v", err)
	}
	if retryCalls.Load() != 2 {
		t.Fatalf("expected exactly 2 attempts (initial + 1 retry), got %d", retryCalls.Load())
	}
	var runStatus string
	if err := ownerPool.QueryRow(ctx, `SELECT status FROM public.agent_runs WHERE conversation_id = $1 ORDER BY created_at DESC LIMIT 1`, sessRetry.ConversationID).Scan(&runStatus); err != nil {
		t.Fatalf("query retry agent_run: %v", err)
	}
	if runStatus != "retried" {
		t.Fatalf("expected agent_runs.status='retried', got %q", runStatus)
	}
	var aiContent string
	if err := ownerPool.QueryRow(ctx, `SELECT content FROM public.messages WHERE conversation_id = $1 AND sender_type = 'ai' LIMIT 1`, sessRetry.ConversationID).Scan(&aiContent); err != nil {
		t.Fatalf("query retried ai message: %v", err)
	}
	if !strings.Contains(aiContent, "38.500.000") {
		t.Fatalf("expected corrected AI reply persisted, got %q", aiContent)
	}

	_, sessFallback := doJSONRequestWithHeaders[widgetSessionResp](t, http.MethodPost, srv.URL+"/api/v1/widget/sessions",
		map[string]string{"Origin": "https://example.vn"}, map[string]any{"tenant_slug": slug, "widget_session_id": "ws_fb_" + suffix})

	fallbackFn := mockAgentClientFunc(func(ctx context.Context, req orchestrator.AgentClientRequest) (*orchestrator.AgentClientResult, error) {
		if req.RetryAttempt == 0 {
			_ = callGateway(req.RunToken, "check_inventory", map[string]any{"variant_ids": []uuid.UUID{variant.ID}})
		}
		return &orchestrator.AgentClientResult{
			Response: orchestrator.AgentResponse{
				Text:            "Còn sẵn 99 bộ!",
				Intent:          "inventory_check",
				ProductIDs:      []uuid.UUID{},
				VariantIDs:      []uuid.UUID{variant.ID},
				MentionedPrices: []orchestrator.MentionedPrice{},
				MentionedStocks: []orchestrator.MentionedStock{{VariantID: variant.ID, Quantity: 99}},
				Citations:       []orchestrator.Citation{},
				Handoff:         orchestrator.HandoffDecision{Required: false},
			},
		}, nil
	})
	activeClient.Store(&fallbackFn)

	if err := orch.HandleCustomerMessage(ctx, orchestrator.AIRunRequest{
		TenantID:       tenantID,
		ConversationID: sessFallback.ConversationID,
		MessageID:      uuid.New(),
		Content:        "Còn bao nhiêu bộ?",
	}); err != nil {
		t.Fatalf("fallback run failed: %v", err)
	}
	var fbRunStatus, fbConvStatus string
	if err := ownerPool.QueryRow(ctx, `SELECT status FROM public.agent_runs WHERE conversation_id = $1 ORDER BY created_at DESC LIMIT 1`, sessFallback.ConversationID).Scan(&fbRunStatus); err != nil {
		t.Fatalf("query fallback agent_run: %v", err)
	}
	if err := ownerPool.QueryRow(ctx, `SELECT status FROM public.conversations WHERE id = $1`, sessFallback.ConversationID).Scan(&fbConvStatus); err != nil {
		t.Fatalf("query fallback conversation: %v", err)
	}
	if fbRunStatus != "fallback" || fbConvStatus != "waiting_human" {
		t.Fatalf("expected status=fallback and conversation=waiting_human, got run=%q conv=%q", fbRunStatus, fbConvStatus)
	}
	var fbMsg string
	if err := ownerPool.QueryRow(ctx, `SELECT content FROM public.messages WHERE conversation_id = $1 AND sender_type = 'ai' LIMIT 1`, sessFallback.ConversationID).Scan(&fbMsg); err != nil {
		t.Fatalf("query fallback message: %v", err)
	}
	if strings.Contains(fbMsg, "99") {
		t.Fatalf("fallback message must never leak hallucinated stock: %q", fbMsg)
	}

	_, sessTakeover := doJSONRequestWithHeaders[widgetSessionResp](t, http.MethodPost, srv.URL+"/api/v1/widget/sessions",
		map[string]string{"Origin": "https://example.vn"}, map[string]any{"tenant_slug": slug, "widget_session_id": "ws_tk_" + suffix})

	started := make(chan struct{}, 1)
	done := make(chan struct{}, 1)
	takeoverFn := mockAgentClientFunc(func(ctx context.Context, req orchestrator.AgentClientRequest) (*orchestrator.AgentClientResult, error) {
		started <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	})
	activeClient.Store(&takeoverFn)

	go func() {
		_ = orch.HandleCustomerMessage(context.Background(), orchestrator.AIRunRequest{
			TenantID:       tenantID,
			ConversationID: sessTakeover.ConversationID,
			MessageID:      uuid.New(),
			Content:        "Tư vấn giúp em",
		})
		done <- struct{}{}
	}()

	<-started
	tkStatus, _ := doJSONRequest[repository.Conversation](t, http.MethodPost, srv.URL+"/api/v1/conversations/"+sessTakeover.ConversationID.String()+"/takeover", adminAuth.AccessToken, map[string]any{
		"version": 1,
		"reason":  "Human agent taking over mid-run",
	})
	if tkStatus != http.StatusOK {
		t.Fatalf("expected 200 takeover, got %d", tkStatus)
	}

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for cancelled AI run to terminate")
	}

	var cancelledStatus string
	if err := ownerPool.QueryRow(ctx, `SELECT status FROM public.agent_runs WHERE conversation_id = $1 ORDER BY created_at DESC LIMIT 1`, sessTakeover.ConversationID).Scan(&cancelledStatus); err != nil {
		t.Fatalf("query cancelled agent_run: %v", err)
	}
	var aiMsgCount int
	if err := ownerPool.QueryRow(ctx, `SELECT count(*) FROM public.messages WHERE conversation_id = $1 AND sender_type = 'ai'`, sessTakeover.ConversationID).Scan(&aiMsgCount); err != nil {
		t.Fatalf("count ai messages after takeover: %v", err)
	}
	if cancelledStatus != "cancelled" || aiMsgCount != 0 {
		t.Fatalf("expected cancelled run and 0 AI messages after mid-run takeover, got status=%q aiMsgCount=%d", cancelledStatus, aiMsgCount)
	}
}
