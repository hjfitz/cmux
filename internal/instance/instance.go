// Package instance owns a single hosted claude process: its PTY, lifecycle
// state, and termination.
package instance

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

type Lifecycle int

const (
	Running Lifecycle = iota
	Exited
)

type Instance struct {
	ID        string
	Name      string
	Cwd       string
	StartedAt time.Time

	mu       sync.Mutex
	cmd      *exec.Cmd
	ptmx     *os.File
	closed   bool
	state    Lifecycle
	exitCode int
}

func newID() string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return hex.EncodeToString([]byte(time.Now().Format("150405.000")))[:8]
	}
	return hex.EncodeToString(b)
}

// Ptmx returns the PTY master. It is stable for the life of the instance.
func (i *Instance) Ptmx() *os.File {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.ptmx
}

func (i *Instance) Pid() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.cmd == nil || i.cmd.Process == nil {
		return 0
	}
	return i.cmd.Process.Pid
}

func (i *Instance) State() (Lifecycle, int) {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.state, i.exitCode
}

// Wait blocks until the child exits and records the exit code. Exactly one
// caller (the daemon's waiter goroutine) may call it.
func (i *Instance) Wait() int {
	err := i.cmd.Wait()
	code := 0
	if err != nil {
		code = 1
		var exitErr *exec.ExitError
		if ok := asExitError(err, &exitErr); ok {
			code = exitErr.ExitCode()
			if code == -1 { // killed by signal
				code = 128
				if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
					code = 128 + int(ws.Signal())
				}
			}
		}
	}
	i.mu.Lock()
	i.state = Exited
	i.exitCode = code
	i.mu.Unlock()
	return code
}

func asExitError(err error, target **exec.ExitError) bool {
	if ee, ok := err.(*exec.ExitError); ok {
		*target = ee
		return true
	}
	return false
}

// Kill asks the child to terminate, escalating to SIGKILL if it lingers.
func (i *Instance) Kill(escalateAfter time.Duration) {
	i.mu.Lock()
	cmd := i.cmd
	state := i.state
	i.mu.Unlock()
	if state == Exited || cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	go func() {
		deadline := time.After(escalateAfter)
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
				if s, _ := i.State(); s == Exited {
					return
				}
			case <-deadline:
				_ = cmd.Process.Kill()
				return
			}
		}
	}()
}

// Close releases the PTY master. Call after the child has exited.
func (i *Instance) Close() {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.ptmx != nil && !i.closed {
		i.closed = true
		_ = i.ptmx.Close()
	}
}
