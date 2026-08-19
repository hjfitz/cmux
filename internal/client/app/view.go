package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/hjfitz/cmux/internal/proto"
)

func (m *Model) View() string {
	if m.width == 0 || m.height == 0 {
		return ""
	}
	paneW := m.viewPaneWidth()
	sbW := m.viewSidebarCols()

	body := m.height - 1 // bottom row is the status bar
	var sbLines []string
	if sbW > 0 && body > 0 {
		if m.sbDirty || m.sbCache == nil || m.sbCacheW != sbW || m.sbCacheH != body {
			m.sbCache = m.sidebarLines(body, sbW)
			m.sbCacheW, m.sbCacheH = sbW, body
			m.sbDirty = false
		}
		sbLines = m.sbCache
	}

	// While hovering another window in the list, the pane area shows its
	// grid (at its own size, clipped) instead of the focused window.
	previewing := m.inSidebar && m.previewID != "" && m.previewGrid != nil

	var b strings.Builder
	for y := 0; y < body; y++ {
		if previewing {
			b.WriteString(displayRow(m.previewGrid, y, paneW))
		} else {
			b.WriteString(fit(m.compositeRow(y), paneW))
		}
		if sbW > 0 {
			b.WriteString(m.th.dividerBar)
			b.WriteString(sbLines[y])
		}
		b.WriteByte('\n')
	}
	b.WriteString(m.statusBar(m.width))
	return b.String()
}

// compositeRow renders one screen row of the tiled layout: the tiles
// covering that row left-to-right (depth-first tile order is x-order at any
// fixed row) with divider cells in the gaps.
func (m *Model) compositeRow(y int) string {
	if m.layout == nil || len(m.layout.Tiles) == 0 {
		return ""
	}
	var b strings.Builder
	x := 0
	for _, t := range m.layout.Tiles {
		if y < t.Y || y >= t.Y+t.Rows || t.Cols <= 0 {
			continue
		}
		if t.X > x {
			b.WriteString(m.dividerRun(x, y, t.X-x))
			x = t.X
		}
		b.WriteString(displayRow(m.grids[t.Pane], y-t.Y, t.Cols))
		x += t.Cols
	}
	return b.String()
}

// dividerRun renders divider cells, painting the stretch that borders the
// focused pane in the accent colour so the active split is obvious.
func (m *Model) dividerRun(x, y, n int) string {
	var out strings.Builder
	var run strings.Builder
	runAccent := false
	flush := func() {
		if run.Len() == 0 {
			return
		}
		style := m.th.divider
		if runAccent {
			style = m.th.focusBorder
		}
		out.WriteString(style.Render(run.String()))
		run.Reset()
	}
	for i := 0; i < n; i++ {
		cx := x + i
		accent := m.bordersFocused(cx, y)
		if run.Len() > 0 && accent != runAccent {
			flush()
		}
		runAccent = accent
		if m.divVert[[2]int{cx, y}] {
			run.WriteRune('│')
		} else {
			run.WriteRune('─')
		}
	}
	flush()
	return out.String()
}

// bordersFocused reports whether a divider cell touches the focused tile.
func (m *Model) bordersFocused(cx, y int) bool {
	t := m.focusedTile
	if t == nil {
		return false
	}
	onVertical := (cx == t.X-1 || cx == t.X+t.Cols) && y >= t.Y-1 && y <= t.Y+t.Rows
	onHorizontal := (y == t.Y-1 || y == t.Y+t.Rows) && cx >= t.X-1 && cx <= t.X+t.Cols
	return onVertical || onHorizontal
}

// displayRow serves the pre-fitted string when its width still matches;
// mismatches (a resize awaiting its snapshot, or the browse-mode clip)
// refit from the raw row.
func displayRow(rows []paneRow, y, paneW int) string {
	if y >= len(rows) {
		return fit("", paneW)
	}
	r := rows[y]
	if r.w == paneW && r.disp != "" {
		return r.disp
	}
	return fit(string(r.raw), paneW)
}

// fit truncates or pads s (ANSI-aware) to exactly w visible columns.
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = ansi.Truncate(s, w, "")
	if pad := w - ansi.StringWidth(s); pad > 0 {
		s += strings.Repeat(" ", pad)
	}
	return s
}

// effectiveStatus folds cmux lifecycle and claude enrichment into one word.
func effectiveStatus(i proto.InstanceInfo) string {
	switch i.Status {
	case "exited":
		return "done"
	case "crashed":
		return "error"
	}
	switch i.ClaudeStatus {
	case "busy":
		return "working"
	case "waiting", "idle", "shell":
		return i.ClaudeStatus
	}
	return "working"
}

func (m *Model) sidebarLines(h, w int) []string {
	lines := make([]string, 0, h)
	lines = append(lines, m.th.header.Render(fit(" WINDOWS", w)))

	for idx, win := range m.windows {
		if len(lines) >= h-2 {
			break
		}
		lines = append(lines, m.windowLine(idx, win, w))
		if len(win.Panes) > 1 {
			for _, paneID := range win.Panes {
				if len(lines) >= h-2 {
					break
				}
				lines = append(lines, m.paneLine(paneID, w))
			}
		}
	}
	for len(lines) < h-2 {
		lines = append(lines, fit("", w))
	}

	lines = append(lines, m.th.footer.Render(fit(" "+m.aggregates(), w)))
	lines = append(lines, m.bottomLine(w))
	return lines[:h]
}

func (m *Model) paneInfo(id string) *proto.InstanceInfo {
	for i := range m.instances {
		if m.instances[i].ID == id {
			return &m.instances[i]
		}
	}
	return nil
}

// windowStatus rolls a window's panes up to the state that most deserves
// attention; rep is the pane that carried that state.
func (m *Model) windowStatus(win proto.WindowInfo) (status, waitingFor string, started time.Time, rep *proto.InstanceInfo) {
	rank := map[string]int{"waiting": 0, "error": 1, "working": 2, "shell": 3, "idle": 4, "done": 5}
	best := 99
	for _, id := range win.Panes {
		p := m.paneInfo(id)
		if p == nil {
			continue
		}
		if started.IsZero() || p.StartedAt.Before(started) {
			started = p.StartedAt
		}
		s := effectiveStatus(*p)
		if r, ok := rank[s]; ok && r < best {
			best, status, rep = r, s, p
			if s == "waiting" {
				waitingFor = p.WaitingFor
			} else {
				waitingFor = ""
			}
		}
	}
	if status == "" {
		status = "done"
	}
	return status, waitingFor, started, rep
}

func windowDisplayName(win proto.WindowInfo) string {
	if win.Title != "" {
		return win.Title
	}
	return win.Name
}

func (m *Model) windowLine(idx int, win proto.WindowInfo, w int) string {
	status, waitingFor, started, rep := m.windowStatus(win)
	glyph, style := m.th.glyphFor(status)

	num := " "
	if idx < 9 {
		num = string(rune('1' + idx))
	}
	marker := " "
	if win.Focused {
		marker = "*"
	}
	name := windowDisplayName(win)
	if status == "waiting" {
		var since time.Time
		if rep != nil {
			since = rep.WaitingSince
		}
		name += waitSuffix(waitingFor, since)
	}
	elapsed := fmt.Sprintf("%4s", shortElapsed(started))

	// " 1*◐ name ⊞2……… 12m "
	nameW := w - 11
	name = fit(truncName(name, nameW), nameW)
	line := " " + num + marker + glyph + " " + name + elapsed + " "

	if m.inSidebar && idx == m.sel {
		return m.th.selected.Render(fit(ansi.Strip(line), w))
	}
	// Style only the glyph so the rest stays theme-neutral.
	styled := strings.Replace(line, glyph, style.Render(glyph), 1)
	return fit(styled, w)
}

// paneLine is the indented sub-row a split window gets per pane; ▸ marks
// the pane holding input focus.
func (m *Model) paneLine(paneID string, w int) string {
	p := m.paneInfo(paneID)
	if p == nil {
		return fit("", w)
	}
	glyph, style := m.th.glyphFor(effectiveStatus(*p))
	marker := " "
	if p.Focused {
		marker = "▸"
	}
	name := p.Name
	if p.Title != "" {
		name = p.Title
	}
	nameW := w - 8
	line := "    " + marker + style.Render(glyph) + " " + m.th.dim.Render(fit(truncName(name, nameW), nameW))
	return fit(line, w)
}

func truncName(s string, w int) string {
	if w <= 0 {
		return ""
	}
	return ansi.Truncate(s, w, "…")
}

// waitSuffix renders what a wait is for and how long it has lasted:
// " (permission 4m)", " (permission)", " (4m)", or "".
func waitSuffix(waitingFor string, since time.Time) string {
	age := shortElapsed(since)
	switch {
	case waitingFor != "" && age != "":
		return " (" + waitingFor + " " + age + ")"
	case waitingFor != "":
		return " (" + waitingFor + ")"
	case age != "":
		return " (" + age + ")"
	}
	return ""
}

func shortElapsed(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	case d >= time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d >= time.Minute:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	default:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
}

func (m *Model) aggregates() string {
	counts := map[string]int{}
	for _, inst := range m.instances {
		counts[effectiveStatus(inst)]++
	}
	parts := make([]string, 0, 5)
	for _, s := range []string{"working", "waiting", "idle", "shell", "done", "error"} {
		if counts[s] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[s], s))
		}
	}
	if len(parts) == 0 {
		return "no instances"
	}
	return strings.Join(parts, " · ")
}

func (m *Model) bottomLine(w int) string {
	switch {
	case m.renaming:
		return m.th.notice.Render(fit(" rename: "+m.renameBuf+"▌", w))
	case m.confirmKill != "":
		name := m.confirmKill
		for _, inst := range m.instances {
			if inst.ID == m.confirmKill {
				name = inst.Name
			}
		}
		return m.th.notice.Render(fit(" kill "+name+"? y/n", w))
	case m.notice != "":
		return m.th.notice.Render(fit(" "+m.notice, w))
	case m.inSidebar:
		return m.th.dim.Render(fit(" ↑↓ ⏎ · r name · x kill", w))
	default:
		return m.th.dim.Render(fit(" C-a: s list · d detach", w))
	}
}
