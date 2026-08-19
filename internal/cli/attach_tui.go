package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"runtime/debug"

	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/term"

	"github.com/hjfitz/cmux/internal/client"
	"github.com/hjfitz/cmux/internal/client/app"
	"github.com/hjfitz/cmux/internal/logging"
	"github.com/hjfitz/cmux/internal/proto"
)

// neverReader blocks forever: bubbletea gets no input of its own — the
// Router owns stdin, because passthrough needs the raw byte stream and
// re-encoding bubbletea's parsed KeyMsgs would be lossy.
type neverReader struct{}

func (neverReader) Read([]byte) (int, error) { select {} }

// attachTUI runs the rendered attach session: composited terminal + sidebar.
func attachTUI(c *client.Conn, focus string) error {
	logger, logPath, logCloser := logging.Open("client")
	defer func() { _ = logCloser.Close() }()

	defer c.Close()
	stdinFd := int(os.Stdin.Fd())
	stdoutFd := int(os.Stdout.Fd())
	if !term.IsTerminal(stdinFd) || !term.IsTerminal(stdoutFd) {
		return errors.New("attach requires a terminal")
	}
	cols, rows, err := term.GetSize(stdoutFd)
	if err != nil {
		return err
	}
	cwd, _ := os.Getwd()
	logger.Printf("attach: focus=%q size=%dx%d cwd=%s", focus, cols, rows, cwd)

	// One row is reserved for the status bar.
	if err := c.WriteJSON(proto.TAttach, proto.Attach{
		Focus: focus, Mode: proto.AttachRender, Cols: cols, Rows: rows - 1, SidebarCols: 26,
	}); err != nil {
		return err
	}

	oldState, err := term.MakeRaw(stdinFd)
	if err != nil {
		return err
	}
	defer func() { _ = term.Restore(stdinFd, oldState) }()

	// Bubbletea re-raises Update/View panics on this goroutine: restore the
	// terminal and leave a stack in the client log instead of dying garbled.
	defer func() {
		if r := recover(); r != nil {
			_ = term.Restore(stdinFd, oldState)
			logger.Printf("PANIC: %v\n%s", r, debug.Stack())
			fmt.Fprintf(os.Stderr, "cmux: client panic: %v (details in %s)\n", r, logPath)
			os.Exit(1)
		}
	}()

	// The program depends on the model, the model on the router, and the
	// router's emit on the program — broken by capturing p in the closure;
	// nothing emits until p.Run is underway.
	var p *tea.Program
	router := client.NewRouter(os.Stdin,
		func(b []byte) error { return c.WriteRaw(proto.TInput, b) },
		func(ev client.RouterEvent) { p.Send(routerMsg(ev)) },
	)
	model := app.New(c, router, cwd)
	p = tea.NewProgram(model,
		tea.WithAltScreen(),
		tea.WithInput(neverReader{}),
		tea.WithoutSignalHandler(),
	)
	go guarded(logger, "router", p, router.Run)
	go guarded(logger, "socket-reader", p, func() { socketReader(c, p, logger) })

	final, err := p.Run()
	_ = term.Restore(stdinFd, oldState)
	if err != nil {
		logger.Printf("program error: %v", err)
		return err
	}
	if m, ok := final.(*app.Model); ok && m.DetachReason() != "" {
		logger.Printf("detached: %s", m.DetachReason())
		fmt.Printf("[cmux] %s\n", m.DetachReason())
	}
	return nil
}

// guarded logs a goroutine's panic to the client log and folds the session
// instead of leaving a half-dead UI.
func guarded(logger *log.Logger, name string, p *tea.Program, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			logger.Printf("PANIC in %s: %v\n%s", name, r, debug.Stack())
			p.Send(app.ByeMsg{Reason: "internal error in " + name + " (see client.log)"})
		}
	}()
	fn()
}

func routerMsg(ev client.RouterEvent) tea.Msg {
	switch {
	case ev.Mode != nil:
		return app.ModeMsg{Mode: *ev.Mode}
	case ev.Sidebar != nil:
		return app.SidebarKeyMsg{Key: *ev.Sidebar, Rune: ev.Rune}
	case ev.Command != 0:
		return app.CommandMsg{Command: ev.Command}
	case ev.InputError:
		return app.ByeMsg{Reason: "stdin closed"}
	}
	return nil
}

// socketReader translates daemon frames into bubbletea messages.
func socketReader(c *client.Conn, p *tea.Program, logger *log.Logger) {
	for {
		t, payload, err := c.ReadFrame()
		if err != nil {
			logger.Printf("socket read: %v", err)
			p.Send(app.ByeMsg{Lost: true})
			return
		}
		switch t {
		case proto.TLayout:
			var layout proto.Layout
			if json.Unmarshal(payload, &layout) == nil {
				p.Send(app.LayoutMsg{Layout: layout})
			}
		case proto.TTile:
			header, rows, err := proto.DecodePreview(payload)
			if err != nil {
				logger.Printf("tile frame: %v", err)
				continue
			}
			var hdr proto.TileHdr
			if json.Unmarshal(header, &hdr) != nil {
				continue
			}
			p.Send(app.TileMsg{Hdr: hdr, Rows: rows})
		case proto.TPreview:
			header, rows, err := proto.DecodePreview(payload)
			if err != nil {
				logger.Printf("preview frame: %v", err)
				continue
			}
			var snap proto.Snapshot
			if json.Unmarshal(header, &snap) != nil {
				continue
			}
			p.Send(app.PreviewMsg{ID: snap.ID, Cols: snap.Cols, Rows: snap.Rows, Data: rows})
		case proto.TState:
			var list proto.ListResp
			if json.Unmarshal(payload, &list) == nil {
				p.Send(app.StateMsg{Instances: list.Instances, Windows: list.Windows, Usage: list.Usage})
			}
		case proto.TBye:
			var bye proto.Bye
			_ = json.Unmarshal(payload, &bye)
			logger.Printf("bye from daemon: %q", bye.Reason)
			p.Send(app.ByeMsg{Reason: bye.Reason})
			return
		case proto.TError:
			var e proto.ErrorMsg
			_ = json.Unmarshal(payload, &e)
			logger.Printf("daemon error: %s", e.Msg)
			p.Send(app.ErrorNoticeMsg{Msg: e.Msg})
		case proto.TNewResp:
			var resp proto.NewResp
			_ = json.Unmarshal(payload, &resp)
			p.Send(app.NewCreatedMsg{ID: resp.ID, Name: resp.Name, Error: resp.Error})
		case proto.TKillResp:
			var resp proto.KillResp
			_ = json.Unmarshal(payload, &resp)
			if resp.Error != "" {
				p.Send(app.ErrorNoticeMsg{Msg: resp.Error})
			}
		case proto.TRenameResp:
			var resp proto.RenameResp
			_ = json.Unmarshal(payload, &resp)
			if resp.Error != "" {
				p.Send(app.ErrorNoticeMsg{Msg: resp.Error})
			}
		}
	}
}
