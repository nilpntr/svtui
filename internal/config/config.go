// Package config persists svtui user preferences such as pinned default and last-used kubeconfig contexts.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"sigs.k8s.io/yaml"
)

// Config holds persisted svtui preferences stored in ~/.config/svtui/config.yaml.
type Config struct {
	// DefaultContext pins a kubeconfig context that svtui opens by default unless
	// overridden by --context, --current-context, or SVTUI_CONTEXT.
	DefaultContext string `json:"defaultContext,omitempty"`
	// LastContext records the most recently used kubeconfig context inside svtui.
	LastContext string `json:"lastContext,omitempty"`
	// RememberLastContext controls whether svtui reopens LastContext when DefaultContext
	// is empty. Defaults to true when omitted.
	RememberLastContext *bool `json:"rememberLastContext,omitempty"`
}

// RememberLast reports whether svtui should reopen LastContext when no DefaultContext is pinned.
func (c Config) RememberLast() bool {
	if c.RememberLastContext == nil {
		return true
	}
	return *c.RememberLastContext
}

// DefaultPath returns the default configuration file path:
// $SVTUI_CONFIG, or $XDG_CONFIG_HOME/svtui/config.yaml, or ~/.config/svtui/config.yaml.
func DefaultPath() string {
	if p := strings.TrimSpace(os.Getenv("SVTUI_CONFIG")); p != "" {
		return p
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "svtui", "config.yaml")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "svtui", "config.yaml")
	}
	return ""
}

// Load reads Config from path. A missing file returns an empty Config and nil error.
func Load(path string) (Config, error) {
	if strings.TrimSpace(path) == "" {
		return Config{}, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Config{}, nil
		}
		return Config{}, fmt.Errorf("read config %s: %w", path, err)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return Config{}, nil
	}
	var cfg Config
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config %s: %w", path, err)
	}
	cfg.DefaultContext = strings.TrimSpace(cfg.DefaultContext)
	cfg.LastContext = strings.TrimSpace(cfg.LastContext)
	return cfg, nil
}

// Save writes Config atomically to path, creating parent directories if needed.
func Save(path string, cfg Config) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("config path is empty")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config dir %s: %w", dir, err)
	}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".config-*.yaml.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp config: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("replace config %s: %w", path, err)
	}
	cleanup = false
	return nil
}

// ContextSource describes why a startup kubeconfig context was selected.
type ContextSource string

const (
	SourceFlag    ContextSource = "flag"
	SourceEnv     ContextSource = "env"
	SourceDefault ContextSource = "default"
	SourceLast    ContextSource = "last"
	SourceKubectl ContextSource = "kubectl"
)

// ResolveStartupContext determines the startup kubeconfig context using precedence:
// --context > --current-context > SVTUI_CONTEXT > config defaultContext > config lastContext > kubectl current-context.
// strict is true when the context was explicitly requested by flag or env var and should fail if absent.
func ResolveStartupContext(cfg Config, cliContext, envContext string, useCurrentKubectl bool) (name string, source ContextSource, strict bool) {
	if c := strings.TrimSpace(cliContext); c != "" {
		return c, SourceFlag, true
	}
	if useCurrentKubectl {
		return "", SourceKubectl, false
	}
	if c := strings.TrimSpace(envContext); c != "" {
		return c, SourceEnv, true
	}
	if c := strings.TrimSpace(cfg.DefaultContext); c != "" {
		return c, SourceDefault, false
	}
	if cfg.RememberLast() {
		if c := strings.TrimSpace(cfg.LastContext); c != "" {
			return c, SourceLast, false
		}
	}
	return "", SourceKubectl, false
}

// UpdateLastContext loads path, updates LastContext if RememberLast is enabled, and saves atomically.
func UpdateLastContext(path, contextName string) error {
	contextName = strings.TrimSpace(contextName)
	if path == "" || contextName == "" {
		return nil
	}
	cfg, err := Load(path)
	if err != nil {
		return err
	}
	if !cfg.RememberLast() || cfg.LastContext == contextName {
		return nil
	}
	cfg.LastContext = contextName
	return Save(path, cfg)
}

// SetDefaultContext loads path, updates DefaultContext (empty string clears it), and saves atomically.
func SetDefaultContext(path, contextName string) error {
	if path == "" {
		return fmt.Errorf("config path is empty")
	}
	cfg, err := Load(path)
	if err != nil {
		return err
	}
	cfg.DefaultContext = strings.TrimSpace(contextName)
	return Save(path, cfg)
}
