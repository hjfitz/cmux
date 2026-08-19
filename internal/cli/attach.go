package cli

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/term"

	"github.com/hjfitz/cmux/internal/client"
	"github.com/hjfitz/cmux/internal/logging"
	"github.com/hjfitz/cmux/internal/proto"
)

const prefixByte = 0x01 // Ctrl-a

// attachRaw runs the raw passthrough attach session: stdin bytes go to the
// daemon verbatim (minus the prefix escape), PTY output frames go to stdout
// verbatim, no sidebar. Kept as the escape hatch for emulator infidelity.
func attachRaw(c *client.Conn, focus string) error {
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
	if err := c.WriteJSON(proto.TAttach, proto.Attach{Focus: focus, Mode: proto.AttachRaw, Cols: cols, Rows: rows}); err != nil {
		return err
	}

	oldState, err := term.MakeRaw(stdinFd)
	if err != nil {
		return err
	}
	restore := func() { _ = term.Restore(stdinFd, oldState) }
	defer restore()

	done := make(chan string, 4)

	go func() { // daemon → stdout
		for {
			t, payload, err := c.ReadFrame()
			if err != nil {
				done <- "connection to daemon lost"
				return
			}
			switch t {
			case proto.TPassthru:
				_, _ = os.Stdout.Write(payload)
			case proto.TBye:
				var bye proto.Bye
				_ = decodeJSON(payload, &bye)
				done <- bye.Reason
				return
			case proto.TError:
				var e proto.ErrorMsg
				_ = decodeJSON(payload, &e)
				done <- e.Msg
				return
			}
		}
	}()

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGWINCH, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigs)
	go func() {
		for s := range sigs {
			if s == syscall.SIGWINCH {
				if w, h, err := term.GetSize(stdoutFd); err == nil {
					_ = c.WriteJSON(proto.TResize, proto.Resize{Cols: w, Rows: h})
				}
				continue
			}
			done <- ""
			return
		}
	}()

	go func() { // stdin → daemon
		var scan prefixScanner
		buf := make([]byte, 8*1024)
		for {
			n, err := os.Stdin.Read(buf)
			if n > 0 {
				payload, action := scan.process(buf[:n])
				if len(payload) > 0 {
					if err := c.WriteRaw(proto.TInput, payload); err != nil {
						done <- "connection to daemon lost"
						return
					}
				}
				if action == actionDetach {
					_ = c.WriteJSON(proto.TDetach, struct{}{})
					done <- "detached"
					return
				}
			}
			if err != nil {
				done <- "detached"
				return
			}
		}
	}()

	reason := <-done
	restore()
	logger, _, logCloser := logging.Open("client")
	logger.Printf("raw attach ended: %q", reason)
	_ = logCloser.Close()
	if reason != "" {
		fmt.Printf("\r\n[cmux] %s\r\n", reason)
	}
	return nil
}

type prefixAction int

const (
	actionNone prefixAction = iota
	actionDetach
)

// prefixScanner strips the prefix-key commands out of a raw byte stream.
// The prefix byte never appears inside well-formed escape sequences, so no
// sequence reassembly is needed: only the single byte is special.
type prefixScanner struct {
	pending bool
}

func (p *prefixScanner) process(in []byte) ([]byte, prefixAction) {
	out := make([]byte, 0, len(in))
	for _, b := range in {
		if p.pending {
			p.pending = false
			switch b {
			case prefixByte: // prefix twice = literal prefix byte
				out = append(out, prefixByte)
			case 'd':
				return out, actionDetach
			default:
				// Unknown prefix command: swallow it.
			}
			continue
		}
		if b == prefixByte {
			p.pending = true
			continue
		}
		out = append(out, b)
	}
	return out, actionNone
}

func decodeJSON(payload []byte, v any) error {
	if len(payload) == 0 {
		return nil
	}
	return jsonUnmarshal(payload, v)
}
