package config

import (
	"bufio"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const (
	// DefaultWorkspaceURL is used only as a hint when no workspace URL is configured.
	DefaultWorkspaceURL = "https://ember.example.com"
	configDirName       = "ember-tui"
	configFileName      = "config.toml"
)

// Config holds runtime configuration for the Ember TUI client.
type Config struct {
	WorkspaceURL string
	Token        string
	Demo         bool
	ConfigPath   string
}

// Overrides represents CLI flag overrides applied on top of file and env config.
type Overrides struct {
	WorkspaceURL string
	Token        string
	ConfigPath   string
	Demo         bool
}

// DefaultPath returns the default configuration file path (~/.config/ember-tui/config.toml),
// falling back to os.UserConfigDir() on platforms where HOME is unset.
func DefaultPath() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", configDirName, configFileName)
	}
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, configDirName, configFileName)
	}
	return configFileName
}

// Load reads configuration from the TOML config file, applies environment variable overrides
// (EMBER_CONFIG, EMBER_URL, EMBER_TOKEN), and finally applies CLI flag overrides.
func Load(overrides Overrides) (Config, error) {
	cfg := Config{
		ConfigPath: overrides.ConfigPath,
	}

	if cfg.ConfigPath == "" {
		if envPath := strings.TrimSpace(os.Getenv("EMBER_CONFIG")); envPath != "" {
			cfg.ConfigPath = envPath
		} else {
			cfg.ConfigPath = DefaultPath()
		}
	}

	// Read config file if it exists. Missing file is not an error because
	// the client can be configured via flags/env or run in --demo mode.
	if err := loadTOMLFile(cfg.ConfigPath, &cfg); err != nil {
		if !os.IsNotExist(err) {
			return cfg, fmt.Errorf("read config %s: %w", cfg.ConfigPath, err)
		}
		// On Windows, also check os.UserConfigDir() if the default ~/.config path wasn't found.
		if overrides.ConfigPath == "" && os.Getenv("EMBER_CONFIG") == "" {
			if dir, derr := os.UserConfigDir(); derr == nil && dir != "" {
				alt := filepath.Join(dir, configDirName, configFileName)
				if alt != cfg.ConfigPath {
					if aerr := loadTOMLFile(alt, &cfg); aerr == nil {
						cfg.ConfigPath = alt
					}
				}
			}
		}
	}

	// Environment variable overrides.
	if v := strings.TrimSpace(os.Getenv("EMBER_URL")); v != "" {
		cfg.WorkspaceURL = v
	}
	if v := strings.TrimSpace(os.Getenv("EMBER_TOKEN")); v != "" {
		cfg.Token = v
	}

	// CLI flag overrides.
	if v := strings.TrimSpace(overrides.WorkspaceURL); v != "" {
		cfg.WorkspaceURL = v
	}
	if v := strings.TrimSpace(overrides.Token); v != "" {
		cfg.Token = v
	}
	if overrides.Demo {
		cfg.Demo = true
	}

	cfg.WorkspaceURL = strings.TrimRight(strings.TrimSpace(cfg.WorkspaceURL), "/")
	cfg.Token = strings.TrimSpace(cfg.Token)

	// Validate URL if provided and not explicitly in demo mode.
	if cfg.WorkspaceURL != "" {
		u, err := url.Parse(cfg.WorkspaceURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return cfg, fmt.Errorf("invalid workspace_url %q: must be an http:// or https:// URL", cfg.WorkspaceURL)
		}
		cfg.WorkspaceURL = u.Scheme + "://" + u.Host
	}

	// Fall back gracefully to demo mode only when no workspace URL is configured.
	// If a workspace URL is set without a token, main prompts for email/password login.
	if cfg.WorkspaceURL == "" {
		cfg.Demo = true
	}

	return cfg, nil
}

// SaveToken writes workspace_url and the session token to path with 0600 permissions.
// Passwords are never written to disk.
func SaveToken(path, workspaceURL, token string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config dir %s: %w", dir, err)
	}
	content := fmt.Sprintf("workspace_url = %q\ntoken = %q\n", workspaceURL, token)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return fmt.Errorf("write config %s: %w", path, err)
	}
	return nil
}

// Origin returns the HTTP origin (scheme://host) of the workspace.
func (c Config) Origin() string {
	return c.WorkspaceURL
}

// WSURL converts an API path (e.g. "/api/socket?visible=1") into a ws:// or wss:// URL.
func (c Config) WSURL(apiPath string) string {
	u, err := url.Parse(c.WorkspaceURL)
	if err != nil {
		return ""
	}
	scheme := "ws"
	if u.Scheme == "https" {
		scheme = "wss"
	}
	if !strings.HasPrefix(apiPath, "/") {
		apiPath = "/" + apiPath
	}
	return scheme + "://" + u.Host + apiPath
}

// CookieName returns Ember's session cookie name for the workspace scheme.
// Ember uses "__Host-session_token" over HTTPS and "session_token" over HTTP.
func (c Config) CookieName() string {
	if strings.HasPrefix(strings.ToLower(c.WorkspaceURL), "https://") {
		return "__Host-session_token"
	}
	return "session_token"
}

// loadTOMLFile parses the simple key = "value" subset of TOML used by config.toml.
func loadTOMLFile(path string, cfg *Config) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := stripTOMLComment(scanner.Text())
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "[") {
			continue
		}

		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			return fmt.Errorf("line %d: expected key = value", lineNum)
		}

		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		unquoted, err := unquoteTOMLString(val)
		if err != nil {
			return fmt.Errorf("line %d (%s): %w", lineNum, key, err)
		}

		switch key {
		case "workspace_url", "url":
			cfg.WorkspaceURL = unquoted
		case "token", "session_token":
			cfg.Token = unquoted
		}
	}
	return scanner.Err()
}

func stripTOMLComment(s string) string {
	inSingle := false
	inDouble := false
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inDouble && ch == '\\' {
			escaped = true
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
		} else if ch == '\'' && !inDouble {
			inSingle = !inSingle
		} else if ch == '#' && !inSingle && !inDouble {
			return s[:i]
		}
	}
	return s
}

func unquoteTOMLString(s string) (string, error) {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		var b strings.Builder
		for i := 1; i < len(s)-1; i++ {
			if s[i] == '\\' && i+1 < len(s)-1 {
				i++
				switch s[i] {
				case 'n':
					b.WriteByte('\n')
				case 'r':
					b.WriteByte('\r')
				case 't':
					b.WriteByte('\t')
				case '"':
					b.WriteByte('"')
				case '\\':
					b.WriteByte('\\')
				default:
					b.WriteByte(s[i])
				}
			} else {
				b.WriteByte(s[i])
			}
		}
		return b.String(), nil
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return s[1 : len(s)-1], nil
	}
	return s, nil
}
