package client

import (
	"io"
	"sync"
	"time"
)

// RouterMode is who currently owns keyboard input.
type RouterMode int

const (
	ModePassthrough RouterMode = iota // bytes go to the focused PTY verbatim
	ModeSidebar                       // decoded keys drive the sidebar
	ModeScroll                        // decoded keys drive scrollback view
)

// SidebarKey is a decoded key event for sidebar and scroll modes. The router
// only decodes structure; what a key MEANS (navigation, rename text, leaving
// the mode) is the model's business — it drives mode changes via SetMode.
type SidebarKey int

const (
	KeyUp SidebarKey = iota
	KeyDown
	KeyEnter
	KeyEsc
	KeyBackspace
	KeyRune // Rune field carries the character
	KeyPgUp
	KeyPgDn
	KeyCtrlU
	KeyCtrlD
)

// RouterEvent is what the router reports to the UI layer.
type RouterEvent struct {
	Mode       *RouterMode // non-nil: input mode changed
	Sidebar    *SidebarKey // non-nil: key for the sidebar
	Rune       rune
	Command    byte // non-zero: prefix command byte (d, z, n, r, s, 1-9...)
	InputError bool // stdin closed or unreadable
}

const routerPrefix = 0x01 // Ctrl-a

// Router owns raw stdin: in passthrough it forwards bytes to the daemon
// minus the prefix escape; in sidebar mode it decodes keys for the UI.
// Bubbletea never sees stdin — re-encoding parsed KeyMsgs back to bytes is
// lossy, so passthrough must own the raw stream.
type Router struct {
	in      io.Reader
	forward func(b []byte) error // hot path: bytes → daemon input frames
	emit    func(ev RouterEvent) // everything else → UI

	mu      sync.Mutex
	mode    RouterMode
	pending bool   // prefix seen, awaiting command byte
	esc     []byte // partial escape sequence in sidebar mode

	// repeatUntil lets resize keys repeat without re-pressing the prefix,
	// like tmux's bind -r. Touched only by the router goroutine.
	repeatUntil time.Time
}

// resizeKey reports the C-q/C-w/C-e/C-r resize chords, which are repeatable.
func resizeKey(b byte) bool {
	return b == 0x11 || b == 0x17 || b == 0x05 || b == 0x12
}

func NewRouter(in io.Reader, forward func([]byte) error, emit func(RouterEvent)) *Router {
	return &Router{in: in, forward: forward, emit: emit}
}

// Run blocks reading stdin until error/EOF.
func (r *Router) Run() {
	buf := make([]byte, 8*1024)
	for {
		n, err := r.in.Read(buf)
		if n > 0 {
			if !r.process(buf[:n]) {
				return
			}
		}
		if err != nil {
			r.emit(RouterEvent{InputError: true})
			return
		}
	}
}

// SetMode switches input ownership and notifies the UI. Must never be
// called from the UI's own event loop: emit delivers via the program's
// unbuffered Send, which deadlocks when the event loop is the sender.
func (r *Router) SetMode(m RouterMode) {
	if r.setMode(m) {
		mode := m
		r.emit(RouterEvent{Mode: &mode})
	}
}

// SetModeQuiet switches input ownership without notifying: for the model,
// which calls this from inside Update having already applied the change to
// its own state.
func (r *Router) SetModeQuiet(m RouterMode) { r.setMode(m) }

func (r *Router) setMode(m RouterMode) (changed bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	changed = r.mode != m
	r.mode = m
	r.esc = nil
	return changed
}

func (r *Router) getMode() RouterMode {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.mode
}

// process consumes one chunk; returns false to stop the router.
func (r *Router) process(in []byte) bool {
	var out []byte
	flush := func() bool {
		if len(out) == 0 {
			return true
		}
		err := r.forward(out)
		out = nil
		if err != nil {
			r.emit(RouterEvent{InputError: true})
			return false
		}
		return true
	}

	for i := 0; i < len(in); i++ {
		b := in[i]
		switch {
		case r.getMode() != ModePassthrough:
			if !flush() {
				return false
			}
			r.sidebarByte(b, i == len(in)-1)
		case r.pending:
			r.pending = false
			switch b {
			case routerPrefix:
				out = append(out, routerPrefix)
			case 's', '\t':
				if !flush() {
					return false
				}
				r.SetMode(ModeSidebar)
			case '[':
				if !flush() {
					return false
				}
				r.SetMode(ModeScroll)
			case 'd', 'z', 'n', 'p', 'N', 'r', 'c', 0x03, // window cycle/new/detach/zoom/repaint
				'-', '|', 0x04, 0x06, // splits (C-d, C-f)
				'h', 'j', 'k', 'l', 0x08, 0x0a, 0x0b, 0x0c, // pane focus
				0x11, 0x17, 0x05, 0x12, // resize (C-q/C-w/C-e/C-r)
				'1', '2', '3', '4', '5', '6', '7', '8', '9':
				if !flush() {
					return false
				}
				if resizeKey(b) {
					r.repeatUntil = time.Now().Add(500 * time.Millisecond)
				}
				r.emit(RouterEvent{Command: b})
			default:
				// Unknown prefix command: swallow it.
			}
		case b == routerPrefix:
			r.pending = true
		case resizeKey(b) && time.Now().Before(r.repeatUntil):
			// tmux bind -r: further resize chords repeat prefix-free.
			if !flush() {
				return false
			}
			r.repeatUntil = time.Now().Add(500 * time.Millisecond)
			r.emit(RouterEvent{Command: b})
		default:
			r.repeatUntil = time.Time{}
			out = append(out, b)
		}
	}
	return flush()
}

// sidebarByte decodes one byte of sidebar-mode input, buffering partial
// escape sequences across chunks.
func (r *Router) sidebarByte(b byte, lastInChunk bool) {
	r.mu.Lock()
	escLen := len(r.esc)
	r.mu.Unlock()

	if escLen > 0 {
		r.mu.Lock()
		r.esc = append(r.esc, b)
		seq := r.esc
		r.mu.Unlock()
		if len(seq) == 2 {
			if b == '[' {
				return // CSI, keep collecting
			}
			// ESC + other: treat as plain escape, replay the byte.
			r.clearEsc()
			r.emitSidebar(KeyEsc, 0)
			r.sidebarByte(b, lastInChunk)
			return
		}
		// Inside CSI: final byte is 0x40-0x7e.
		if b >= 0x40 && b <= 0x7e {
			r.clearEsc()
			switch {
			case len(seq) == 3 && seq[2] == 'A':
				r.emitSidebar(KeyUp, 0)
			case len(seq) == 3 && seq[2] == 'B':
				r.emitSidebar(KeyDown, 0)
			case len(seq) == 4 && seq[3] == '~' && seq[2] == '5':
				r.emitSidebar(KeyPgUp, 0)
			case len(seq) == 4 && seq[3] == '~' && seq[2] == '6':
				r.emitSidebar(KeyPgDn, 0)
			}
		}
		return
	}

	switch b {
	case 0x1b:
		// A bare trailing ESC is a keypress; mid-chunk it starts a sequence.
		if lastInChunk {
			r.emitSidebar(KeyEsc, 0)
			return
		}
		r.mu.Lock()
		r.esc = append(r.esc, b)
		r.mu.Unlock()
	case '\r', '\n':
		r.emitSidebar(KeyEnter, 0)
	case 0x03: // Ctrl-C
		r.emitSidebar(KeyEsc, 0)
	case 0x15: // Ctrl-U
		r.emitSidebar(KeyCtrlU, 0)
	case 0x04: // Ctrl-D
		r.emitSidebar(KeyCtrlD, 0)
	case 0x7f, 0x08:
		r.emitSidebar(KeyBackspace, 0)
	default:
		if b >= 0x20 && b < 0x7f {
			r.emitSidebar(KeyRune, rune(b))
		}
	}
}

func (r *Router) clearEsc() {
	r.mu.Lock()
	r.esc = nil
	r.mu.Unlock()
}

func (r *Router) emitSidebar(k SidebarKey, ru rune) {
	key := k
	r.emit(RouterEvent{Sidebar: &key, Rune: ru})
}
