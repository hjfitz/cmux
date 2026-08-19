package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/hjfitz/cmux/internal/bridge"
	"github.com/hjfitz/cmux/internal/daemon"
	"github.com/hjfitz/cmux/internal/hooks"
	"github.com/hjfitz/cmux/internal/paths"
)

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

// Server runs the daemon in the foreground.
func Server(version string) error {
	hooksPath, err := paths.ConfigPath()
	if err != nil {
		hooksPath = ""
	} else if err := hooks.EnsureDefault(hooksPath); err != nil {
		fmt.Fprintf(os.Stderr, "cmux: could not write default config: %v\n", err)
		hooksPath = ""
	}

	stateFile := ""
	if stateDir, err := paths.StateDir(); err == nil {
		stateFile = filepath.Join(stateDir, "state.json")
	}
	s, err := daemon.New(daemon.Options{Version: version, HooksConfigPath: hooksPath, StateFile: stateFile})
	if err != nil {
		if errors.Is(err, daemon.ErrAlreadyRunning) {
			fmt.Println("cmux daemon already running")
			return nil
		}
		return err
	}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		for sig := range sigs {
			if sig == syscall.SIGHUP {
				s.ReloadHooks()
				continue
			}
			s.Shutdown()
			return
		}
	}()
	return s.Serve()
}

// GnomeBridge runs the D-Bus bridge in the foreground.
func GnomeBridge(version string) error {
	logger := log.New(os.Stderr, "", log.LstdFlags)
	return bridge.Run(version, logger.Printf)
}
