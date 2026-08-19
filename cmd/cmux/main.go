// cmux is a tmux-like multiplexer for Claude Code instances: a daemon hosts
// each instance on a PTY it owns, and thin clients attach over a unix socket.
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/hjfitz/cmux/internal/cli"
)

var version = "dev"

const usage = `cmux — a multiplexer for Claude Code instances.

A daemon hosts each claude on a PTY it owns, so instances keep running when
your terminal closes; attach shows the focused instance's live terminal next
to a sidebar of every instance and its status.

USAGE
  cmux [command] [flags]

COMMANDS
  (none), attach [name]   attach, booting the daemon if needed; with a name,
                          focus that instance (--raw: plain passthrough,
                          full screen, no sidebar)
  new [flags] [-- args]   create a window and attach to it
                            -n name    window name (default: cwd basename)
                            --cwd dir  working directory (default: current)
                            --shell    host $SHELL instead of claude
                            args after -- are passed to claude
  ls                      list instances with status, uptime, pid, cwd
  rename <name> <new>     rename an instance (also: r in the sidebar)
  kill <name>             terminate an instance / remove an exited one
  restore                 rebuild the previous daemon's windows and splits,
                          resuming each pane's claude session (--resume)
  kill-server             stop the daemon and every window it hosts
  server                  run the daemon in the foreground (debugging)
  gnome-bridge            mirror state onto the session D-Bus for the GNOME
                          Shell extension (usually a systemd user service)
  version                 print version

KEYS while attached (prefix: Ctrl-a; bindings mirror your tmux config)
  C-a d          detach — windows keep running; reattach with 'cmux'
  C-a s/Tab      window list:  ↑↓/j/k move (hover previews)  Enter focus
                               r rename   x kill (y/n)   Esc/q back
  C-a 1..9       focus window N (list numbering)
  C-a c / C-c    new claude window in the directory cmux was started from
  C-a N          new terminal window ($SHELL) instead of claude
  C-a n / C-a p  next / previous window
  C-a - / C-d    split below (new claude, focused pane's cwd)
  C-a | / C-f    split right
  C-a h/j/k/l    move pane focus (also C-h/C-j/C-k/C-l)
  C-a C-q/C-w/C-e/C-r
                 resize pane left/down/up/right by 10 — repeatable while
                 pressed within 500ms, tmux bind -r style
  C-a z          zoom the focused pane (toggle)
  C-a [          scrollback on the focused pane: j/k/↑↓ line, C-u/C-d half
                 page, PgUp/PgDn page, g/G oldest/newest, q/Esc back to live
  C-a r          force a full repaint
  C-a C-a        send a literal Ctrl-a to claude

ENVIRONMENT
  CMUX_CLAUDE_BIN     command to host (default: claude from PATH)
  CMUX_RUNTIME_DIR    sockets + lock (default: $XDG_RUNTIME_DIR/cmux)
  CMUX_CONFIG         hooks config (default: ~/.config/cmux/config.toml)
  CLAUDE_CONFIG_DIR   Claude Code home for status enrichment (~/.claude)

EXAMPLES
  cmux new                     start claude here and attach
  cmux new -n api -- -r        named instance, extra args to claude
  cmux                         reattach after closing the terminal
  cmux rename api checkout     rename it
`

func main() {
	args := os.Args[1:]
	cmd := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd = args[0]
		args = args[1:]
	}

	var err error
	switch cmd {
	case "", "attach":
		fs := flag.NewFlagSet("attach", flag.ExitOnError)
		raw := fs.Bool("raw", false, "raw passthrough, no sidebar")
		_ = fs.Parse(args)
		err = cli.Attach(version, fs.Arg(0), *raw)
	case "new":
		fs := flag.NewFlagSet("new", flag.ExitOnError)
		name := fs.String("n", "", "window name (default: cwd basename)")
		cwd := fs.String("cwd", "", "working directory (default: current)")
		shell := fs.Bool("shell", false, "host $SHELL instead of claude")
		_ = fs.Parse(args)
		err = cli.New(version, *name, *cwd, fs.Args(), *shell)
	case "ls":
		err = cli.Ls(version)
	case "kill":
		if len(args) != 1 {
			fmt.Fprint(os.Stderr, usage)
			os.Exit(2)
		}
		err = cli.Kill(version, args[0])
	case "rename":
		if len(args) != 2 {
			fmt.Fprintln(os.Stderr, "usage: cmux rename <name> <new-name>")
			os.Exit(2)
		}
		err = cli.Rename(version, args[0], args[1])
	case "restore":
		err = cli.Restore(version)
	case "kill-server":
		err = cli.KillServer(version)
	case "server":
		err = cli.Server(version)
	case "gnome-bridge":
		err = cli.GnomeBridge(version)
	case "version":
		fmt.Println("cmux", version)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "cmux:", err)
		os.Exit(1)
	}
}
