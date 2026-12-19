package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Config holds runtime configuration loaded from environment variables.
// Sensitive fields must never be logged directly.
type Config struct {
	Port             string
	AppEnv           string
	AppBaseURL       string
	DatabaseURL      string
	AppEncryptionKey string
	AdminEmail       string
	AdminPassword    string
	TrustedProxies   []string
	StorageDriver    string
	StorageLocalPath string
	MaxUploadMB      int
}

// Load reads environment variables into a Config struct with safe defaults.
func Load() (Config, error) {
	cfg := Config{
		Port:             getEnv("PORT", "8080"),
		AppEnv:           getEnv("APP_ENV", "development"),
		AppBaseURL:       getEnv("APP_BASE_URL", "http://localhost:8080"),
		DatabaseURL:      os.Getenv("DATABASE_URL"),
		AppEncryptionKey: os.Getenv("APP_ENCRYPTION_KEY"),
		AdminEmail:       getEnv("ADMIN_EMAIL", "admin@example.com"),
		AdminPassword:    os.Getenv("ADMIN_PASSWORD"),
		StorageDriver:    getEnv("STORAGE_DRIVER", "local"),
		StorageLocalPath: getEnv("STORAGE_LOCAL_PATH", "./data/uploads"),
	}

	rawProxies := strings.TrimSpace(os.Getenv("TRUSTED_PROXIES"))
	if rawProxies != "" {
		for _, p := range strings.Split(rawProxies, ",") {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				cfg.TrustedProxies = append(cfg.TrustedProxies, trimmed)
			}
		}
	}

	maxUploadStr := getEnv("MAX_UPLOAD_MB", "10")
	maxUpload, err := strconv.Atoi(maxUploadStr)
	if err != nil || maxUpload <= 0 {
		return Config{}, fmt.Errorf("invalid MAX_UPLOAD_MB value %q: must be a positive integer", maxUploadStr)
	}
	cfg.MaxUploadMB = maxUpload

	return cfg, nil
}

// IsProduction reports whether the application runs in production mode.
func (c Config) IsProduction() bool {
	return strings.EqualFold(c.AppEnv, "production")
}

func getEnv(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
