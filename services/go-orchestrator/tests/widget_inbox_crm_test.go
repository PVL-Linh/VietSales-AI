package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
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
	"github.com/vietsales-ai/go-orchestrator/internal/realtime"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
)

func setupTestEnvWithOrchestrator(t *testing.T, handler orchestrator.RunHandler) *testEnv {
	t.Helper()

	appDSN := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	ownerDSN := strings.TrimSpace(os.Getenv("MIGRATION_DATABASE_URL"))
	valkeyURL := strings.TrimSpace(os.Getenv("VALKEY_URL"))
	if appDSN == "" || ownerDSN == "" || valkeyURL == "" {
		t.Skip("DATABASE_URL, MIGRATION_DATABASE_URL, and VALKEY_URL are required for integration tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	appPool, err := db.NewPool(ctx, appDSN)
	if err != nil {
		t.Fatalf("connect app pool: %v", err)
	}
	ownerPool, err := db.NewPool(ctx, ownerDSN)
	if err != nil {
		appPool.Close()
		t.Fatalf("connect owner pool: %v", err)
	}

	redisOpts, err := redis.ParseURL(valkeyURL)
	if err != nil {
		appPool.Close()
		ownerPool.Close()
		t.Fatalf("parse valkey url: %v", err)
	}
	valkey := redis.NewClient(redisOpts)
	if err := valkey.Ping(ctx).Err(); err != nil {
		appPool.Close()
		ownerPool.Close()
		t.Fatalf("ping valkey: %v", err)
	}

	tokenManager := auth.NewTokenManager("test_jwt_secret_key_for_vietsales_ai_sprint3_32b", 15*time.Minute, 24*time.Hour)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	hub := realtime.NewHub(valkey)
	orch := orchestrator.NewStubOrchestrator(valkey, handler)

	router := api.NewRouter(api.RouterDeps{
		Pool:         appPool,
		Valkey:       valkey,
		TokenManager: tokenManager,
		Logger:       logger,
		Hub:          hub,
		Orchestrator: orch,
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
	}
}

type widgetSessionResp struct {
	WidgetSessionID string         `json:"widget_session_id"`
	ConversationID  uuid.UUID      `json:"conversation_id"`
	SessionToken    string         `json:"session_token"`
	WSURL           string         `json:"ws_url"`
	ConsentRequired bool           `json:"consent_required"`
	ConsentText     string         `json:"consent_text"`
	WorkingHours    map[string]any `json:"working_hours"`
}

type widgetConsentResp struct {
	CustomerID uuid.UUID `json:"customer_id"`
	ConsentAt  time.Time `json:"consent_at"`
}

func TestWidgetOriginEnforcementAndPDPLConsent(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	suffix := uuid.NewString()[:8]
	tenantID := uuid.New()
	slug := "widget-" + suffix
	adminEmail := "w-admin-" + suffix + "@test.vn"

	seedTenantAndUsers(t, ctx, env.ownerPool, tenantID, "Widget Tenant "+suffix, slug, "PDPL Consent "+suffix, []seedUserSpec{
		{email: adminEmail, fullName: "Widget Admin", role: "admin", password: "WidgetPass!2026"},
	})
	t.Cleanup(func() {
		cleanupTenantAndUsers(env.ownerPool, tenantID, []string{adminEmail})
	})

	badOriginStatus, badOriginErr := doJSONRequestWithHeaders[apierr.ErrorResponse](
		t, http.MethodPost, env.server.URL+"/api/v1/widget/sessions",
		map[string]string{"Origin": "https://evil-domain.example"},
		map[string]any{"tenant_slug": slug},
	)
	if badOriginStatus != http.StatusForbidden || badOriginErr.Code != "ORIGIN_NOT_ALLOWED" {
		t.Fatalf("expected 403 ORIGIN_NOT_ALLOWED, got %d %+v", badOriginStatus, badOriginErr)
	}

	okStatus, sess1 := doJSONRequestWithHeaders[widgetSessionResp](
		t, http.MethodPost, env.server.URL+"/api/v1/widget/sessions",
		map[string]string{"Origin": "https://example.vn"},
		map[string]any{"tenant_slug": slug, "widget_session_id": "ws_resume_" + suffix},
	)
	if okStatus != http.StatusCreated || sess1.ConversationID == uuid.Nil || sess1.SessionToken == "" || !sess1.ConsentRequired {
		t.Fatalf("expected 201 widget session, got %d %+v", okStatus, sess1)
	}
	if sess1.ConsentText != "PDPL Consent "+suffix || sess1.WorkingHours["timezone"] != "Asia/Ho_Chi_Minh" {
		t.Fatalf("unexpected widget session settings: %+v", sess1)
	}

	resumeStatus, sess2 := doJSONRequestWithHeaders[widgetSessionResp](
		t, http.MethodPost, env.server.URL+"/api/v1/widget/sessions",
		map[string]string{"Origin": "https://example.vn"},
		map[string]any{"tenant_slug": slug, "widget_session_id": "ws_resume_" + suffix},
	)
	if resumeStatus != http.StatusCreated || sess2.ConversationID != sess1.ConversationID {
		t.Fatalf("expected resumed session to keep conversation_id %s, got %s", sess1.ConversationID, sess2.ConversationID)
	}

	rejectConsentStatus, rejectErr := doJSONRequestWithHeaders[apierr.ErrorResponse](
		t, http.MethodPost, env.server.URL+"/api/v1/widget/consent",
		map[string]string{
			"Origin":        "https://example.vn",
			"Authorization": "Bearer " + sess1.SessionToken,
		},
		map[string]any{"accepted": false, "name": "Reject User"},
	)
	if rejectConsentStatus != http.StatusBadRequest || rejectErr.Code != "CONSENT_NOT_ACCEPTED" {
		t.Fatalf("expected 400 CONSENT_NOT_ACCEPTED for accepted=false, got %d %+v", rejectConsentStatus, rejectErr)
	}

	acceptStatus, consentResp := doJSONRequestWithHeaders[widgetConsentResp](
		t, http.MethodPost, env.server.URL+"/api/v1/widget/consent",
		map[string]string{
			"Origin":        "https://example.vn",
			"Authorization": "Bearer " + sess1.SessionToken,
		},
		map[string]any{
			"accepted": true,
			"name":     "Trần Lan Anh",
			"phone":    "0909123456",
			"email":    "lananh@example.vn",
		},
	)
	if acceptStatus != http.StatusOK || consentResp.CustomerID == uuid.Nil || consentResp.ConsentAt.IsZero() {
		t.Fatalf("expected 200 consent recorded, got %d %+v", acceptStatus, consentResp)
	}

	var linkedCustomerID *uuid.UUID
	if err := env.ownerPool.QueryRow(ctx, `SELECT customer_id FROM public.conversations WHERE id = $1`, sess1.ConversationID).Scan(&linkedCustomerID); err != nil {
		t.Fatalf("check linked customer: %v", err)
	}
	if linkedCustomerID == nil || *linkedCustomerID != consentResp.CustomerID {
		t.Fatalf("expected conversation linked to customer %s, got %v", consentResp.CustomerID, linkedCustomerID)
	}
}

func TestWidgetWebSocketMessagingAndIdempotency(t *testing.T) {
	var aiTriggerCount atomic.Int32
	env := setupTestEnvWithOrchestrator(t, func(ctx context.Context, req orchestrator.AIRunRequest) error {
		aiTriggerCount.Add(1)
		return nil
	})
	ctx := context.Background()

	suffix := uuid.NewString()[:8]
	tenantID := uuid.New()
	slug := "ws-" + suffix
	agentEmail := "ws-agent-" + suffix + "@test.vn"
	password := "WSPass!2026"

	seedTenantAndUsers(t, ctx, env.ownerPool, tenantID, "WS Tenant "+suffix, slug, "Consent WS", []seedUserSpec{
		{email: agentEmail, fullName: "WS Agent", role: "sales", password: password},
	})
	t.Cleanup(func() {
		cleanupTenantAndUsers(env.ownerPool, tenantID, []string{agentEmail})
	})

	_, agentAuth := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{
		"email":    agentEmail,
		"password": password,
	})

	_, sess := doJSONRequestWithHeaders[widgetSessionResp](
		t, http.MethodPost, env.server.URL+"/api/v1/widget/sessions",
		map[string]string{"Origin": "https://example.vn"},
		map[string]any{"tenant_slug": slug},
	)

	wsURL := "ws" + strings.TrimPrefix(env.server.URL, "http") + "/api/v1/widget/ws?token=" + sess.SessionToken
	dialCtx, dialCancel := context.WithTimeout(ctx, 5*time.Second)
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

	agentWSURL := "ws" + strings.TrimPrefix(env.server.URL, "http") + "/api/v1/conversations/" + sess.ConversationID.String() + "/ws"
	agentConn, _, err := websocket.Dial(dialCtx, agentWSURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + agentAuth.AccessToken}},
	})
	if err != nil {
		t.Fatalf("dial agent ws: %v", err)
	}
	defer func() {
		_ = agentConn.Close(websocket.StatusNormalClosure, "")
	}()

	if err := widgetConn.Write(dialCtx, websocket.MessageText, []byte(`{"type":"ping"}`)); err != nil {
		t.Fatalf("write ping: %v", err)
	}
	pongEv := readWSJSON(t, widgetConn)
	if pongEv["type"] != "pong" {
		t.Fatalf("expected pong, got %+v", pongEv)
	}

	clientMsgID := "cmsg-idem-" + suffix
	sendFrame := `{"type":"message.send","client_msg_id":"` + clientMsgID + `","content":"Sofa Oslo 2m8 giá bao nhiêu?"}`
	if err := widgetConn.Write(dialCtx, websocket.MessageText, []byte(sendFrame)); err != nil {
		t.Fatalf("write first message.send: %v", err)
	}

	ack1 := readWSUntilType(t, widgetConn, "message.ack")
	if ack1["deduplicated"] != false || ack1["client_msg_id"] != clientMsgID {
		t.Fatalf("expected non-deduplicated ack1, got %+v", ack1)
	}

	agentMsgEv := readWSUntilType(t, agentConn, "message.completed")
	if agentMsgEv["sender_type"] != "customer" || agentMsgEv["content"] != "Sofa Oslo 2m8 giá bao nhiêu?" {
		t.Fatalf("expected agent ws to receive customer message, got %+v", agentMsgEv)
	}

	if err := widgetConn.Write(dialCtx, websocket.MessageText, []byte(sendFrame)); err != nil {
		t.Fatalf("write duplicate message.send: %v", err)
	}
	ack2 := readWSUntilType(t, widgetConn, "message.ack")
	if ack2["deduplicated"] != true || ack2["message_id"] != ack1["message_id"] {
		t.Fatalf("expected deduplicated ack2 with same message_id, got %+v", ack2)
	}

	time.Sleep(150 * time.Millisecond)

	var msgCount int
	if err := env.ownerPool.QueryRow(ctx, `SELECT count(*) FROM public.messages WHERE conversation_id = $1`, sess.ConversationID).Scan(&msgCount); err != nil {
		t.Fatalf("count messages: %v", err)
	}
	if msgCount != 1 {
		t.Fatalf("expected exactly 1 persisted message after duplicate client_msg_id, got %d", msgCount)
	}
	if aiTriggerCount.Load() != 1 {
		t.Fatalf("expected AI orchestrator triggered once (not re-triggered on duplicate), got %d", aiTriggerCount.Load())
	}

	blockedReplyStatus, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodPost, env.server.URL+"/api/v1/conversations/"+sess.ConversationID.String()+"/messages", agentAuth.AccessToken, map[string]any{
		"content": "Should fail while ai_active",
	})
	if blockedReplyStatus != http.StatusConflict {
		t.Fatalf("expected 409 when agent replies while ai_active, got %d", blockedReplyStatus)
	}

	takeoverStatus, _ := doJSONRequest[repository.Conversation](t, http.MethodPost, env.server.URL+"/api/v1/conversations/"+sess.ConversationID.String()+"/takeover", agentAuth.AccessToken, map[string]any{
		"version": 1,
		"reason":  "Agent joining chat",
	})
	if takeoverStatus != http.StatusOK {
		t.Fatalf("expected 200 takeover, got %d", takeoverStatus)
	}

	replyStatus, replyMsg := doJSONRequest[repository.Message](t, http.MethodPost, env.server.URL+"/api/v1/conversations/"+sess.ConversationID.String()+"/messages", agentAuth.AccessToken, map[string]any{
		"content": "Chào anh/chị, em hỗ trợ trực tiếp ngay ạ.",
	})
	if replyStatus != http.StatusCreated || replyMsg.SenderType != "agent" {
		t.Fatalf("expected 201 agent message, got %d %+v", replyStatus, replyMsg)
	}

	widgetAgentEv := readWSUntilType(t, widgetConn, "message.completed")
	if widgetAgentEv["sender_type"] != "agent" || widgetAgentEv["content"] != "Chào anh/chị, em hỗ trợ trực tiếp ngay ạ." {
		t.Fatalf("expected widget ws to receive agent reply, got %+v", widgetAgentEv)
	}
}

func TestConcurrentTakeoverRaceAndAICancellation(t *testing.T) {
	runStarted := make(chan struct{}, 1)
	runCancelled := make(chan struct{}, 1)

	env := setupTestEnvWithOrchestrator(t, func(ctx context.Context, req orchestrator.AIRunRequest) error {
		select {
		case runStarted <- struct{}{}:
		default:
		}
		<-ctx.Done()
		select {
		case runCancelled <- struct{}{}:
		default:
		}
		return ctx.Err()
	})
	ctx := context.Background()

	suffix := uuid.NewString()[:8]
	tenantID := uuid.New()
	slug := "race-" + suffix
	sales1Email := "sales1-" + suffix + "@test.vn"
	sales2Email := "sales2-" + suffix + "@test.vn"
	managerEmail := "mgr-" + suffix + "@test.vn"
	password := "RacePass!2026"

	seedTenantAndUsers(t, ctx, env.ownerPool, tenantID, "Race Tenant "+suffix, slug, "Consent Race", []seedUserSpec{
		{email: sales1Email, fullName: "Sales One", role: "sales", password: password},
		{email: sales2Email, fullName: "Sales Two", role: "sales", password: password},
		{email: managerEmail, fullName: "Sales Manager", role: "sales_manager", password: password},
	})
	t.Cleanup(func() {
		cleanupTenantAndUsers(env.ownerPool, tenantID, []string{sales1Email, sales2Email, managerEmail})
	})

	_, auth1 := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{"email": sales1Email, "password": password})
	_, auth2 := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{"email": sales2Email, "password": password})
	_, authMgr := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{"email": managerEmail, "password": password})

	_, sess := doJSONRequestWithHeaders[widgetSessionResp](
		t, http.MethodPost, env.server.URL+"/api/v1/widget/sessions",
		map[string]string{"Origin": "https://example.vn"},
		map[string]any{"tenant_slug": slug},
	)

	wsURL := "ws" + strings.TrimPrefix(env.server.URL, "http") + "/api/v1/widget/ws?token=" + sess.SessionToken
	dialCtx, dialCancel := context.WithTimeout(ctx, 5*time.Second)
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

	if err := widgetConn.Write(dialCtx, websocket.MessageText, []byte(`{"type":"message.send","client_msg_id":"race-msg-0001","content":"Tôi muốn tư vấn sofa"}`)); err != nil {
		t.Fatalf("send customer message: %v", err)
	}

	select {
	case <-runStarted:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for AI run to start")
	}

	startGate := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]int, 2)
	tokens := []string{auth1.AccessToken, auth2.AccessToken}

	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startGate
			status, _ := doJSONRequest[map[string]any](
				t, http.MethodPost,
				env.server.URL+"/api/v1/conversations/"+sess.ConversationID.String()+"/takeover",
				tokens[idx],
				map[string]any{"version": 1, "reason": "Concurrent claim"},
			)
			results[idx] = status
		}(i)
	}
	close(startGate)
	wg.Wait()

	okCount := 0
	conflictCount := 0
	for _, code := range results {
		if code == http.StatusOK {
			okCount++
		} else if code == http.StatusConflict {
			conflictCount++
		}
	}
	if okCount != 1 || conflictCount != 1 {
		t.Fatalf("expected exactly 1x200 and 1x409 on concurrent takeover race, got %v", results)
	}

	select {
	case <-runCancelled:
	case <-time.After(3 * time.Second):
		t.Fatalf("expected in-flight AI run context to be cancelled immediately on takeover")
	}

	var version int
	var status string
	if err := env.ownerPool.QueryRow(ctx, `SELECT version, status FROM public.conversations WHERE id = $1`, sess.ConversationID).Scan(&version, &status); err != nil {
		t.Fatalf("query conversation after takeover: %v", err)
	}
	if version != 2 || status != "human_active" {
		t.Fatalf("expected version=2 status=human_active, got version=%d status=%s", version, status)
	}

	salesAssignStatus, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodPost, env.server.URL+"/api/v1/conversations/"+sess.ConversationID.String()+"/assign", auth1.AccessToken, map[string]any{
		"assignee_id": auth2.User.ID,
		"version":     2,
	})
	if salesAssignStatus != http.StatusForbidden {
		t.Fatalf("expected 403 for sales role calling /assign, got %d", salesAssignStatus)
	}

	mgrAssignStatus, assignedConv := doJSONRequest[repository.Conversation](t, http.MethodPost, env.server.URL+"/api/v1/conversations/"+sess.ConversationID.String()+"/assign", authMgr.AccessToken, map[string]any{
		"assignee_id": auth2.User.ID,
		"version":     2,
	})
	if mgrAssignStatus != http.StatusOK || assignedConv.Version != 3 {
		t.Fatalf("expected 200 manager assign version=3, got %d %+v", mgrAssignStatus, assignedConv)
	}

	relStatus, releasedConv := doJSONRequest[repository.Conversation](t, http.MethodPost, env.server.URL+"/api/v1/conversations/"+sess.ConversationID.String()+"/release", authMgr.AccessToken, map[string]any{
		"version": 3,
		"reason":  "Hand back to AI",
	})
	if relStatus != http.StatusOK || releasedConv.Status != "ai_active" || releasedConv.Version != 4 {
		t.Fatalf("expected 200 release to ai_active version=4, got %d %+v", relStatus, releasedConv)
	}

	closeStatus, closedConv := doJSONRequest[repository.Conversation](t, http.MethodPost, env.server.URL+"/api/v1/conversations/"+sess.ConversationID.String()+"/close", authMgr.AccessToken, map[string]any{
		"version": 4,
		"reason":  "Resolved",
	})
	if closeStatus != http.StatusOK || closedConv.Status != "closed" || closedConv.Version != 5 {
		t.Fatalf("expected 200 close version=5, got %d %+v", closeStatus, closedConv)
	}
}

func TestCRMLeadsPDPLEnforcementAndIdempotency(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	suffix := uuid.NewString()[:8]
	tenantID := uuid.New()
	adminEmail := "crm-admin-" + suffix + "@test.vn"
	salesEmail := "crm-sales-" + suffix + "@test.vn"
	password := "CRMPass!2026"

	seedTenantAndUsers(t, ctx, env.ownerPool, tenantID, "CRM Tenant "+suffix, "crm-"+suffix, "Consent CRM", []seedUserSpec{
		{email: adminEmail, fullName: "CRM Admin", role: "admin", password: password},
		{email: salesEmail, fullName: "CRM Sales", role: "sales", password: password},
	})
	t.Cleanup(func() {
		cleanupTenantAndUsers(env.ownerPool, tenantID, []string{adminEmail, salesEmail})
	})

	_, adminAuth := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{"email": adminEmail, "password": password})
	_, salesAuth := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{"email": salesEmail, "password": password})

	custStatus, cust := doJSONRequest[repository.Customer](t, http.MethodPost, env.server.URL+"/api/v1/customers", salesAuth.AccessToken, map[string]any{
		"name":  "Nguyễn Hoàng Long",
		"phone": "0912345678",
	})
	if custStatus != http.StatusCreated || cust.ConsentAt != nil {
		t.Fatalf("expected 201 customer without consent, got %d %+v", custStatus, cust)
	}

	pdplStatus, pdplErr := doJSONRequest[apierr.ErrorResponse](t, http.MethodPost, env.server.URL+"/api/v1/leads", salesAuth.AccessToken, map[string]any{
		"customer_id": cust.ID,
		"interest":    "Sofa góc chữ L Oslo 2m8",
		"budget":      40000000,
	})
	if pdplStatus != http.StatusUnprocessableEntity || pdplErr.Code != "CONSENT_REQUIRED" {
		t.Fatalf("expected 422 CONSENT_REQUIRED when customer consent_at is null, got %d %+v", pdplStatus, pdplErr)
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	updCustStatus, updCust := doJSONRequest[repository.Customer](t, http.MethodPatch, env.server.URL+"/api/v1/customers/"+cust.ID.String(), salesAuth.AccessToken, map[string]any{
		"consent_at": nowStr,
	})
	if updCustStatus != http.StatusOK || updCust.ConsentAt == nil {
		t.Fatalf("expected 200 customer consent update, got %d %+v", updCustStatus, updCust)
	}

	idemKey := "lead-idem-" + suffix
	leadPayload := map[string]any{
		"customer_id":     cust.ID,
		"status":          "consulting",
		"interest":        "Sofa góc chữ L Oslo 2m8 màu Cognac",
		"budget":          38500000,
		"timeline":        "Cuối tuần ghé showroom",
		"score":           85,
		"score_reason":    []string{"Ngân sách ~40tr (+30)", "Chốt lịch showroom (+30)", "Có kích thước phòng (+25)"},
		"idempotency_key": idemKey,
	}
	leadStatus, lead1 := doJSONRequest[repository.Lead](t, http.MethodPost, env.server.URL+"/api/v1/leads", salesAuth.AccessToken, leadPayload)
	if leadStatus != http.StatusCreated || lead1.Budget == nil || *lead1.Budget != 38500000 || len(lead1.ScoreReason) != 3 {
		t.Fatalf("expected 201 lead created, got %d %+v", leadStatus, lead1)
	}

	replayStatus, lead2 := doJSONRequest[repository.Lead](t, http.MethodPost, env.server.URL+"/api/v1/leads", salesAuth.AccessToken, leadPayload)
	if replayStatus != http.StatusOK || lead2.ID != lead1.ID {
		t.Fatalf("expected idempotent 200 replay returning same lead ID, got %d %+v", replayStatus, lead2)
	}

	actStatus, act := doJSONRequest[repository.SalesActivity](t, http.MethodPost, env.server.URL+"/api/v1/leads/"+lead1.ID.String()+"/activities", salesAuth.AccessToken, map[string]any{
		"activity_type": "call",
		"content":       "Đã gọi xác nhận hẹn xem showroom 10h Thứ 7",
	})
	if actStatus != http.StatusCreated || act.ActivityType != "call" {
		t.Fatalf("expected 201 sales activity, got %d %+v", actStatus, act)
	}

	salesDelLeadStatus, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodDelete, env.server.URL+"/api/v1/leads/"+lead1.ID.String(), salesAuth.AccessToken, nil)
	if salesDelLeadStatus != http.StatusForbidden {
		t.Fatalf("expected 403 for sales DELETE /leads/{id}, got %d", salesDelLeadStatus)
	}

	adminDelLeadStatus, _ := doJSONRequest[map[string]any](t, http.MethodDelete, env.server.URL+"/api/v1/leads/"+lead1.ID.String(), adminAuth.AccessToken, nil)
	if adminDelLeadStatus != http.StatusNoContent {
		t.Fatalf("expected 204 for admin DELETE /leads/{id}, got %d", adminDelLeadStatus)
	}
}

func TestSprint3ACrossTenantRLSIsolation(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	suffix := uuid.NewString()[:8]
	tenantAID := uuid.New()
	tenantBID := uuid.New()
	slugA := "rls3a-a-" + suffix
	adminAEmail := "rls3a-a-" + suffix + "@test.vn"
	adminBEmail := "rls3a-b-" + suffix + "@test.vn"
	password := "Iso3APass!2026"

	seedTenantAndUsers(t, ctx, env.ownerPool, tenantAID, "Tenant A "+suffix, slugA, "Consent A", []seedUserSpec{
		{email: adminAEmail, fullName: "Admin A", role: "admin", password: password},
	})
	seedTenantAndUsers(t, ctx, env.ownerPool, tenantBID, "Tenant B "+suffix, "rls3a-b-"+suffix, "Consent B", []seedUserSpec{
		{email: adminBEmail, fullName: "Admin B", role: "admin", password: password},
	})
	t.Cleanup(func() {
		cleanupTenantAndUsers(env.ownerPool, tenantAID, []string{adminAEmail})
		cleanupTenantAndUsers(env.ownerPool, tenantBID, []string{adminBEmail})
	})

	_, authA := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{"email": adminAEmail, "password": password})
	_, authB := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{"email": adminBEmail, "password": password})

	_, sessA := doJSONRequestWithHeaders[widgetSessionResp](
		t, http.MethodPost, env.server.URL+"/api/v1/widget/sessions",
		map[string]string{"Origin": "https://example.vn"},
		map[string]any{"tenant_slug": slugA},
	)
	_, consentA := doJSONRequestWithHeaders[widgetConsentResp](
		t, http.MethodPost, env.server.URL+"/api/v1/widget/consent",
		map[string]string{"Origin": "https://example.vn", "Authorization": "Bearer " + sessA.SessionToken},
		map[string]any{"accepted": true, "name": "Secret Customer A", "phone": "0900000001"},
	)
	_, leadA := doJSONRequest[repository.Lead](t, http.MethodPost, env.server.URL+"/api/v1/leads", authA.AccessToken, map[string]any{
		"customer_id":     consentA.CustomerID,
		"conversation_id": sessA.ConversationID,
		"interest":        "Secret Sofa A",
		"budget":          50000000,
		"score":           90,
	})
	_, _ = doJSONRequest[repository.SalesActivity](t, http.MethodPost, env.server.URL+"/api/v1/leads/"+leadA.ID.String()+"/activities", authA.AccessToken, map[string]any{
		"activity_type": "note",
		"content":       "Confidential note A",
	})

	_, convsB := doJSONRequest[struct {
		Items []repository.Conversation `json:"items"`
	}](t, http.MethodGet, env.server.URL+"/api/v1/conversations", authB.AccessToken, nil)
	if len(convsB.Items) != 0 {
		t.Fatalf("RLS leak: Tenant B saw %d Tenant A conversations", len(convsB.Items))
	}

	if st, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodGet, env.server.URL+"/api/v1/conversations/"+sessA.ConversationID.String()+"/messages", authB.AccessToken, nil); st != http.StatusNotFound {
		t.Fatalf("RLS leak: expected 404 reading Tenant A messages, got %d", st)
	}
	if st, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodPost, env.server.URL+"/api/v1/conversations/"+sessA.ConversationID.String()+"/takeover", authB.AccessToken, map[string]any{"version": 1}); st != http.StatusNotFound {
		t.Fatalf("RLS leak: expected 404 taking over Tenant A conversation, got %d", st)
	}

	_, custsB := doJSONRequest[struct {
		Items []repository.Customer `json:"items"`
	}](t, http.MethodGet, env.server.URL+"/api/v1/customers", authB.AccessToken, nil)
	if len(custsB.Items) != 0 {
		t.Fatalf("RLS leak: Tenant B saw %d Tenant A customers", len(custsB.Items))
	}
	if st, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodGet, env.server.URL+"/api/v1/customers/"+consentA.CustomerID.String(), authB.AccessToken, nil); st != http.StatusNotFound {
		t.Fatalf("RLS leak: expected 404 reading Tenant A customer, got %d", st)
	}

	_, leadsB := doJSONRequest[struct {
		Items []repository.Lead `json:"items"`
	}](t, http.MethodGet, env.server.URL+"/api/v1/leads", authB.AccessToken, nil)
	if len(leadsB.Items) != 0 {
		t.Fatalf("RLS leak: Tenant B saw %d Tenant A leads", len(leadsB.Items))
	}
	if st, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodGet, env.server.URL+"/api/v1/leads/"+leadA.ID.String(), authB.AccessToken, nil); st != http.StatusNotFound {
		t.Fatalf("RLS leak: expected 404 reading Tenant A lead, got %d", st)
	}
	if st, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodGet, env.server.URL+"/api/v1/leads/"+leadA.ID.String()+"/activities", authB.AccessToken, nil); st != http.StatusNotFound {
		t.Fatalf("RLS leak: expected 404 reading Tenant A activities, got %d", st)
	}
}

func doJSONRequestWithHeaders[T any](t *testing.T, method, url string, headers map[string]string, body any) (int, T) {
	t.Helper()
	var zero T
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request %s %s: %v", method, url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNoContent {
		return resp.StatusCode, zero
	}
	var decoded T
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode response %s %s (status %d): %v", method, url, resp.StatusCode, err)
	}
	return resp.StatusCode, decoded
}

func readWSJSON(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()
	readCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := conn.Read(readCtx)
	if err != nil {
		t.Fatalf("read ws message: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("unmarshal ws message: %v", err)
	}
	return out
}

func readWSUntilType(t *testing.T, conn *websocket.Conn, expectedType string) map[string]any {
	t.Helper()
	for i := 0; i < 10; i++ {
		ev := readWSJSON(t, conn)
		if ev["type"] == expectedType {
			return ev
		}
	}
	t.Fatalf("did not receive ws event of type %q within 10 frames", expectedType)
	return nil
}
