package config

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// Config holds validated server startup configuration.
type Config struct {
	ListenAddr      string
	LogLevel        string
	LogFormat       string
	DBPath          string
	CacheDir        string
	MasterKey       string
	MasterKeyFile   string
	AdminUsername   string
	AdminPassword   string
	CORSOrigins     []string
	SubsonicEnabled    bool
	MusicBrainzEnabled bool
	LastFMAPIKey       string
	LastFMAPISecret    string
	LastFMSessionKey   string
	ShutdownTimeout    time.Duration
	Version         string
}

// Load reads configuration from environment variables with safe local defaults.
func Load() (Config, error) {
	cfg := Config{
		ListenAddr:      envOr("ENFILADE_LISTEN_ADDR", ":8080"),
		LogLevel:        strings.ToLower(envOr("ENFILADE_LOG_LEVEL", "info")),
		LogFormat:       strings.ToLower(envOr("ENFILADE_LOG_FORMAT", "text")),
		DBPath:          envOr("ENFILADE_DB_PATH", "./data/enfilade.db"),
		CacheDir:        envOr("ENFILADE_CACHE_DIR", "./cache"),
		MasterKey:       os.Getenv("ENFILADE_MASTER_KEY"),
		MasterKeyFile:   os.Getenv("ENFILADE_MASTER_KEY_FILE"),
		AdminUsername:   os.Getenv("ENFILADE_ADMIN_USERNAME"),
		AdminPassword:   os.Getenv("ENFILADE_ADMIN_PASSWORD"),
		SubsonicEnabled:    strings.EqualFold(envOr("ENFILADE_SUBSONIC_ENABLED", "false"), "true"),
		MusicBrainzEnabled: strings.EqualFold(envOr("ENFILADE_MUSICBRAINZ_ENABLED", "false"), "true"),
		LastFMAPIKey:       strings.TrimSpace(os.Getenv("ENFILADE_LASTFM_API_KEY")),
		LastFMAPISecret:    strings.TrimSpace(os.Getenv("ENFILADE_LASTFM_API_SECRET")),
		LastFMSessionKey:   strings.TrimSpace(os.Getenv("ENFILADE_LASTFM_SESSION_KEY")),
		ShutdownTimeout:    10 * time.Second,
		Version:         envOr("ENFILADE_VERSION", "0.1.0-dev"),
	}

	if raw := os.Getenv("ENFILADE_CORS_ORIGINS"); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			if origin := strings.TrimSpace(part); origin != "" {
				cfg.CORSOrigins = append(cfg.CORSOrigins, origin)
			}
		}
	}

	if raw := os.Getenv("ENFILADE_SHUTDOWN_TIMEOUT"); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil {
			return Config{}, fmt.Errorf("invalid ENFILADE_SHUTDOWN_TIMEOUT %q: %w", raw, err)
		}
		cfg.ShutdownTimeout = d
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate checks configuration invariants.
func (c Config) Validate() error {
	if strings.TrimSpace(c.ListenAddr) == "" {
		return fmt.Errorf("ENFILADE_LISTEN_ADDR must not be empty")
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("invalid ENFILADE_LOG_LEVEL %q (expected debug|info|warn|error)", c.LogLevel)
	}
	switch c.LogFormat {
	case "text", "json":
	default:
		return fmt.Errorf("invalid ENFILADE_LOG_FORMAT %q (expected text|json)", c.LogFormat)
	}
	if strings.TrimSpace(c.DBPath) == "" {
		return fmt.Errorf("ENFILADE_DB_PATH must not be empty")
	}
	if c.ShutdownTimeout <= 0 {
		return fmt.Errorf("ENFILADE_SHUTDOWN_TIMEOUT must be positive")
	}
	return nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
