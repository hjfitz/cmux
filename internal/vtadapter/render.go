package vtadapter

import (
	"bytes"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/vt"
)

const sgrReset = "\x1b[m"

// renderRow renders one grid row as a self-contained ANSI string: it starts
// and ends at reset style so rows can be blitted in any order, and it covers
// every column so no erase sequences are needed. A visible cursor on this
// row is composited as a reverse-video cell.
func renderRow(emu *vt.Emulator, y int, cur Cursor) []byte {
	width := emu.Width()
	var b bytes.Buffer
	b.Grow(width + 16)
	b.WriteString(sgrReset)

	prev := uv.Style{}
	for col := 0; col < width; {
		content := " "
		advance := 1
		style := uv.Style{}
		if cell := emu.CellAt(col, y); cell != nil {
			if cell.Width == 0 { // wide-cell continuation; never rendered
				col++
				continue
			}
			if cell.Content != "" {
				content = cell.Content
			}
			if cell.Width > 1 {
				advance = cell.Width
			}
			style = cell.Style
		}
		if cur.Visible && y == cur.Y && col == cur.X {
			style.Attrs ^= uv.AttrReverse
		}
		if diff := style.Diff(&prev); diff != "" {
			b.WriteString(diff)
		}
		b.WriteString(content)
		prev = style
		col += advance
	}
	if !prev.IsZero() {
		b.WriteString(sgrReset)
	}
	return b.Bytes()
}
