package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/vietsales-ai/go-orchestrator/internal/api"
	"github.com/vietsales-ai/go-orchestrator/internal/auth"
	"github.com/vietsales-ai/go-orchestrator/internal/db"
	apierr "github.com/vietsales-ai/go-orchestrator/internal/pkg/errors"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
)

type testEnv struct {
	appPool   *pgxpool.Pool
	ownerPool *pgxpool.Pool
	valkey    *redis.Client
	server    *httptest.Server
}

func setupTestEnv(t *testing.T) *testEnv {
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

	var bypassRLS bool
	if err := appPool.QueryRow(ctx, "SELECT rolbypassrls FROM pg_roles WHERE rolname = current_user").Scan(&bypassRLS); err != nil {
		appPool.Close()
		ownerPool.Close()
		t.Fatalf("check app role bypassrls: %v", err)
	}
	if bypassRLS {
		appPool.Close()
		ownerPool.Close()
		t.Fatalf("DATABASE_URL must use a non-BYPASSRLS role (vietsales_app)")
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

	tokenManager := auth.NewTokenManager("test_jwt_secret_key_for_vietsales_ai_sprint1_32b", 15*time.Minute, 24*time.Hour)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	router := api.NewRouter(api.RouterDeps{
		Pool:         appPool,
		Valkey:       valkey,
		TokenManager: tokenManager,
		Logger:       logger,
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

func TestPasswordHashing(t *testing.T) {
	hash, err := auth.HashPassword("StrongFurniture!2026")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	ok, err := auth.VerifyPassword("StrongFurniture!2026", hash)
	if err != nil || !ok {
		t.Fatalf("expected password verification to succeed, got ok=%v err=%v", ok, err)
	}
	wrong, err := auth.VerifyPassword("WrongPassword!2026", hash)
	if err != nil || wrong {
		t.Fatalf("expected wrong password to fail, got wrong=%v err=%v", wrong, err)
	}
}

func TestHealthAndMetrics(t *testing.T) {
	env := setupTestEnv(t)

	resp, err := http.Get(env.server.URL + "/api/v1/health")
	if err != nil {
		t.Fatalf("get health: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on health, got %d", resp.StatusCode)
	}
	var payload struct {
		Status string            `json:"status"`
		Checks map[string]string `json:"checks"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if payload.Status != "ok" || payload.Checks["postgres"] != "ok" || payload.Checks["redis"] != "ok" {
		t.Fatalf("unexpected health response: %+v", payload)
	}

	mResp, err := http.Get(env.server.URL + "/api/v1/metrics")
	if err != nil {
		t.Fatalf("get metrics: %v", err)
	}
	defer mResp.Body.Close()
	if mResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on metrics, got %d", mResp.StatusCode)
	}
	bodyBytes, _ := io.ReadAll(mResp.Body)
	if !strings.Contains(string(bodyBytes), "vietsales_http_requests_total") {
		t.Fatalf("expected prometheus counter in /metrics output")
	}
}

func TestAuthLifecycleAndRBAC(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	suffix := uuid.NewString()[:8]
	tenantID := uuid.New()
	adminEmail := "admin-" + suffix + "@minhkhang.test"
	salesEmail := "sales-" + suffix + "@minhkhang.test"
	password := "SecureTest!2026"

	seedTenantAndUsers(t, ctx, env.ownerPool, tenantID, "Minh Khang Auth "+suffix, "mk-auth-"+suffix, "Consent Auth "+suffix, []seedUserSpec{
		{email: adminEmail, fullName: "Admin Auth", role: "admin", password: password},
		{email: salesEmail, fullName: "Sales Auth", role: "sales", password: password},
	})
	t.Cleanup(func() {
		cleanupTenantAndUsers(env.ownerPool, tenantID, []string{adminEmail, salesEmail})
	})

	badStatus, badErr := doJSONRequest[apierr.ErrorResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{
		"email":    adminEmail,
		"password": "WrongPassword",
	})
	if badStatus != http.StatusUnauthorized || badErr.Code != "UNAUTHORIZED" || badErr.RequestID == "" {
		t.Fatalf("expected 401 unified ErrorResponse, got status=%d body=%+v", badStatus, badErr)
	}

	loginStatus, adminAuth := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{
		"email":    strings.ToUpper(adminEmail),
		"password": password,
	})
	if loginStatus != http.StatusOK {
		t.Fatalf("expected 200 login, got %d", loginStatus)
	}
	if adminAuth.ActiveTenant.TenantID != tenantID || adminAuth.ActiveTenant.Role != "admin" {
		t.Fatalf("unexpected active tenant claims: %+v", adminAuth.ActiveTenant)
	}

	refreshAsAccessStatus, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodGet, env.server.URL+"/api/v1/auth/me", adminAuth.RefreshToken, nil)
	if refreshAsAccessStatus != http.StatusUnauthorized {
		t.Fatalf("expected refresh token rejected as Bearer access token, got %d", refreshAsAccessStatus)
	}

	refreshStatus, rotated := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/refresh", "", map[string]string{
		"refresh_token": adminAuth.RefreshToken,
	})
	if refreshStatus != http.StatusOK || rotated.AccessToken == "" || rotated.RefreshToken == adminAuth.RefreshToken {
		t.Fatalf("expected 200 rotated token bundle, got status=%d", refreshStatus)
	}

	replayStatus, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/refresh", "", map[string]string{
		"refresh_token": adminAuth.RefreshToken,
	})
	if replayStatus != http.StatusUnauthorized {
		t.Fatalf("expected 401 on replayed old refresh token, got %d", replayStatus)
	}

	logoutStatus, _ := doJSONRequest[map[string]any](t, http.MethodPost, env.server.URL+"/api/v1/auth/logout", rotated.AccessToken, map[string]string{
		"refresh_token": rotated.RefreshToken,
	})
	if logoutStatus != http.StatusNoContent {
		t.Fatalf("expected 204 on logout, got %d", logoutStatus)
	}

	afterLogoutStatus, _ := doJSONRequest[apierr.ErrorResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/refresh", "", map[string]string{
		"refresh_token": rotated.RefreshToken,
	})
	if afterLogoutStatus != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout revocation, got %d", afterLogoutStatus)
	}

	salesLoginStatus, salesAuth := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{
		"email":    salesEmail,
		"password": password,
	})
	if salesLoginStatus != http.StatusOK || salesAuth.ActiveTenant.Role != "sales" {
		t.Fatalf("expected sales login 200, got %d", salesLoginStatus)
	}

	meStatus, meResp := doJSONRequest[auth.MeResponse](t, http.MethodGet, env.server.URL+"/api/v1/auth/me", salesAuth.AccessToken, nil)
	if meStatus != http.StatusOK || meResp.Tenant.TenantID != tenantID || meResp.Tenant.Role != "sales" {
		t.Fatalf("expected sales /auth/me 200, got %d %+v", meStatus, meResp)
	}

	rbacStatus, rbacErr := doJSONRequest[apierr.ErrorResponse](t, http.MethodGet, env.server.URL+"/api/v1/settings", salesAuth.AccessToken, nil)
	if rbacStatus != http.StatusForbidden || rbacErr.Code != "FORBIDDEN" || rbacErr.RequestID == "" {
		t.Fatalf("expected 403 FORBIDDEN for sales role on /settings, got status=%d body=%+v", rbacStatus, rbacErr)
	}
}

func TestCrossTenantRLSIsolation(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()

	suffix := uuid.NewString()[:8]
	tenantAID := uuid.New()
	tenantBID := uuid.New()
	adminAEmail := "admin-a-" + suffix + "@tenanta.test"
	adminBEmail := "admin-b-" + suffix + "@tenantb.test"
	password := "IsolationPass!2026"
	consentA := "Tenant A PDPL Consent " + suffix
	consentB := "Tenant B PDPL Consent " + suffix

	seedTenantAndUsers(t, ctx, env.ownerPool, tenantAID, "Tenant A "+suffix, "tenant-a-"+suffix, consentA, []seedUserSpec{
		{email: adminAEmail, fullName: "Admin A", role: "admin", password: password},
	})
	seedTenantAndUsers(t, ctx, env.ownerPool, tenantBID, "Tenant B "+suffix, "tenant-b-"+suffix, consentB, []seedUserSpec{
		{email: adminBEmail, fullName: "Admin B", role: "admin", password: password},
	})

	prodAID := uuid.New()
	prodBID := uuid.New()
	if _, err := env.ownerPool.Exec(ctx, `
		INSERT INTO public.products (id, tenant_id, name, style, room_type)
		VALUES ($1, $2, 'Oslo L-Shaped Sofa', 'Modern', 'living_room'),
		       ($3, $4, 'Secret Tenant B Dining Table', 'Nordic', 'dining_room')
	`, prodAID, tenantAID, prodBID, tenantBID); err != nil {
		t.Fatalf("seed cross-tenant products: %v", err)
	}

	t.Cleanup(func() {
		cleanupTenantAndUsers(env.ownerPool, tenantAID, []string{adminAEmail})
		cleanupTenantAndUsers(env.ownerPool, tenantBID, []string{adminBEmail})
	})

	var leakedSettings int
	if err := env.appPool.QueryRow(ctx, "SELECT count(*) FROM public.tenant_settings").Scan(&leakedSettings); err != nil {
		t.Fatalf("query unset rls tenant_settings: %v", err)
	}
	if leakedSettings != 0 {
		t.Fatalf("fail-closed RLS violation: expected 0 tenant_settings without tenant context, got %d", leakedSettings)
	}

	_, authA := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{
		"email":    adminAEmail,
		"password": password,
	})
	_, authB := doJSONRequest[auth.AuthTokenResponse](t, http.MethodPost, env.server.URL+"/api/v1/auth/login", "", map[string]string{
		"email":    adminBEmail,
		"password": password,
	})

	statusA, settingsA := doJSONRequest[repository.TenantSettings](t, http.MethodGet, env.server.URL+"/api/v1/settings", authA.AccessToken, nil)
	if statusA != http.StatusOK || settingsA.ConsentText != consentA {
		t.Fatalf("expected Tenant A settings %q, got status=%d consent=%q", consentA, statusA, settingsA.ConsentText)
	}

	updatedConsentA := "Updated Tenant A Consent " + suffix
	patchStatus, patchedA := doJSONRequest[repository.TenantSettings](t, http.MethodPatch, env.server.URL+"/api/v1/settings", authA.AccessToken, map[string]any{
		"consent_text":        updatedConsentA,
		"handoff_timeout_sec": 180,
	})
	if patchStatus != http.StatusOK || patchedA.ConsentText != updatedConsentA || patchedA.HandoffTimeoutSec != 180 {
		t.Fatalf("expected Tenant A PATCH 200, got status=%d body=%+v", patchStatus, patchedA)
	}

	statusB, settingsB := doJSONRequest[repository.TenantSettings](t, http.MethodGet, env.server.URL+"/api/v1/settings", authB.AccessToken, nil)
	if statusB != http.StatusOK || settingsB.ConsentText != consentB || settingsB.HandoffTimeoutSec != 300 {
		t.Fatalf("cross-tenant mutation leak detected! Tenant B settings=%+v", settingsB)
	}

	err := db.WithTenantTx(ctx, env.appPool, tenantAID, func(tx pgx.Tx) error {
		var visibleCount int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM public.products").Scan(&visibleCount); err != nil {
			return err
		}
		if visibleCount != 1 {
			t.Fatalf("expected Tenant A to see exactly 1 product, got %d", visibleCount)
		}

		var crossCount int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM public.products WHERE id = $1", prodBID).Scan(&crossCount); err != nil {
			return err
		}
		if crossCount != 0 {
			t.Fatalf("cross-tenant read leak: Tenant A read Tenant B product")
		}

		tag, err := tx.Exec(ctx, "UPDATE public.products SET name = 'Tampered' WHERE id = $1", prodBID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 0 {
			t.Fatalf("cross-tenant update leak: affected %d rows", tag.RowsAffected())
		}

		delTag, err := tx.Exec(ctx, "DELETE FROM public.products WHERE id = $1", prodBID)
		if err != nil {
			return err
		}
		if delTag.RowsAffected() != 0 {
			t.Fatalf("cross-tenant delete leak: affected %d rows", delTag.RowsAffected())
		}

		return nil
	})
	if err != nil {
		t.Fatalf("tenant A tx failed: %v", err)
	}

	insertErr := db.WithTenantTx(ctx, env.appPool, tenantAID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "INSERT INTO public.products (tenant_id, name) VALUES ($1, 'Injected Product')", tenantBID)
		return err
	})
	var pgErr *pgconn.PgError
	if !errors.As(insertErr, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("expected PostgreSQL RLS 42501 error on cross-tenant INSERT, got: %v", insertErr)
	}
}

type seedUserSpec struct {
	email    string
	fullName string
	role     string
	password string
}

func seedTenantAndUsers(t *testing.T, ctx context.Context, ownerPool *pgxpool.Pool, tenantID uuid.UUID, name, slug, consentText string, users []seedUserSpec) {
	t.Helper()
	err := db.WithTx(ctx, ownerPool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO public.tenants (id, name, slug, status)
			VALUES ($1, $2, $3, 'active')
		`, tenantID, name, slug); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO public.tenant_settings (tenant_id, working_hours, handoff_timeout_sec, allowed_domains, consent_text)
			VALUES ($1, '{"timezone":"Asia/Ho_Chi_Minh"}'::jsonb, 300, ARRAY['https://example.vn'], $2)
		`, tenantID, consentText); err != nil {
			return err
		}
		for _, u := range users {
			hash, err := auth.HashPassword(u.password)
			if err != nil {
				return err
			}
			userID := uuid.New()
			if _, err := tx.Exec(ctx, `
				INSERT INTO public.users (id, email, password_hash, full_name, status)
				VALUES ($1, $2, $3, $4, 'active')
			`, userID, u.email, hash, u.fullName); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO public.tenant_members (tenant_id, user_id, role)
				VALUES ($1, $2, $3)
			`, tenantID, userID, u.role); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed test fixtures: %v", err)
	}
}

func cleanupTenantAndUsers(ownerPool *pgxpool.Pool, tenantID uuid.UUID, emails []string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = ownerPool.Exec(ctx, "DELETE FROM public.tenants WHERE id = $1", tenantID)
	for _, email := range emails {
		_, _ = ownerPool.Exec(ctx, "DELETE FROM public.users WHERE email = $1", email)
	}
}

func doJSONRequest[T any](t *testing.T, method, url, bearerToken string, body any) (int, T) {
	t.Helper()
	var zero T
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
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
	if bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("execute request %s %s: %v", method, url, err)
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
