package config_test

import (
	"testing"

	"github.com/enfilade-music/enfilade-server/internal/infra/config"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("ENFILADE_LISTEN_ADDR", "")
	t.Setenv("ENFILADE_LOG_LEVEL", "")
	t.Setenv("ENFILADE_LOG_FORMAT", "")
	t.Setenv("ENFILADE_DB_PATH", "")
	t.Setenv("ENFILADE_SHUTDOWN_TIMEOUT", "")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load defaults failed: %v", err)
	}
	if cfg.ListenAddr != ":8080" || cfg.LogLevel != "info" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestLoadInvalidLogLevel(t *testing.T) {
	t.Setenv("ENFILADE_LOG_LEVEL", "verbose")
	if _, err := config.Load(); err == nil {
		t.Fatal("expected error for invalid log level")
	}
}
