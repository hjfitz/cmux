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
	return renderCells(emu.Width(), y, cur, func(col int) *uv.Cell {
		return emu.CellAt(col, y)
	})
}

// renderScrollLine renders one scrollback line at the given width.
// Scrollback lines are stored trimmed, so columns past the end are blank.
func renderScrollLine(line uv.Line, width int) []byte {
	return renderCells(width, 0, Cursor{}, func(col int) *uv.Cell {
		if col >= len(line) {
			return nil
		}
		return &line[col]
	})
}

func renderCells(width, y int, cur Cursor, cellAt func(int) *uv.Cell) []byte {
	var b bytes.Buffer
	b.Grow(width + 16)
	b.WriteString(sgrReset)

	prev := uv.Style{}
	for col := 0; col < width; {
		content := " "
		advance := 1
		style := uv.Style{}
		if cell := cellAt(col); cell != nil {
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
