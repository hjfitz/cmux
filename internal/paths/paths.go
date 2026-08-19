// Package paths resolves the XDG-style directories cmux uses. Every
// location can be overridden by environment variable so tests and unusual
// setups never touch the real user state.
package paths

import (
	"fmt"
	"os"
	"path/filepath"
)

// RuntimeDir returns the per-user runtime directory holding cmux's sockets
// and lock file, creating it 0700 if needed.
func RuntimeDir() (string, error) {
	dir := os.Getenv("CMUX_RUNTIME_DIR")
	if dir == "" {
		if base := os.Getenv("XDG_RUNTIME_DIR"); base != "" {
			dir = filepath.Join(base, "cmux")
		} else {
			dir = filepath.Join(os.TempDir(), fmt.Sprintf("cmux-%d", os.Getuid()))
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create runtime dir: %w", err)
	}
	// The socket and its auth model depend on the directory being private.
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", fmt.Errorf("chmod runtime dir: %w", err)
	}
	return dir, nil
}

func SocketPath(runtimeDir string) string { return filepath.Join(runtimeDir, "cmux.sock") }

func EventsSocketPath(runtimeDir string) string { return filepath.Join(runtimeDir, "events.sock") }

func LockPath(runtimeDir string) string { return filepath.Join(runtimeDir, "cmux.lock") }

// StateDir returns the directory for the daemon log, creating it if needed.
func StateDir() (string, error) {
	dir := os.Getenv("CMUX_STATE_DIR")
	if dir == "" {
		base := os.Getenv("XDG_STATE_HOME")
		if base == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", err
			}
			base = filepath.Join(home, ".local", "state")
		}
		dir = filepath.Join(base, "cmux")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create state dir: %w", err)
	}
	return dir, nil
}

// ConfigPath returns the location of the cmux config file. The file may not
// exist; callers decide whether that matters.
func ConfigPath() (string, error) {
	if p := os.Getenv("CMUX_CONFIG"); p != "" {
		return p, nil
	}
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "cmux", "config.toml"), nil
}

// ClaudeSessionsDir returns the directory of Claude Code's live-session
// registry. This is optional enrichment input: callers must tolerate the
// directory being absent entirely.
func ClaudeSessionsDir() string {
	if d := os.Getenv("CMUX_CLAUDE_SESSIONS_DIR"); d != "" {
		return d
	}
	return filepath.Join(claudeConfigDir(), "sessions")
}

// ClaudeProjectsDir returns the root of Claude Code's per-project transcript
// tree. Optional enrichment input, like the sessions registry.
func ClaudeProjectsDir() string {
	if d := os.Getenv("CMUX_CLAUDE_PROJECTS_DIR"); d != "" {
		return d
	}
	return filepath.Join(claudeConfigDir(), "projects")
}

// ClaudeCredentialsPath returns Claude Code's OAuth credentials file, used
// (read-only) to query the account usage endpoint. Optional enrichment: a
// missing file just disables the usage meters.
func ClaudeCredentialsPath() string {
	if p := os.Getenv("CMUX_CLAUDE_CREDENTIALS"); p != "" {
		return p
	}
	return filepath.Join(claudeConfigDir(), ".credentials.json")
}

func claudeConfigDir() string {
	if base := os.Getenv("CLAUDE_CONFIG_DIR"); base != "" {
		return base
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude")
}
