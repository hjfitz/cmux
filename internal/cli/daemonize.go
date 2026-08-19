package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/hjfitz/cmux/internal/client"
	"github.com/hjfitz/cmux/internal/paths"
)

// EnsureDaemon returns a connection to the daemon, booting one if none is
// listening. Boot races between concurrent clients resolve via the daemon's
// own flock (losers exit quietly).
func EnsureDaemon(runtimeDir, version string) (*client.Conn, error) {
	if c, err := client.Dial(runtimeDir, version); err == nil {
		return c, nil
	}
	if err := spawnDaemon(); err != nil {
		return nil, fmt.Errorf("start daemon: %w", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if c, err := client.Dial(runtimeDir, version); err == nil {
			return c, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return nil, fmt.Errorf("daemon did not come up within 5s (see %s)", logPathHint())
}

func spawnDaemon() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	stateDir, err := paths.StateDir()
	if err != nil {
		return err
	}
	logf, err := os.OpenFile(filepath.Join(stateDir, "daemon.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = logf.Close() }()

	cmd := exec.Command(self, "server")
	cmd.Stdin = nil
	cmd.Stdout = logf
	cmd.Stderr = logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func logPathHint() string {
	dir, err := paths.StateDir()
	if err != nil {
		return "the daemon log"
	}
	return filepath.Join(dir, "daemon.log")
}
