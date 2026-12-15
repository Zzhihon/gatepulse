package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultValidates(t *testing.T) {
	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default() failed validation: %v", err)
	}
}

func TestLoadExampleYAMLWithEnv(t *testing.T) {
	t.Setenv("GATEPULSE_ADMIN_PASSWORD", "secret-pass")
	t.Setenv("GATEPULSE_SESSION_SECRET", "session-secret-value")

	examplePath := filepath.Join("..", "..", "config.example.yaml")
	cfg, err := Load(examplePath)
	if err != nil {
		t.Fatalf("Load(%s) failed: %v", examplePath, err)
	}
	if cfg.Auth.AdminPassword != "secret-pass" {
		t.Fatalf("expected expanded admin password, got %q", cfg.Auth.AdminPassword)
	}
	if cfg.Gateway.Type != "demo" {
		t.Fatalf("expected demo gateway in example config, got %q", cfg.Gateway.Type)
	}
	if !cfg.PublicStatus.Enabled {
		t.Fatalf("expected public status enabled by default")
	}
}

func TestCCHPRequiresDSN(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "cfg.yaml")
	if err := os.WriteFile(p, []byte("gateway:\n  type: cchp\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil {
		t.Fatalf("expected validation error when gateway.type=cchp without dsn")
	}
}

func TestTelegramEnvOverrides(t *testing.T) {
	t.Setenv("GATEPULSE_TELEGRAM_ENABLED", "true")
	t.Setenv("GATEPULSE_TELEGRAM_BOT_TOKEN", "bot-secret-token")
	t.Setenv("GATEPULSE_TELEGRAM_CHAT_ID", "-1001234567890")

	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load env overrides failed: %v", err)
	}
	if !cfg.Notify.Telegram.Enabled || cfg.Notify.Telegram.BotToken != "bot-secret-token" || cfg.Notify.Telegram.ChatID != "-1001234567890" {
		t.Fatalf("unexpected telegram config after env overrides: %+v", cfg.Notify.Telegram)
	}
}
