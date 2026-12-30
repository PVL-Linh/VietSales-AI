package tests

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vietsales-ai/go-orchestrator/internal/auth"
	apierr "github.com/vietsales-ai/go-orchestrator/internal/pkg/errors"
	"github.com/vietsales-ai/go-orchestrator/internal/realtime"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
	"github.com/vietsales-ai/go-orchestrator/internal/worker"
)

func TestAdminUsersCRUDLastAdminGuardAndRBAC(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	suffix := uuid.NewString()[:8]
	tenantID := uuid.New()
	adminEmail := "u-admin-" + suffix + "@test.vn"
	mgrEmail := "u-mgr-" + suffix + "@test.vn"
	salesEmail := "u-sales-" + suffix + "@test.vn"
	password := "UsersPass!2026"

	seedTenantAndUsers(t, ctx, env.ownerPool, tenantID, "Users Tenant "+suffix, "usr-"+suffix, "Consent", []seedUserSpec{
		{email: adminEmail, fullName: "Primary Admin", role: "admin", password: password},
		{email: mgrEmail, fullName: "Sales Manager", role: "sales_manager", password: password},
		{email: salesEmail, fullName: "Sales Rep", role: "sales", password: password},
	})
	t.Cleanup(func() {
		cleanupTenantAndUsers(env.ownerPool, tenantID, []string{adminEmail, mgrEmail, salesEmail, "new-sales-" + suffix + "@test.vn"})
	})

	_, adminAuth := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{"email": adminEmail, "password": password})
	_, mgrAuth := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{"email": mgrEmail, "password": password})
	_, salesAuth := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{"email": salesEmail, "password": password})

	if st, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodGet, env.server.URL+"/api/v1/users", salesAuth.AccessToken, nil); st != http.StatusForbidden {
		t.Fatalf("expected 403 for sales GET /users, got %d", st)
	}
	if st, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodPost, env.server.URL+"/api/v1/users", mgrAuth.AccessToken, map[string]any{
		"email": "blocked@test.vn", "password": "Password!2026", "full_name": "Blocked", "role": "sales",
	}); st != http.StatusForbidden {
		t.Fatalf("expected 403 for sales_manager POST /users, got %d", st)
	}

	listSt, listResp := doJSONRequest[struct {
		Items []repository.TenantUser `json:"items"`
		Meta  repository.PageMeta     `json:"meta"`
	}](t, http.MethodGet, env.server.URL+"/api/v1/users", mgrAuth.AccessToken, nil)
	if listSt != http.StatusOK || len(listResp.Items) != 3 {
		t.Fatalf("expected 200 with 3 users for sales_manager, got %d len=%d", listSt, len(listResp.Items))
	}

	demoteLastSt, demoteErr := doJSONRequest[apierr.ErrorResponse](t, http.MethodPatch, env.server.URL+"/api/v1/users/"+adminAuth.User.ID.String(), adminAuth.AccessToken, map[string]any{
		"role": "sales",
	})
	if demoteLastSt != http.StatusConflict || demoteErr.Code != "LAST_ADMIN_PROTECTED" {
		t.Fatalf("expected 409 LAST_ADMIN_PROTECTED demoting last admin, got %d %+v", demoteLastSt, demoteErr)
	}

	disableLastSt, disableErr := doJSONRequest[apierr.ErrorResponse](t, http.MethodPatch, env.server.URL+"/api/v1/users/"+adminAuth.User.ID.String(), adminAuth.AccessToken, map[string]any{
		"status": "disabled",
	})
	if disableLastSt != http.StatusConflict || disableErr.Code != "LAST_ADMIN_PROTECTED" {
		t.Fatalf("expected 409 LAST_ADMIN_PROTECTED disabling last admin, got %d %+v", disableLastSt, disableErr)
	}

	selfDelSt, selfDelErr := doJSONRequest[apierr.ErrorResponse](t, http.MethodDelete, env.server.URL+"/api/v1/users/"+adminAuth.User.ID.String(), adminAuth.AccessToken, nil)
	if selfDelSt != http.StatusConflict || selfDelErr.Code != "CANNOT_DELETE_SELF" {
		t.Fatalf("expected 409 CANNOT_DELETE_SELF, got %d %+v", selfDelSt, selfDelErr)
	}

	newEmail := "new-sales-" + suffix + "@test.vn"
	createSt, createdUser := doJSONRequest[repository.TenantUser](t, http.MethodPost, env.server.URL+"/api/v1/users", adminAuth.AccessToken, map[string]any{
		"email":     newEmail,
		"password":  "NewUserPass!2026",
		"full_name": "Nhân Viên Mới",
		"role":      "sales",
	})
	if createSt != http.StatusCreated || createdUser.Role != "sales" {
		t.Fatalf("expected 201 created user, got %d %+v", createSt, createdUser)
	}

	_, newUserAuth := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{
		"email":    newEmail,
		"password": "NewUserPass!2026",
	})
	if newUserAuth.RefreshToken == "" {
		t.Fatalf("expected newly created user to login cleanly")
	}

	updSt, updUser := doJSONRequest[repository.TenantUser](t, http.MethodPatch, env.server.URL+"/api/v1/users/"+createdUser.ID.String(), adminAuth.AccessToken, map[string]any{
		"role": "sales_manager",
	})
	if updSt != http.StatusOK || updUser.Role != "sales_manager" {
		t.Fatalf("expected 200 role upgrade, got %d %+v", updSt, updUser)
	}

	delSt, _ := doJSONRequest[map[string]any](t, http.MethodDelete, env.server.URL+"/api/v1/users/"+createdUser.ID.String(), adminAuth.AccessToken, nil)
	if delSt != http.StatusNoContent {
		t.Fatalf("expected 204 delete user, got %d", delSt)
	}

	revokedSt, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/refresh", "", map[string]string{
		"refresh_token": newUserAuth.RefreshToken,
	})
	if revokedSt != http.StatusUnauthorized {
		t.Fatalf("expected deleted user's refresh token to be revoked in Valkey (401), got %d", revokedSt)
	}
}

func TestAnalyticsSummaryAndAuditLogsFiltering(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	suffix := uuid.NewString()[:8]
	tenantID := uuid.New()
	tenantBID := uuid.New()
	adminEmail := "ana-admin-" + suffix + "@test.vn"
	salesEmail := "ana-sales-" + suffix + "@test.vn"
	adminBEmail := "ana-admin-b-" + suffix + "@test.vn"
	password := "Analytics!2026"

	seedTenantAndUsers(t, ctx, env.ownerPool, tenantID, "Analytics Tenant "+suffix, "ana-"+suffix, "Consent", []seedUserSpec{
		{email: adminEmail, fullName: "Ana Admin", role: "admin", password: password},
		{email: salesEmail, fullName: "Ana Sales", role: "sales", password: password},
	})
	seedTenantAndUsers(t, ctx, env.ownerPool, tenantBID, "Analytics Tenant B "+suffix, "anab-"+suffix, "Consent B", []seedUserSpec{
		{email: adminBEmail, fullName: "Ana Admin B", role: "admin", password: password},
	})
	t.Cleanup(func() {
		cleanupTenantAndUsers(env.ownerPool, tenantID, []string{adminEmail, salesEmail})
		cleanupTenantAndUsers(env.ownerPool, tenantBID, []string{adminBEmail})
	})

	_, adminAuth := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{"email": adminEmail, "password": password})
	_, salesAuth := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{"email": salesEmail, "password": password})
	_, adminBAuth := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{"email": adminBEmail, "password": password})

	custID := uuid.New()
	convAI := uuid.New()
	convWait := uuid.New()
	if _, err := env.ownerPool.Exec(ctx, `
		INSERT INTO public.customers (id, tenant_id, name, phone, consent_at)
		VALUES ($1, $2, 'Khách Hàng Analytics', '0901112222', now())
	`, custID, tenantID); err != nil {
		t.Fatalf("seed customer: %v", err)
	}
	if _, err := env.ownerPool.Exec(ctx, `
		INSERT INTO public.conversations (id, tenant_id, customer_id, widget_session_id, status, version)
		VALUES ($1, $2, $3, 'ws-ai-1', 'ai_active', 1),
		       ($4, $2, $3, 'ws-wait-1', 'waiting_human', 2)
	`, convAI, tenantID, custID, convWait); err != nil {
		t.Fatalf("seed conversations: %v", err)
	}
	if _, err := env.ownerPool.Exec(ctx, `
		INSERT INTO public.handoff_events (tenant_id, conversation_id, from_status, to_status, reason, triggered_by)
		VALUES ($1, $2, 'ai_active', 'waiting_human', 'complex_customization', 'ai')
	`, tenantID, convWait); err != nil {
		t.Fatalf("seed handoff_event: %v", err)
	}
	if _, err := env.ownerPool.Exec(ctx, `
		INSERT INTO public.messages (tenant_id, conversation_id, sender_type, content, metadata)
		VALUES ($1, $2, 'ai', 'Giá 38.5tr', '{"intent":"price_inquiry"}'::jsonb),
		       ($1, $2, 'ai', 'Còn 7 bộ', '{"intent":"price_inquiry"}'::jsonb),
		       ($1, $3, 'ai', 'Bảo hành 5 năm', '{"intent":"warranty_and_policy"}'::jsonb)
	`, tenantID, convAI, convWait); err != nil {
		t.Fatalf("seed ai intent messages: %v", err)
	}
	if _, err := env.ownerPool.Exec(ctx, `
		INSERT INTO public.leads (tenant_id, customer_id, conversation_id, status, interest, budget, score)
		VALUES ($1, $2, $3, 'consulting', 'Sofa Oslo', 38500000, 85)
	`, tenantID, custID, convAI); err != nil {
		t.Fatalf("seed lead: %v", err)
	}
	for _, lat := range []int{100, 200, 300, 400, 1000} {
		if _, err := env.ownerPool.Exec(ctx, `
			INSERT INTO public.agent_runs (tenant_id, conversation_id, model, prompt_version, latency_ms, status)
			VALUES ($1, $2, 'qwen', 'v1.0', $3, 'completed')
		`, tenantID, convAI, lat); err != nil {
			t.Fatalf("seed agent_run: %v", err)
		}
	}

	anaSt, summary := doJSONRequest[repository.AnalyticsSummary](t, http.MethodGet, env.server.URL+"/api/v1/analytics/summary?range=7d", salesAuth.AccessToken, nil)
	if anaSt != http.StatusOK {
		t.Fatalf("expected 200 analytics summary for sales, got %d", anaSt)
	}
	if summary.TotalConversations != 2 || summary.AIResolvedConversations != 1 || summary.HandoffConversations != 1 || summary.AIResolutionRate != 50 {
		t.Fatalf("unexpected conversation KPIs: %+v", summary)
	}
	if summary.QualifiedLeads != 1 || summary.VerifiedConsentRate != 100 {
		t.Fatalf("unexpected lead/consent KPIs: %+v", summary)
	}
	if summary.P95ResponseTimeMS < 800 || summary.P95ResponseTimeMS > 1000 {
		t.Fatalf("expected p95_response_time_ms near 880ms, got %d", summary.P95ResponseTimeMS)
	}
	if len(summary.DailySeries) < 7 || len(summary.TopIntents) < 2 || summary.TopIntents[0].Intent != "price_inquiry" || len(summary.LongestWaiting) != 1 {
		t.Fatalf("unexpected series/intents/waiting: daily=%d intents=%+v waiting=%+v", len(summary.DailySeries), summary.TopIntents, summary.LongestWaiting)
	}

	_, _ = doJSONRequest[repository.Warehouse](t, http.MethodPost, env.server.URL+"/api/v1/warehouses", adminAuth.AccessToken, map[string]any{
		"code": "KHO-AUDIT",
		"name": "Kho Audit Test",
	})

	if st, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodGet, env.server.URL+"/api/v1/audit-logs", salesAuth.AccessToken, nil); st != http.StatusForbidden {
		t.Fatalf("expected 403 for sales GET /audit-logs, got %d", st)
	}

	fromStr := url.QueryEscape(time.Now().UTC().Add(-5 * time.Minute).Format(time.RFC3339))
	auditURL := env.server.URL + "/api/v1/audit-logs?action=warehouse.create&resource_type=warehouse&actor_id=" + adminAuth.User.ID.String() + "&from=" + fromStr
	auditSt, auditResp := doJSONRequest[struct {
		Items []repository.AuditLogItem `json:"items"`
		Meta  repository.PageMeta       `json:"meta"`
	}](t, http.MethodGet, auditURL, adminAuth.AccessToken, nil)
	if auditSt != http.StatusOK || len(auditResp.Items) != 1 || auditResp.Items[0].Action != "warehouse.create" {
		t.Fatalf("expected 1 filtered audit log, got status=%d items=%+v", auditSt, auditResp.Items)
	}

	_, auditB := doJSONRequest[struct {
		Items []repository.AuditLogItem `json:"items"`
	}](t, http.MethodGet, env.server.URL+"/api/v1/audit-logs?action=warehouse.create", adminBAuth.AccessToken, nil)
	if len(auditB.Items) != 0 {
		t.Fatalf("RLS leak: Tenant B saw %d of Tenant A's audit logs", len(auditB.Items))
	}
}

func TestCORSPreflightOutboxAndHandoffTimeoutSweep(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	suffix := uuid.NewString()[:8]
	tenantID := uuid.New()
	slug := "ops-" + suffix
	adminEmail := "ops-admin-" + suffix + "@test.vn"
	password := "OpsPass!2026"

	seedTenantAndUsers(t, ctx, env.ownerPool, tenantID, "Ops Tenant "+suffix, slug, "Consent", []seedUserSpec{
		{email: adminEmail, fullName: "Ops Admin", role: "admin", password: password},
	})
	t.Cleanup(func() {
		cleanupTenantAndUsers(env.ownerPool, tenantID, []string{adminEmail})
	})

	reqAllowedDash, _ := http.NewRequest(http.MethodOptions, env.server.URL+"/api/v1/products", nil)
	reqAllowedDash.Header.Set("Origin", "http://localhost:3000")
	respDash, err := http.DefaultClient.Do(reqAllowedDash)
	if err != nil {
		t.Fatalf("dashboard preflight: %v", err)
	}
	respDash.Body.Close()
	if respDash.StatusCode != http.StatusNoContent || respDash.Header.Get("Access-Control-Allow-Origin") != "http://localhost:3000" {
		t.Fatalf("expected 204 CORS for http://localhost:3000, got %d header=%q", respDash.StatusCode, respDash.Header.Get("Access-Control-Allow-Origin"))
	}

	reqBadDash, _ := http.NewRequest(http.MethodOptions, env.server.URL+"/api/v1/products", nil)
	reqBadDash.Header.Set("Origin", "https://attacker.example")
	respBadDash, err := http.DefaultClient.Do(reqBadDash)
	if err != nil {
		t.Fatalf("bad dashboard preflight: %v", err)
	}
	respBadDash.Body.Close()
	if respBadDash.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 CORS for disallowed dashboard origin, got %d", respBadDash.StatusCode)
	}

	reqWidgetOK, _ := http.NewRequest(http.MethodOptions, env.server.URL+"/api/v1/widget/sessions?tenant_slug="+slug, nil)
	reqWidgetOK.Header.Set("Origin", "https://example.vn")
	respWidgetOK, err := http.DefaultClient.Do(reqWidgetOK)
	if err != nil {
		t.Fatalf("widget preflight: %v", err)
	}
	respWidgetOK.Body.Close()
	if respWidgetOK.StatusCode != http.StatusNoContent || respWidgetOK.Header.Get("Access-Control-Allow-Origin") != "https://example.vn" {
		t.Fatalf("expected 204 dynamic widget CORS for https://example.vn, got %d header=%q", respWidgetOK.StatusCode, respWidgetOK.Header.Get("Access-Control-Allow-Origin"))
	}

	reqWidgetBad, _ := http.NewRequest(http.MethodOptions, env.server.URL+"/api/v1/widget/sessions?tenant_slug="+slug, nil)
	reqWidgetBad.Header.Set("Origin", "https://evil-widget.example")
	respWidgetBad, err := http.DefaultClient.Do(reqWidgetBad)
	if err != nil {
		t.Fatalf("bad widget preflight: %v", err)
	}
	respWidgetBad.Body.Close()
	if respWidgetBad.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for disallowed widget preflight origin, got %d", respWidgetBad.StatusCode)
	}

	outboxID := uuid.New()
	if _, err := env.ownerPool.Exec(ctx, `
		INSERT INTO public.outbox_events (id, tenant_id, aggregate_type, aggregate_id, event_type, payload, status)
		VALUES ($1, $2, 'lead', $3, 'lead.created', '{"score":90}'::jsonb, 'pending')
	`, outboxID, tenantID, uuid.New()); err != nil {
		t.Fatalf("seed outbox event: %v", err)
	}

	outboxWorker := worker.NewOutboxWorker(env.appPool, env.valkey, nil)
	pubCount, failCount, err := outboxWorker.RunOnce(ctx)
	if err != nil || pubCount < 1 || failCount != 0 {
		t.Fatalf("expected OutboxWorker.RunOnce to publish >=1 event with 0 failures, got pub=%d fail=%d err=%v", pubCount, failCount, err)
	}
	var outboxStatus string
	var publishedAt *time.Time
	if err := env.ownerPool.QueryRow(ctx, `SELECT status, published_at FROM public.outbox_events WHERE id = $1`, outboxID).Scan(&outboxStatus, &publishedAt); err != nil {
		t.Fatalf("query outbox status: %v", err)
	}
	if outboxStatus != "published" || publishedAt == nil {
		t.Fatalf("expected outbox status=published with published_at, got status=%q published_at=%v", outboxStatus, publishedAt)
	}

	staleConvID := uuid.New()
	if _, err := env.ownerPool.Exec(ctx, `
		INSERT INTO public.conversations (id, tenant_id, widget_session_id, status, version, updated_at)
		VALUES ($1, $2, 'ws-stale-timeout', 'waiting_human', 2, now() - interval '600 seconds')
	`, staleConvID, tenantID); err != nil {
		t.Fatalf("seed stale waiting_human conversation: %v", err)
	}

	sweeper := worker.NewHandoffTimeoutSweeper(env.appPool, realtime.NewHub(env.valkey), nil)
	sweptCount, err := sweeper.RunOnce(ctx)
	if err != nil || sweptCount < 1 {
		t.Fatalf("expected HandoffTimeoutSweeper to sweep >=1 conversation, got %d err=%v", sweptCount, err)
	}
	var newStatus string
	var newVersion int
	if err := env.ownerPool.QueryRow(ctx, `SELECT status, version FROM public.conversations WHERE id = $1`, staleConvID).Scan(&newStatus, &newVersion); err != nil {
		t.Fatalf("query swept conversation: %v", err)
	}
	if newStatus != "follow_up" || newVersion != 3 {
		t.Fatalf("expected swept conversation follow_up v3, got status=%q v=%d", newStatus, newVersion)
	}
	var sysEventCount int
	if err := env.ownerPool.QueryRow(ctx, `
		SELECT count(*) FROM public.handoff_events
		WHERE conversation_id = $1 AND from_status = 'waiting_human' AND to_status = 'follow_up' AND triggered_by = 'system'
	`, staleConvID).Scan(&sysEventCount); err != nil {
		t.Fatalf("query system handoff_event: %v", err)
	}
	if sysEventCount != 1 {
		t.Fatalf("expected 1 system handoff_event logged on timeout sweep, got %d", sysEventCount)
	}
}
