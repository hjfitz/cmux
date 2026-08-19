// Package vtadapter wraps a terminal emulator behind a small interface so
// the daemon never depends on a specific emulator's API — the emulator is
// the most likely component to need swapping.
package vtadapter

import "io"

type Cursor struct {
	X, Y    int
	Visible bool
}

// Terminal is a server-side terminal emulator for one instance. The caller
// must serialize Write, Resize, Flush and Snapshot (the daemon holds a
// per-instance lock); Responses may be read concurrently.
type Terminal interface {
	// Write feeds PTY output into the emulator.
	Write(p []byte) (int, error)

	// Responses streams the emulator's replies to terminal queries (DA1,
	// DSR, ...). It must be drained continuously back into the PTY: the
	// underlying pipe is unbuffered, so an unread response blocks Write.
	// The reader is never closed — x/vt's Close races its own Read/Write on
	// an unsynchronized flag, so the drain goroutine is left to park on the
	// empty pipe once the instance exits and no more writes can occur.
	Responses() io.Reader

	Resize(cols, rows int)
	Size() (cols, rows int)

	// InSync reports whether the application is inside a DEC-2026
	// synchronized update; callers should hold flushes briefly while true.
	InSync() bool

	// Flush renders every row dirtied since the last Flush/Snapshot,
	// keyed by row index. The cursor is composited into its row.
	Flush() (rows map[int][]byte, cur Cursor)

	// Snapshot renders every row and resets dirty tracking.
	Snapshot() (rows [][]byte, cur Cursor)

	// ScrollbackLen is how many lines have scrolled off the main screen.
	ScrollbackLen() int

	// RenderScrolled renders the view shifted up into scrollback by offset
	// lines (clamped by the caller), cursor hidden. Dirty tracking is left
	// alone: this is a side view, not a flush.
	RenderScrolled(offset int) [][]byte
}
