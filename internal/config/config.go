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
