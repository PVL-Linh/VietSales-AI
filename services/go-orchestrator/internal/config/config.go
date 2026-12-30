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
	DatabaseURL     string
	ValkeyURL       string
	QdrantURL       string
	PythonAgentURL  string
	JWTSecret       string
	JWTAccessTTL    time.Duration
	JWTRefreshTTL   time.Duration
	ShutdownTimeout time.Duration
}

func Load() (*Config, error) {
	cfg := &Config{
		AppEnv:          getEnv("APP_ENV", "development"),
		Port:            getEnv("PORT", "8080"),
		LogLevel:        strings.ToLower(getEnv("LOG_LEVEL", "info")),
		DatabaseURL:     strings.TrimSpace(os.Getenv("DATABASE_URL")),
		ValkeyURL:       getEnv("VALKEY_URL", "redis://localhost:6379/0"),
		QdrantURL:       getEnv("QDRANT_URL", "http://localhost:6333"),
		PythonAgentURL:  getEnv("PYTHON_AGENT_URL", "http://localhost:8001"),
		JWTSecret:       strings.TrimSpace(os.Getenv("JWT_SECRET")),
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
