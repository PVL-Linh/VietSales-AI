package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/vietsales-ai/go-orchestrator/internal/api"
	"github.com/vietsales-ai/go-orchestrator/internal/auth"
	"github.com/vietsales-ai/go-orchestrator/internal/config"
	"github.com/vietsales-ai/go-orchestrator/internal/db"
	"github.com/vietsales-ai/go-orchestrator/internal/orchestrator"
	"github.com/vietsales-ai/go-orchestrator/internal/pkg/storage"
	"github.com/vietsales-ai/go-orchestrator/internal/realtime"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
	"github.com/vietsales-ai/go-orchestrator/internal/worker"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.New(slog.NewJSONHandler(os.Stderr, nil)).Error("config_load_failed", "error", err.Error())
		os.Exit(1)
	}

	logger := newLogger(cfg.LogLevel)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := db.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("postgres_connect_failed", "error", err.Error())
		os.Exit(1)
	}
	defer pool.Close()

	redisOpts, err := redis.ParseURL(cfg.ValkeyURL)
	if err != nil {
		logger.Error("valkey_parse_failed", "error", err.Error())
		os.Exit(1)
	}
	valkey := redis.NewClient(redisOpts)
	defer func() {
		_ = valkey.Close()
	}()
	if err := valkey.Ping(ctx).Err(); err != nil {
		logger.Error("valkey_connect_failed", "error", err.Error())
		os.Exit(1)
	}

	objectStore, err := storage.NewMinIOStore(storage.MinIOConfig{
		Endpoint:  cfg.S3Endpoint,
		Region:    cfg.S3Region,
		Bucket:    cfg.S3Bucket,
		AccessKey: cfg.S3AccessKey,
		SecretKey: cfg.S3SecretKey,
		UseSSL:    cfg.S3UseSSL,
	})
	if err != nil {
		logger.Error("minio_init_failed", "error", err.Error())
		os.Exit(1)
	}

	tokenManager := auth.NewTokenManager(cfg.JWTSecret, cfg.JWTAccessTTL, cfg.JWTRefreshTTL)
	hub := realtime.NewHub(valkey)
	toolRepo := repository.NewToolGatewayRepository(pool)
	convRepo := repository.NewConversationRepository(pool)
	agentClient := orchestrator.NewHTTPAgentClient(cfg.PythonAIURL, cfg.ToolGatewayBaseURL, cfg.InternalServiceSecret)
	agentOrch := orchestrator.NewAgentOrchestrator(toolRepo, convRepo, tokenManager, valkey, hub, agentClient)
	knowledgeSearcher := repository.NewHTTPKnowledgeSearcher(cfg.PythonAIURL, cfg.InternalServiceSecret)

	router := api.NewRouter(api.RouterDeps{
		Pool:                    pool,
		Valkey:                  valkey,
		TokenManager:            tokenManager,
		Logger:                  logger,
		Hub:                     hub,
		Orchestrator:            agentOrch,
		ObjectStore:             objectStore,
		KnowledgeSearcher:       knowledgeSearcher,
		InternalServiceSecret:   cfg.InternalServiceSecret,
		DashboardAllowedOrigins: cfg.DashboardAllowedOrigins,
	})

	workerCtx, workerCancel := context.WithCancel(context.Background())
	defer workerCancel()

	outboxWorker := worker.NewOutboxWorker(pool, valkey, logger)
	handoffSweeper := worker.NewHandoffTimeoutSweeper(pool, hub, logger)
	go outboxWorker.Start(workerCtx, 2*time.Second)
	go handoffSweeper.Start(workerCtx, 15*time.Second)

	server := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("server_starting", "port", cfg.Port, "env", cfg.AppEnv)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case sig := <-sigCh:
		logger.Info("shutdown_signal_received", "signal", sig.String())
	case serveErr := <-errCh:
		logger.Error("server_error", "error", serveErr.Error())
		os.Exit(1)
	}

	workerCancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer shutdownCancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error("server_shutdown_failed", "error", err.Error())
		os.Exit(1)
	}
	logger.Info("server_stopped")
}

func newLogger(level string) *slog.Logger {
	var slogLevel slog.Level
	switch level {
	case "debug":
		slogLevel = slog.LevelDebug
	case "warn":
		slogLevel = slog.LevelWarn
	case "error":
		slogLevel = slog.LevelError
	default:
		slogLevel = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slogLevel}))
}
