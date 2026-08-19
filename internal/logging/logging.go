// Package logging opens per-component log files under the cmux state dir so
// client-side failures leave a trace (the daemon already logs there via
// stdio redirection).
package logging

import (
	"io"
	"log"
	"os"
	"path/filepath"

	"github.com/hjfitz/cmux/internal/paths"
)

type nopCloser struct{}

func (nopCloser) Close() error { return nil }

// Open returns a logger appending to $CMUX_STATE_DIR/<name>.log and the
// file's path. If the file cannot be opened the logger falls back to stderr
// so messages are never silently lost.
func Open(name string) (*log.Logger, string, io.Closer) {
	flags := log.LstdFlags | log.Lmicroseconds
	dir, err := paths.StateDir()
	if err != nil {
		return log.New(os.Stderr, name+": ", flags), "", nopCloser{}
	}
	path := filepath.Join(dir, name+".log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return log.New(os.Stderr, name+": ", flags), "", nopCloser{}
	}
	return log.New(f, "", flags), path, f
}
