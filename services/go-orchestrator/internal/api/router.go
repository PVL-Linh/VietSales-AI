package api

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/vietsales-ai/go-orchestrator/internal/api/handlers"
	"github.com/vietsales-ai/go-orchestrator/internal/auth"
	"github.com/vietsales-ai/go-orchestrator/internal/middleware"
	"github.com/vietsales-ai/go-orchestrator/internal/orchestrator"
	apierr "github.com/vietsales-ai/go-orchestrator/internal/pkg/errors"
	"github.com/vietsales-ai/go-orchestrator/internal/pkg/storage"
	"github.com/vietsales-ai/go-orchestrator/internal/queue"
	"github.com/vietsales-ai/go-orchestrator/internal/realtime"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
	"github.com/vietsales-ai/go-orchestrator/internal/service"
)

type RouterDeps struct {
	Pool                    *pgxpool.Pool
	Valkey                  *redis.Client
	TokenManager            *auth.TokenManager
	Logger                  *slog.Logger
	Hub                     *realtime.Hub
	Orchestrator            orchestrator.AIOrchestrator
	ObjectStore             storage.ObjectStore
	KnowledgeSearcher       repository.KnowledgeSearcher
	InternalServiceSecret   string
	DashboardAllowedOrigins []string
}

func NewRouter(deps RouterDeps) http.Handler {
	r := chi.NewRouter()
	metrics := middleware.NewMetrics()

	authService := auth.NewService(deps.Pool, deps.Valkey, deps.TokenManager)
	settingsRepo := repository.NewSettingsRepository(deps.Pool)
	catalogRepo := repository.NewCatalogRepository(deps.Pool)
	convRepo := repository.NewConversationRepository(deps.Pool)
	crmRepo := repository.NewCRMRepository(deps.Pool)
	kbRepo := repository.NewKnowledgeRepository(deps.Pool)
	toolRepo := repository.NewToolGatewayRepository(deps.Pool)
	adminRepo := repository.NewAdminRepository(deps.Pool)
	importService := service.NewImportService(deps.Pool)
	streamProducer := queue.NewStreamProducer(deps.Valkey)

	r.Use(middleware.RequestID)
	r.Use(chimiddleware.Recoverer)
	r.Use(middleware.CORS(deps.DashboardAllowedOrigins, deps.TokenManager, convRepo, settingsRepo))
	r.Use(metrics.Middleware)
	r.Use(middleware.StructuredLogger(deps.Logger))

	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		apierr.WriteError(w, http.StatusNotFound, "NOT_FOUND", "Endpoint not found", middleware.GetRequestID(req.Context()))
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, req *http.Request) {
		apierr.WriteError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "HTTP method not allowed", middleware.GetRequestID(req.Context()))
	})

	hub := deps.Hub
	if hub == nil {
		hub = realtime.NewHub(deps.Valkey)
	}
	orch := deps.Orchestrator
	if orch == nil {
		orch = orchestrator.NewStubOrchestrator(deps.Valkey, nil)
	}

	healthHandler := handlers.NewHealthHandler(deps.Pool, deps.Valkey)
	authHandler := handlers.NewAuthHandler(authService)
	settingsHandler := handlers.NewSettingsHandler(settingsRepo)
	catalogHandler := handlers.NewCatalogHandler(catalogRepo, importService)
	widgetHandler := handlers.NewWidgetHandler(convRepo, settingsRepo, deps.TokenManager, hub, orch)
	convHandler := handlers.NewConversationHandler(convRepo, hub, orch)
	crmHandler := handlers.NewCRMHandler(crmRepo)
	kbHandler := handlers.NewKnowledgeHandler(kbRepo, deps.ObjectStore, streamProducer)
	toolGatewayHandler := handlers.NewToolGatewayHandler(toolRepo, kbRepo, deps.KnowledgeSearcher, hub)
	adminHandler := handlers.NewAdminHandler(adminRepo, authService)

	r.Route("/internal/v1", func(internal chi.Router) {
		internal.Group(func(runScoped chi.Router) {
			runScoped.Use(middleware.RunTokenAuth(deps.TokenManager))
			runScoped.Post("/tools/{tool_name}", toolGatewayHandler.ExecuteTool)
		})
		internal.Group(func(serviceScoped chi.Router) {
			serviceScoped.Use(middleware.InternalServiceAuth(deps.InternalServiceSecret))
			serviceScoped.Patch("/knowledge/documents/{id}/ingestion-status", kbHandler.UpdateIngestionStatus)
		})
	})

	r.Route("/api/v1", func(v1 chi.Router) {
		v1.Get("/health", healthHandler.Health)
		v1.Handle("/metrics", metrics.Handler())

		v1.Post("/auth/login", authHandler.Login)
		v1.Post("/auth/refresh", authHandler.Refresh)

		v1.Post("/widget/sessions", widgetHandler.CreateSession)
		v1.Group(func(widget chi.Router) {
			widget.Use(middleware.WidgetAuth(deps.TokenManager, settingsRepo))
			widget.Post("/widget/consent", widgetHandler.SubmitConsent)
			widget.Get("/widget/ws", widgetHandler.ConnectWebSocket)
		})

		v1.Group(func(protected chi.Router) {
			protected.Use(middleware.JWTAuth(deps.TokenManager))

			protected.Post("/auth/logout", authHandler.Logout)
			protected.Get("/auth/me", authHandler.Me)

			protected.Group(func(allRoles chi.Router) {
				allRoles.Use(middleware.RequireRoles(middleware.RoleAdmin, middleware.RoleSalesManager, middleware.RoleSales))
				allRoles.Get("/categories", catalogHandler.ListCategories)
				allRoles.Get("/categories/{id}", catalogHandler.GetCategory)
				allRoles.Get("/products", catalogHandler.ListProducts)
				allRoles.Get("/products/{id}", catalogHandler.GetProduct)
				allRoles.Get("/products/{id}/variants", catalogHandler.ListVariants)
				allRoles.Get("/products/{id}/variants/{variantId}", catalogHandler.GetVariant)
				allRoles.Get("/warehouses", catalogHandler.ListWarehouses)
				allRoles.Get("/warehouses/{id}", catalogHandler.GetWarehouse)
				allRoles.Get("/imports/{id}", catalogHandler.GetImportJob)

				allRoles.Get("/conversations", convHandler.ListConversations)
				allRoles.Get("/conversations/{id}/messages", convHandler.ListMessages)
				allRoles.Post("/conversations/{id}/messages", convHandler.SendAgentMessage)
				allRoles.Post("/conversations/{id}/takeover", convHandler.Takeover)
				allRoles.Post("/conversations/{id}/release", convHandler.Release)
				allRoles.Post("/conversations/{id}/close", convHandler.Close)
				allRoles.Get("/conversations/{id}/ws", convHandler.ConnectAgentWebSocket)

				allRoles.Get("/customers", crmHandler.ListCustomers)
				allRoles.Post("/customers", crmHandler.CreateCustomer)
				allRoles.Get("/customers/{id}", crmHandler.GetCustomer)
				allRoles.Patch("/customers/{id}", crmHandler.UpdateCustomer)

				allRoles.Get("/leads", crmHandler.ListLeads)
				allRoles.Post("/leads", crmHandler.CreateLead)
				allRoles.Get("/leads/{id}", crmHandler.GetLead)
				allRoles.Patch("/leads/{id}", crmHandler.UpdateLead)
				allRoles.Get("/leads/{id}/activities", crmHandler.ListLeadActivities)
				allRoles.Post("/leads/{id}/activities", crmHandler.CreateLeadActivity)

				allRoles.Get("/knowledge/documents", kbHandler.ListDocuments)
				allRoles.Get("/knowledge/documents/{id}", kbHandler.GetDocument)

				allRoles.Get("/analytics/summary", adminHandler.GetAnalyticsSummary)
			})

			protected.Group(func(adminOrManager chi.Router) {
				adminOrManager.Use(middleware.RequireRoles(middleware.RoleAdmin, middleware.RoleSalesManager))
				adminOrManager.Get("/settings", settingsHandler.Get)
				adminOrManager.Patch("/settings", settingsHandler.Update)

				adminOrManager.Get("/users", adminHandler.ListUsers)
				adminOrManager.Get("/users/{id}", adminHandler.GetUser)
				adminOrManager.Get("/audit-logs", adminHandler.ListAuditLogs)

				adminOrManager.Post("/categories", catalogHandler.CreateCategory)
				adminOrManager.Patch("/categories/{id}", catalogHandler.UpdateCategory)
				adminOrManager.Delete("/categories/{id}", catalogHandler.DeleteCategory)

				adminOrManager.Post("/products", catalogHandler.CreateProduct)
				adminOrManager.Patch("/products/{id}", catalogHandler.UpdateProduct)
				adminOrManager.Delete("/products/{id}", catalogHandler.DeleteProduct)

				adminOrManager.Post("/products/{id}/variants", catalogHandler.CreateVariant)
				adminOrManager.Patch("/products/{id}/variants/{variantId}", catalogHandler.UpdateVariant)
				adminOrManager.Delete("/products/{id}/variants/{variantId}", catalogHandler.DeleteVariant)

				adminOrManager.Post("/warehouses", catalogHandler.CreateWarehouse)
				adminOrManager.Patch("/warehouses/{id}", catalogHandler.UpdateWarehouse)
				adminOrManager.Delete("/warehouses/{id}", catalogHandler.DeleteWarehouse)

				adminOrManager.Put("/inventory", catalogHandler.UpsertInventory)
				adminOrManager.Post("/imports", catalogHandler.UploadImport)

				adminOrManager.Post("/conversations/{id}/assign", convHandler.Assign)

				adminOrManager.Delete("/customers/{id}", crmHandler.DeleteCustomer)
				adminOrManager.Delete("/leads/{id}", crmHandler.DeleteLead)

				adminOrManager.Post("/knowledge/documents", kbHandler.UploadDocument)
				adminOrManager.Post("/knowledge/documents/{id}/approve", kbHandler.ApproveDocument)
				adminOrManager.Delete("/knowledge/documents/{id}", kbHandler.DeleteDocument)
			})

			protected.Group(func(adminOnly chi.Router) {
				adminOnly.Use(middleware.RequireRoles(middleware.RoleAdmin))
				adminOnly.Post("/users", adminHandler.CreateUser)
				adminOnly.Patch("/users/{id}", adminHandler.UpdateUser)
				adminOnly.Delete("/users/{id}", adminHandler.DeleteUser)
			})
		})
	})

	return r
}
