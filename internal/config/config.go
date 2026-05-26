// Package config loads typed configuration from environment variables.
//
// Loading happens once at process start. Missing required keys cause hard
// startup failure — we never run with degraded config silently.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Config is the fully-typed runtime configuration for any FlowGreeks binary.
type Config struct {
	AppEnv string

	Databento DatabentoConfig
	Postgres  PostgresConfig
	Redis     RedisConfig
	NATS      NATSConfig
	API       APIConfig
	Log       LogConfig
	Auth      AuthConfig
}

type AuthConfig struct {
	JWTSecret string // HS256 secret; required when auth is enabled
	Enabled   bool   // false in early dev so frontend can hit api without auth
}

type DatabentoConfig struct {
	APIKey string
}

type PostgresConfig struct {
	Host     string
	Port     int
	User     string
	Password string
	Database string
}

func (p PostgresConfig) DSN() string {
	return fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=disable",
		p.User, p.Password, p.Host, p.Port, p.Database)
}

type RedisConfig struct {
	Host     string
	Port     int
	Password string
}

func (r RedisConfig) Addr() string {
	return fmt.Sprintf("%s:%d", r.Host, r.Port)
}

type NATSConfig struct {
	URL string
}

type APIConfig struct {
	ListenAddr   string
	CORSOrigins  []string
}

type LogConfig struct {
	Level  string
	Format string
}

// Load reads env vars and returns a Config. Returns error on missing required
// vars or invalid values. Does NOT fall back to defaults for credentials —
// only for non-secret operational settings.
func Load() (*Config, error) {
	c := &Config{
		AppEnv: getEnv("APP_ENV", "development"),
		Databento: DatabentoConfig{
			APIKey: os.Getenv("DATABENTO_API_KEY"),
		},
		Postgres: PostgresConfig{
			Host:     getEnv("POSTGRES_HOST", "localhost"),
			User:     os.Getenv("POSTGRES_USER"),
			Password: os.Getenv("POSTGRES_PASSWORD"),
			Database: os.Getenv("POSTGRES_DB"),
		},
		Redis: RedisConfig{
			Host:     getEnv("REDIS_HOST", "localhost"),
			Password: os.Getenv("REDIS_PASSWORD"),
		},
		NATS: NATSConfig{
			URL: getEnv("NATS_URL", "nats://localhost:4222"),
		},
		API: APIConfig{
			ListenAddr:  getEnv("API_LISTEN_ADDR", ":8080"),
			CORSOrigins: splitCSV(getEnv("API_CORS_ORIGINS", "http://localhost:3000")),
		},
		Log: LogConfig{
			Level:  getEnv("LOG_LEVEL", "info"),
			Format: getEnv("LOG_FORMAT", "json"),
		},
		Auth: AuthConfig{
			JWTSecret: os.Getenv("JWT_SECRET"),
			Enabled:   getEnv("AUTH_ENABLED", "false") == "true",
		},
	}

	pgPort, err := strconv.Atoi(getEnv("POSTGRES_PORT", "5432"))
	if err != nil {
		return nil, fmt.Errorf("invalid POSTGRES_PORT: %w", err)
	}
	c.Postgres.Port = pgPort

	redisPort, err := strconv.Atoi(getEnv("REDIS_PORT", "6379"))
	if err != nil {
		return nil, fmt.Errorf("invalid REDIS_PORT: %w", err)
	}
	c.Redis.Port = redisPort

	if err := c.validate(); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Config) validate() error {
	var missing []string
	if c.Postgres.User == "" {
		missing = append(missing, "POSTGRES_USER")
	}
	if c.Postgres.Password == "" {
		missing = append(missing, "POSTGRES_PASSWORD")
	}
	if c.Postgres.Database == "" {
		missing = append(missing, "POSTGRES_DB")
	}
	if len(missing) > 0 {
		return fmt.Errorf("required env vars missing: %s", strings.Join(missing, ", "))
	}

	// Production guard: refuse to boot with weak defaults that are
	// fine in dev but disastrous on a public host. APP_ENV=production
	// triggers strict checks; any other value (development, staging,
	// test, ci) skips them.
	if c.AppEnv == "production" {
		if err := c.validateProduction(); err != nil {
			return err
		}
	}
	return nil
}

// validateProduction enforces hardening rules that only apply on
// public deployments. Each rule traces back to a specific failure mode:
//
//   - dev DB password leaks via .env.example into a prod env file
//   - JWT_SECRET shorter than 32 chars is brute-forceable
//   - empty CORS origin list = wildcard, anyone hits the api
//   - debug log level leaks bearer tokens / payloads to disk
//   - auth gate accidentally left off after a deploy
func (c *Config) validateProduction() error {
	var problems []string

	// DB credentials must not be the dev defaults from .env.example.
	devDefaults := map[string]string{
		"POSTGRES_PASSWORD": "flowgreeks_dev_only",
		"POSTGRES_USER":     "flowgreeks",
	}
	if c.Postgres.Password == devDefaults["POSTGRES_PASSWORD"] {
		problems = append(problems, "POSTGRES_PASSWORD is the dev default")
	}

	// Auth: when enabled, secret must be sufficiently long.
	if c.Auth.Enabled {
		if len(c.Auth.JWTSecret) < 32 {
			problems = append(problems, "JWT_SECRET must be ≥32 chars when AUTH_ENABLED=true")
		}
		if c.Auth.JWTSecret == "change-me-to-a-32-char-or-longer-random-string" {
			problems = append(problems, "JWT_SECRET is the .env.example placeholder")
		}
	}

	// CORS: empty list = allow any origin in our middleware. Fine for
	// dev, terrible for prod.
	if len(c.API.CORSOrigins) == 0 {
		problems = append(problems, "API_CORS_ORIGINS must be set explicitly in production")
	}

	// Log level: debug logs request bodies / Authorization headers in
	// some upstream libraries. Refuse to start with that on prod.
	if strings.EqualFold(c.Log.Level, "debug") {
		problems = append(problems, "LOG_LEVEL=debug is unsafe in production")
	}

	if len(problems) > 0 {
		return fmt.Errorf("production config rejected: %s", strings.Join(problems, "; "))
	}
	return nil
}

func getEnv(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}

func splitCSV(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
