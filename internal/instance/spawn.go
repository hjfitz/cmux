package instance

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/creack/pty"
)

type SpawnOptions struct {
	Name string
	Cwd  string
	Bin  string   // command to run; empty = "claude" (or $CMUX_CLAUDE_BIN)
	Args []string // extra args appended to the command
	Cols int
	Rows int
}

// DefaultBin resolves the child command: explicit option, then
// CMUX_CLAUDE_BIN, then plain "claude" from PATH.
func DefaultBin(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if b := os.Getenv("CMUX_CLAUDE_BIN"); b != "" {
		return b
	}
	return "claude"
}

func Spawn(opts SpawnOptions) (*Instance, error) {
	cwd := opts.Cwd
	if cwd == "" {
		var err error
		if cwd, err = os.UserHomeDir(); err != nil {
			return nil, err
		}
	}
	name := opts.Name
	if name == "" {
		name = filepath.Base(cwd)
	}
	cols, rows := opts.Cols, opts.Rows
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}

	id := newID()
	cmd := exec.Command(DefaultBin(opts.Bin), opts.Args...)
	cmd.Dir = cwd
	cmd.Env = childEnv(name)

	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	if err != nil {
		return nil, fmt.Errorf("spawn %s: %w", cmd.Path, err)
	}

	return &Instance{
		ID:        id,
		Name:      name,
		Cwd:       cwd,
		StartedAt: time.Now(),
		cmd:       cmd,
		ptmx:      ptmx,
		state:     Running,
	}, nil
}

// childEnv inherits the daemon environment minus tmux identity (the child
// must not believe it is inside tmux), plus terminal capabilities and cmux
// identity.
func childEnv(name string) []string {
	env := make([]string, 0, len(os.Environ())+4)
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		switch key {
		case "TMUX", "TMUX_PANE", "TERM", "COLORTERM", "CMUX", "CMUX_INSTANCE":
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
		"CMUX=1",
		"CMUX_INSTANCE="+name,
	)
}

// Resize sets the PTY size, delivering SIGWINCH to the child. The ioctl uses
// the raw fd (bypassing Go's fd refcounting), so it must be serialized with
// Close under the instance mutex.
func (i *Instance) Resize(cols, rows int) error {
	if cols <= 0 || rows <= 0 {
		return fmt.Errorf("invalid size %dx%d", cols, rows)
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.closed {
		return nil
	}
	return pty.Setsize(i.ptmx, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
}

// Size reports the current PTY size.
func (i *Instance) Size() (cols, rows int, err error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.closed {
		return 0, 0, fmt.Errorf("pty closed")
	}
	ws, err := pty.GetsizeFull(i.ptmx)
	if err != nil {
		return 0, 0, err
	}
	return int(ws.Cols), int(ws.Rows), nil
}
