// Package hooks executes user-configured commands on daemon events: the
// exec half of the plugin surface. Hooks are fire-and-forget — a failing
// hook is logged, never retried, and never affects the daemon.
package hooks

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/BurntSushi/toml"
)

//go:embed default_config.toml
var defaultConfig []byte

// Duration parses TOML strings like "1500ms" via time.ParseDuration.
type Duration time.Duration

func (d *Duration) UnmarshalText(text []byte) error {
	v, err := time.ParseDuration(string(text))
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

func (d Duration) Get() time.Duration { return time.Duration(d) }

type Hook struct {
	Name     string   `toml:"name"`
	Events   []string `toml:"events"`
	To       []string `toml:"to"`
	From     []string `toml:"from"`
	Command  []string `toml:"command"`
	Debounce Duration `toml:"debounce"`
	Cooldown Duration `toml:"cooldown"`
	Timeout  Duration `toml:"timeout"`
}

type Config struct {
	Hooks []Hook `toml:"hooks"`
}

const defaultTimeout = 10 * time.Second

// Load reads and validates the config. Unknown keys come back as warnings
// (they are usually typos), not errors.
func Load(path string) (Config, []string, error) {
	var cfg Config
	meta, err := toml.DecodeFile(path, &cfg)
	if err != nil {
		return Config{}, nil, fmt.Errorf("hooks config %s: %w", path, err)
	}
	var warnings []string
	for _, key := range meta.Undecoded() {
		warnings = append(warnings, fmt.Sprintf("unknown key %q in %s", key, path))
	}
	for i := range cfg.Hooks {
		h := &cfg.Hooks[i]
		if h.Name == "" {
			h.Name = fmt.Sprintf("hook-%d", i+1)
		}
		if len(h.Command) == 0 {
			return Config{}, warnings, fmt.Errorf("hook %q has no command", h.Name)
		}
		if len(h.Events) == 0 {
			return Config{}, warnings, fmt.Errorf("hook %q matches no events", h.Name)
		}
		if h.Timeout == 0 {
			h.Timeout = Duration(defaultTimeout)
		}
	}
	return cfg, warnings, nil
}

// EnsureDefault writes the embedded default config if the file is absent.
// An existing file is never touched.
func EnsureDefault(path string) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, defaultConfig, 0o644)
}
