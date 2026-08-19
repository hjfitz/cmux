package vtadapter

import (
	"io"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
)

// XVT implements Terminal on charmbracelet/x/vt.
type XVT struct {
	emu *vt.Emulator

	// Mutated only from callbacks (which fire inside Write/Resize) and from
	// Flush/Snapshot — all serialized by the caller's lock.
	cursorVisible bool
	inSync        bool
	allDirty      bool
	prev          Cursor
}

func New(cols, rows int) *XVT {
	x := &XVT{
		emu:           vt.NewEmulator(cols, rows),
		cursorVisible: true,
		allDirty:      true,
	}
	x.emu.SetCallbacks(vt.Callbacks{
		CursorVisibility: func(visible bool) { x.cursorVisible = visible },
		// The whole visible grid changes on an alt-screen switch, and the
		// two screens keep independent touch state.
		AltScreen: func(bool) { x.allDirty = true },
		EnableMode: func(m ansi.Mode) {
			if dec, ok := m.(ansi.DECMode); ok && dec == ansi.ModeSynchronizedOutput {
				x.inSync = true
			}
		},
		DisableMode: func(m ansi.Mode) {
			if dec, ok := m.(ansi.DECMode); ok && dec == ansi.ModeSynchronizedOutput {
				x.inSync = false
			}
		},
	})
	return x
}

func (x *XVT) Write(p []byte) (int, error) { return x.emu.Write(p) }

func (x *XVT) Responses() io.Reader { return x.emu }

func (x *XVT) Resize(cols, rows int) {
	x.emu.Resize(cols, rows)
	x.allDirty = true
}

func (x *XVT) Size() (cols, rows int) { return x.emu.Width(), x.emu.Height() }

func (x *XVT) InSync() bool { return x.inSync }

func (x *XVT) cursor() Cursor {
	pos := x.emu.CursorPosition()
	return Cursor{X: pos.X, Y: pos.Y, Visible: x.cursorVisible}
}

func (x *XVT) Flush() (map[int][]byte, Cursor) {
	cur := x.cursor()
	height := x.emu.Height()

	dirty := make(map[int]struct{})
	if x.allDirty {
		for y := 0; y < height; y++ {
			dirty[y] = struct{}{}
		}
	} else {
		touched := x.emu.Touched()
		for y, line := range touched {
			if line != nil && y < height {
				dirty[y] = struct{}{}
			}
		}
		// The cursor is composited into its row, so movement or visibility
		// change dirties the rows it leaves and enters.
		if cur != x.prev {
			if x.prev.Y >= 0 && x.prev.Y < height {
				dirty[x.prev.Y] = struct{}{}
			}
			if cur.Y >= 0 && cur.Y < height {
				dirty[cur.Y] = struct{}{}
			}
		}
	}

	rows := make(map[int][]byte, len(dirty))
	for y := range dirty {
		rows[y] = renderRow(x.emu, y, cur)
	}
	x.clearDirty()
	x.prev = cur
	return rows, cur
}

func (x *XVT) Snapshot() ([][]byte, Cursor) {
	cur := x.cursor()
	height := x.emu.Height()
	rows := make([][]byte, height)
	for y := 0; y < height; y++ {
		rows[y] = renderRow(x.emu, y, cur)
	}
	x.clearDirty()
	x.prev = cur
	return rows, cur
}

func (x *XVT) ScrollbackLen() int { return x.emu.ScrollbackLen() }

// RenderScrolled maps view row i to global line sbLen-offset+i: lines below
// sbLen come from scrollback, the rest from the live screen.
func (x *XVT) RenderScrolled(offset int) [][]byte {
	sb := x.emu.Scrollback()
	sbLen := sb.Len()
	if offset > sbLen {
		offset = sbLen
	}
	height := x.emu.Height()
	hidden := Cursor{Visible: false}
	rows := make([][]byte, height)
	for i := 0; i < height; i++ {
		global := sbLen - offset + i
		if global < sbLen {
			rows[i] = renderScrollLine(sb.Line(global), x.emu.Width())
		} else {
			rows[i] = renderRow(x.emu, global-sbLen, hidden)
		}
	}
	return rows
}

// clearDirty resets the emulator's per-line touch records in place (the
// emulator has no public clear; nil entries are what "untouched" means).
func (x *XVT) clearDirty() {
	touched := x.emu.Touched()
	for i := range touched {
		touched[i] = nil
	}
	x.allDirty = false
}
