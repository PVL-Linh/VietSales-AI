package handlers

import (
	"context"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/vietsales-ai/go-orchestrator/internal/middleware"
	apierr "github.com/vietsales-ai/go-orchestrator/internal/pkg/errors"
)

type HealthHandler struct {
	pool   *pgxpool.Pool
	valkey *redis.Client
}

type healthResponse struct {
	Status    string            `json:"status"`
	Checks    map[string]string `json:"checks"`
	Timestamp string            `json:"timestamp"`
}

func NewHealthHandler(pool *pgxpool.Pool, valkey *redis.Client) *HealthHandler {
	return &HealthHandler{pool: pool, valkey: valkey}
}

func (h *HealthHandler) Health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	checks := map[string]string{
		"postgres": "ok",
		"redis":    "ok",
	}
	degraded := false

	if err := h.pool.Ping(ctx); err != nil {
		checks["postgres"] = "error"
		degraded = true
	}
	if err := h.valkey.Ping(ctx).Err(); err != nil {
		checks["redis"] = "error"
		degraded = true
	}

	if degraded {
		apierr.WriteError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "One or more dependencies are unhealthy", middleware.GetRequestID(r.Context()))
		return
	}

	apierr.WriteJSON(w, http.StatusOK, healthResponse{
		Status:    "ok",
		Checks:    checks,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	})
}
