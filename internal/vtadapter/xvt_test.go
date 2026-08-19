package vtadapter

import (
	"io"
	"strings"
	"testing"
)

func newTestTerm(t *testing.T, cols, rows int) *XVT {
	t.Helper()
	x := New(cols, rows)
	// Drain query responses so emulator writes can never block on the
	// unbuffered response pipe. Never closed, matching production use.
	go func() { _, _ = io.Copy(io.Discard, x.Responses()) }()
	return x
}

func plain(row []byte) string {
	s := string(row)
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b {
			for i < len(s) && s[i] != 'm' {
				i++
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func TestSnapshotRendersWrittenText(t *testing.T) {
	x := newTestTerm(t, 10, 3)
	_, _ = x.Write([]byte("hello"))
	rows, _ := x.Snapshot()
	if got := plain(rows[0]); got != "hello     " {
		t.Fatalf("row 0 = %q, want %q", got, "hello     ")
	}
}

func TestSnapshotRowsAreExactWidth(t *testing.T) {
	x := newTestTerm(t, 10, 2)
	_, _ = x.Write([]byte("hi"))
	rows, _ := x.Snapshot()
	for y, row := range rows {
		if got := len(plain(row)); got != 10 {
			t.Fatalf("row %d visible width = %d, want 10", y, got)
		}
	}
}

func TestFlushReportsOnlyDirtyRows(t *testing.T) {
	x := newTestTerm(t, 10, 4)
	_, _ = x.Write([]byte("a"))
	x.Snapshot() // settle

	_, _ = x.Write([]byte("\x1b[3;1Hmid")) // write on row 3 (1-based)
	rows, _ := x.Flush()
	if _, ok := rows[2]; !ok {
		t.Fatalf("row 2 should be dirty, got rows %v", keys(rows))
	}
	if _, ok := rows[3]; ok {
		t.Fatalf("row 3 should be clean, got rows %v", keys(rows))
	}
}

func TestFlushAfterFlushIsEmptyWithoutNewOutput(t *testing.T) {
	x := newTestTerm(t, 10, 3)
	_, _ = x.Write([]byte("hello"))
	x.Flush()
	rows, _ := x.Flush()
	if len(rows) != 0 {
		t.Fatalf("second flush should be empty, got rows %v", keys(rows))
	}
}

func TestCursorMovementDirtiesOldAndNewRows(t *testing.T) {
	x := newTestTerm(t, 10, 4)
	_, _ = x.Write([]byte("a"))
	x.Snapshot()

	_, _ = x.Write([]byte("\x1b[4;1H")) // move cursor row 1 → 4, no content change
	rows, _ := x.Flush()
	if _, ok := rows[0]; !ok {
		t.Fatalf("old cursor row 0 should re-render, got %v", keys(rows))
	}
	if _, ok := rows[3]; !ok {
		t.Fatalf("new cursor row 3 should re-render, got %v", keys(rows))
	}
}

func TestVisibleCursorCellIsReverseVideo(t *testing.T) {
	x := newTestTerm(t, 10, 2)
	_, _ = x.Write([]byte("ab\x1b[1;1H")) // cursor back onto 'a'
	rows, cur := x.Snapshot()
	if !cur.Visible || cur.X != 0 || cur.Y != 0 {
		t.Fatalf("cursor = %+v, want visible at 0,0", cur)
	}
	if !strings.Contains(string(rows[0]), "\x1b[7m") {
		t.Fatalf("row 0 should carry reverse-video for the cursor cell: %q", rows[0])
	}
}

func TestSyncModeTracksDec2026(t *testing.T) {
	x := newTestTerm(t, 10, 2)
	_, _ = x.Write([]byte("\x1b[?2026h"))
	if !x.InSync() {
		t.Fatal("InSync should be true after ?2026h")
	}
	_, _ = x.Write([]byte("\x1b[?2026l"))
	if x.InSync() {
		t.Fatal("InSync should be false after ?2026l")
	}
}

func TestTruecolorSgrSurvivesRender(t *testing.T) {
	x := newTestTerm(t, 12, 2)
	_, _ = x.Write([]byte("\x1b[38;2;255;100;0mX"))
	rows, _ := x.Snapshot()
	if !strings.Contains(string(rows[0]), "38;2;255;100;0") {
		t.Fatalf("truecolor sequence lost: %q", rows[0])
	}
}

func TestAltScreenSwitchDirtiesEverything(t *testing.T) {
	x := newTestTerm(t, 10, 3)
	_, _ = x.Write([]byte("main"))
	x.Snapshot()

	_, _ = x.Write([]byte("\x1b[?1049h")) // enter alt screen
	rows, _ := x.Flush()
	if len(rows) != 3 {
		t.Fatalf("alt-screen switch should dirty all 3 rows, got %d (%v)", len(rows), keys(rows))
	}
}

func TestResizeChangesReportedSize(t *testing.T) {
	x := newTestTerm(t, 10, 3)
	x.Resize(20, 6)
	cols, rows := x.Size()
	if cols != 20 || rows != 6 {
		t.Fatalf("size = %dx%d, want 20x6", cols, rows)
	}
}

func keys(m map[int][]byte) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// fiveLines writes five lines into a 3-row terminal: "one" and "two" scroll
// off into scrollback, "three".."five" stay on screen.
func fiveLines(t *testing.T) *XVT {
	t.Helper()
	x := newTestTerm(t, 10, 3)
	_, _ = x.Write([]byte("one\r\ntwo\r\nthree\r\nfour\r\nfive"))
	return x
}

func TestScrollbackAccumulatesScrolledOffLines(t *testing.T) {
	x := fiveLines(t)
	if got := x.ScrollbackLen(); got != 2 {
		t.Fatalf("scrollback len = %d, want 2", got)
	}
}

func TestRenderScrolledFullOffsetShowsOldest(t *testing.T) {
	x := fiveLines(t)
	rows := x.RenderScrolled(2)
	if got := strings.TrimRight(plain(rows[0]), " "); got != "one" {
		t.Fatalf("top row = %q, want %q", got, "one")
	}
}

func TestRenderScrolledMixesScrollbackAndScreen(t *testing.T) {
	x := fiveLines(t)
	rows := x.RenderScrolled(1) // view: two (scrollback), three, four (screen)
	top := strings.TrimRight(plain(rows[0]), " ")
	bottom := strings.TrimRight(plain(rows[2]), " ")
	if top != "two" || bottom != "four" {
		t.Fatalf("view = %q..%q, want two..four", top, bottom)
	}
}

func TestRenderScrolledClampsPastHistory(t *testing.T) {
	x := fiveLines(t)
	rows := x.RenderScrolled(99)
	if got := strings.TrimRight(plain(rows[0]), " "); got != "one" {
		t.Fatalf("top row = %q, want clamp to oldest %q", got, "one")
	}
}

func TestRenderScrolledLeavesDirtyTrackingAlone(t *testing.T) {
	x := fiveLines(t)
	x.Snapshot()
	x.RenderScrolled(1)
	rows, _ := x.Flush()
	if len(rows) != 0 {
		t.Fatalf("RenderScrolled must not dirty rows, flush got %v", keys(rows))
	}
}
