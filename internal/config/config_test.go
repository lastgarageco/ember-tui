package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadTOMLAndOverrides(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	content := `# Ember TUI config
workspace_url = "https://chat.example.com/"
token = "file-token"
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	t.Setenv("EMBER_URL", "")
	t.Setenv("EMBER_TOKEN", "")

	cfg, err := Load(Overrides{ConfigPath: path})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Demo {
		t.Fatalf("expected live mode, got demo")
	}
	if cfg.WorkspaceURL != "https://chat.example.com" {
		t.Fatalf("unexpected url: %q", cfg.WorkspaceURL)
	}
	if cfg.Token != "file-token" {
		t.Fatalf("unexpected token: %q", cfg.Token)
	}
	if cfg.CookieName() != "__Host-session_token" {
		t.Fatalf("unexpected cookie name: %q", cfg.CookieName())
	}
	if got := cfg.WSURL("/api/socket?visible=1"); got != "wss://chat.example.com/api/socket?visible=1" {
		t.Fatalf("unexpected ws url: %q", got)
	}

	t.Setenv("EMBER_TOKEN", "env-token")
	cfg, err = Load(Overrides{ConfigPath: path, WorkspaceURL: "http://localhost:8787"})
	if err != nil {
		t.Fatalf("Load with overrides: %v", err)
	}
	if cfg.WorkspaceURL != "http://localhost:8787" || cfg.Token != "env-token" {
		t.Fatalf("unexpected overrides: %+v", cfg)
	}
	if cfg.CookieName() != "session_token" {
		t.Fatalf("expected http cookie name, got %q", cfg.CookieName())
	}
	if got := cfg.WSURL("/api/rooms/r1/socket"); got != "ws://localhost:8787/api/rooms/r1/socket" {
		t.Fatalf("unexpected local ws url: %q", got)
	}
}

func TestLoadURLWithoutTokenStaysLiveAndSaveToken(t *testing.T) {
	t.Setenv("EMBER_URL", "")
	t.Setenv("EMBER_TOKEN", "")

	dir := t.TempDir()
	path := filepath.Join(dir, "ember-tui", "config.toml")
	t.Setenv("EMBER_CONFIG", path)

	cfg, err := Load(Overrides{WorkspaceURL: "https://chat.example.com"})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Demo {
		t.Fatalf("expected live mode when workspace_url is set without token")
	}
	if cfg.Token != "" {
		t.Fatalf("expected empty token, got %q", cfg.Token)
	}

	if err := SaveToken(path, cfg.WorkspaceURL, "saved-tok"); err != nil {
		t.Fatalf("SaveToken: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat saved config: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions, got %o", info.Mode().Perm())
	}

	reloaded, err := Load(Overrides{})
	if err != nil {
		t.Fatalf("reload Load: %v", err)
	}
	if reloaded.Token != "saved-tok" || reloaded.WorkspaceURL != "https://chat.example.com" {
		t.Fatalf("unexpected reloaded config: %+v", reloaded)
	}
}

func TestLoadFallsBackToDemo(t *testing.T) {
	t.Setenv("EMBER_URL", "")
	t.Setenv("EMBER_TOKEN", "")
	t.Setenv("EMBER_CONFIG", filepath.Join(t.TempDir(), "missing.toml"))

	cfg, err := Load(Overrides{})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Demo {
		t.Fatalf("expected fallback to demo mode when unconfigured")
	}
}
