package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	AppEnv          string
	Port            string
	LogLevel        string
	DatabaseURL          string
	ValkeyURL            string
	PineconeAPIKey       string
	PineconeIndexName    string
	PineconeIndexHost    string
	PineconeEmbeddingDim int
	S3Endpoint           string
	S3Region             string
	S3Bucket             string
	S3AccessKey          string
	S3SecretKey          string
	S3UseSSL              bool
	PythonAIURL             string
	ToolGatewayBaseURL      string
	InternalServiceSecret   string
	DashboardAllowedOrigins []string
	JWTSecret               string
	JWTAccessTTL    time.Duration
	JWTRefreshTTL   time.Duration
	ShutdownTimeout time.Duration
}

func Load() (*Config, error) {
	cfg := &Config{
		AppEnv:          getEnv("APP_ENV", "development"),
		Port:            getEnv("PORT", "8080"),
		LogLevel:        strings.ToLower(getEnv("LOG_LEVEL", "info")),
		DatabaseURL:          strings.TrimSpace(os.Getenv("DATABASE_URL")),
		ValkeyURL:            getEnv("VALKEY_URL", "redis://localhost:6379/0"),
		PineconeAPIKey:       strings.TrimSpace(os.Getenv("PINECONE_API_KEY")),
		PineconeIndexName:    getEnv("PINECONE_INDEX_NAME", "vietsales-knowledge"),
		PineconeIndexHost:    strings.TrimSpace(os.Getenv("PINECONE_INDEX_HOST")),
		PineconeEmbeddingDim: getEnvInt("PINECONE_EMBEDDING_DIM", 1024),
		S3Endpoint:           getEnv("S3_ENDPOINT", "http://localhost:9000"),
		S3Region:             getEnv("S3_REGION", "ap-southeast-1"),
		S3Bucket:             getEnv("S3_BUCKET", "vietsales-documents"),
		S3AccessKey:          getEnv("S3_ACCESS_KEY", "vietsales_minio"),
		S3SecretKey:          getEnv("S3_SECRET_KEY", "vietsales_minio_dev_pass"),
		S3UseSSL:              strings.EqualFold(getEnv("S3_USE_SSL", "false"), "true"),
		PythonAIURL:             getEnvWithFallback("PYTHON_AI_URL", "PYTHON_AGENT_URL", "http://localhost:8001"),
		ToolGatewayBaseURL:      getEnv("TOOL_GATEWAY_BASE_URL", "http://localhost:8080"),
		InternalServiceSecret:   getEnvWithFallback("INTERNAL_SERVICE_SECRET", "INTERNAL_SHARED_SECRET", ""),
		DashboardAllowedOrigins: parseCSVEnv("DASHBOARD_ALLOWED_ORIGINS", []string{"http://localhost:3000"}),
		JWTSecret:               strings.TrimSpace(os.Getenv("JWT_SECRET")),
		JWTAccessTTL:    time.Duration(getEnvInt("JWT_ACCESS_TTL_SEC", 900)) * time.Second,
		JWTRefreshTTL:   time.Duration(getEnvInt("JWT_REFRESH_TTL_SEC", 604800)) * time.Second,
		ShutdownTimeout: 10 * time.Second,
	}

	if cfg.DatabaseURL == "" {
		return nil, fmt.Errorf("DATABASE_URL is required")
	}
	if len(cfg.JWTSecret) < 32 {
		return nil, fmt.Errorf("JWT_SECRET must be at least 32 characters")
	}
	return cfg, nil
}

func getEnv(key, fallback string) string {
	val := strings.TrimSpace(os.Getenv(key))
	if val == "" {
		return fallback
	}
	return val
}

func getEnvWithFallback(primary, secondary, fallback string) string {
	if val := strings.TrimSpace(os.Getenv(primary)); val != "" {
		return val
	}
	if val := strings.TrimSpace(os.Getenv(secondary)); val != "" {
		return val
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func parseCSVEnv(key string, fallback []string) []string {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return fallback
	}
	return out
}
