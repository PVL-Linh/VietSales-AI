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
	apierr "github.com/vietsales-ai/go-orchestrator/internal/pkg/errors"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
)

type RouterDeps struct {
	Pool         *pgxpool.Pool
	Valkey       *redis.Client
	TokenManager *auth.TokenManager
	Logger       *slog.Logger
}

func NewRouter(deps RouterDeps) http.Handler {
	r := chi.NewRouter()
	metrics := middleware.NewMetrics()

	r.Use(middleware.RequestID)
	r.Use(chimiddleware.Recoverer)
	r.Use(metrics.Middleware)
	r.Use(middleware.StructuredLogger(deps.Logger))

	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		apierr.WriteError(w, http.StatusNotFound, "NOT_FOUND", "Endpoint not found", middleware.GetRequestID(req.Context()))
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, req *http.Request) {
		apierr.WriteError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "HTTP method not allowed", middleware.GetRequestID(req.Context()))
	})

	authService := auth.NewService(deps.Pool, deps.Valkey, deps.TokenManager)
	settingsRepo := repository.NewSettingsRepository(deps.Pool)

	healthHandler := handlers.NewHealthHandler(deps.Pool, deps.Valkey)
	authHandler := handlers.NewAuthHandler(authService)
	settingsHandler := handlers.NewSettingsHandler(settingsRepo)

	r.Route("/api/v1", func(v1 chi.Router) {
		v1.Get("/health", healthHandler.Health)
		v1.Handle("/metrics", metrics.Handler())

		v1.Post("/auth/login", authHandler.Login)
		v1.Post("/auth/refresh", authHandler.Refresh)

		v1.Group(func(protected chi.Router) {
			protected.Use(middleware.JWTAuth(deps.TokenManager))

			protected.Post("/auth/logout", authHandler.Logout)
			protected.Get("/auth/me", authHandler.Me)

			protected.Group(func(adminOrManager chi.Router) {
				adminOrManager.Use(middleware.RequireRoles(middleware.RoleAdmin, middleware.RoleSalesManager))
				adminOrManager.Get("/settings", settingsHandler.Get)
				adminOrManager.Patch("/settings", settingsHandler.Update)
			})
		})
	})

	return r
}
