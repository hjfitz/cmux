package daemon

import (
	"encoding/json"
	"fmt"

	"github.com/hjfitz/cmux/internal/events"
	"github.com/hjfitz/cmux/internal/instance"
	"github.com/hjfitz/cmux/internal/proto"
)

// window is a named split arrangement of panes — the unit the list shows
// and the client attaches to. Guarded by Server.mu.
type window struct {
	id           string
	name         string
	nameExplicit bool
	root         *lnode
	focusPane    string
	zoomed       bool
}

// newWindowLocked wraps a freshly spawned pane in its own window.
func (s *Server) newWindowLocked(m *managed) *window {
	w := &window{
		id:        "w-" + m.inst.ID,
		name:      m.name,
		focusPane: m.inst.ID,
		root:      leaf(m.inst.ID),
	}
	s.windows[w.id] = w
	s.winOrder = append(s.winOrder, w.id)
	m.windowID = w.id
	return w
}

// resolveWindowLocked finds a window by id, name, focused-pane title, or
// any member pane id/name.
func (s *Server) resolveWindowLocked(target string) *window {
	if w, ok := s.windows[target]; ok {
		return w
	}
	for _, w := range s.windows {
		if w.name == target {
			return w
		}
	}
	for _, w := range s.windows {
		if m := s.instances[w.focusPane]; m != nil && m.title != "" && m.title == target {
			return w
		}
	}
	if m := s.resolveLocked(target); m != nil && m.windowID != "" {
		return s.windows[m.windowID]
	}
	return nil
}

func (s *Server) removeWindowLocked(id string) {
	delete(s.windows, id)
	for i, wid := range s.winOrder {
		if wid == id {
			s.winOrder = append(s.winOrder[:i], s.winOrder[i+1:]...)
			break
		}
	}
	if s.focusedWin == id {
		s.focusedWin = ""
		if len(s.winOrder) > 0 {
			next := s.windows[s.winOrder[len(s.winOrder)-1]]
			s.focusedWin = next.id
			s.focusedID = next.focusPane
		} else {
			s.focusedID = ""
		}
	}
}

func (s *Server) windowInfosLocked() []proto.WindowInfo {
	out := make([]proto.WindowInfo, 0, len(s.winOrder))
	for _, wid := range s.winOrder {
		w, ok := s.windows[wid]
		if !ok {
			continue
		}
		info := proto.WindowInfo{
			ID:      w.id,
			Name:    w.name,
			Panes:   panesIn(w.root),
			Focused: w.id == s.focusedWin,
		}
		if !w.nameExplicit {
			if m := s.instances[w.focusPane]; m != nil && m.title != "" {
				info.Title = m.title
			}
		}
		out = append(out, info)
	}
	return out
}

// layoutOp mutates the focused window's tree on behalf of the attached
// client and re-applies the layout.
func (s *Server) layoutOp(c *conn, op proto.LayoutOp) error {
	s.mu.Lock()
	if s.attached != c {
		s.mu.Unlock()
		return fmt.Errorf("not attached")
	}
	w := s.windows[s.focusedWin]
	if w == nil {
		s.mu.Unlock()
		return fmt.Errorf("no focused window")
	}

	switch op.Op {
	case "split":
		src := s.instances[w.focusPane]
		if src == nil {
			s.mu.Unlock()
			return fmt.Errorf("no focused pane")
		}
		if st, _ := src.inst.State(); st != instance.Running {
			s.mu.Unlock()
			return fmt.Errorf("cannot split an exited pane")
		}
		cwd := src.inst.Cwd
		s.mu.Unlock()
		return s.splitFocused(w.id, op.Dir == "h", cwd)

	case "focus_dir":
		tiles, _ := s.currentTilesLocked(w)
		next := focusDir(tiles, w.focusPane, op.Dir)
		if next != "" {
			w.focusPane = next
			w.zoomed = false
			s.focusedID = next
		}
		s.mu.Unlock()
		if next != "" {
			s.pushLayout()
			s.pushState()
		}
		return nil

	case "resize":
		amount := op.Amount
		if amount <= 0 {
			amount = 10
		}
		tiles, _ := s.currentTilesLocked(w)
		changed := resizeDir(w.root, tiles, w.focusPane, op.Dir, amount)
		s.mu.Unlock()
		if changed {
			s.pushLayout()
			s.markStateDirty()
		}
		return nil

	case "zoom":
		w.zoomed = !w.zoomed && countPanes(w.root) > 1
		s.mu.Unlock()
		s.pushLayout()
		s.markStateDirty()
		return nil

	default:
		s.mu.Unlock()
		return fmt.Errorf("unknown layout op %q", op.Op)
	}
}

func countPanes(n *lnode) int { return len(panesIn(n)) }

// splitFocused spawns a new pane (claude in cwd, like tmux's
// split-window -c "#{pane_current_path}") into the window's focused leaf.
func (s *Server) splitFocused(windowID string, sideBySide bool, cwd string) error {
	resp := s.newPane(proto.NewReq{Cwd: cwd})
	if resp.Error != "" {
		return fmt.Errorf("%s", resp.Error)
	}

	s.mu.Lock()
	w := s.windows[windowID]
	m := s.instances[resp.ID]
	if w == nil || m == nil {
		s.mu.Unlock()
		return fmt.Errorf("window vanished during split")
	}
	if !splitLeaf(w.root, w.focusPane, m.inst.ID, sideBySide) {
		s.mu.Unlock()
		return fmt.Errorf("focused pane not in layout")
	}
	m.windowID = w.id
	w.focusPane = m.inst.ID
	w.zoomed = false
	if s.focusedWin == w.id {
		s.focusedID = m.inst.ID
	}
	s.mu.Unlock()

	s.pushLayout()
	s.pushState()
	s.emit(events.EvCreated, m, nil)
	return nil
}

// currentTilesLocked computes the focused window's tiles for the current
// pane area (zoom collapses to a single full-area tile).
func (s *Server) currentTilesLocked(w *window) ([]Tile, []Divider) {
	if w.zoomed && countPanes(w.root) > 1 {
		return []Tile{{Pane: w.focusPane, X: 0, Y: 0, W: s.paneCols, H: s.paneRows}}, nil
	}
	return computeLayout(w.root, 0, 0, s.paneCols, s.paneRows)
}

// pushLayout sizes every visible pane to its tile and ships the layout plus
// a full grid frame per tile to the attached rendered client.
func (s *Server) pushLayout() {
	s.mu.Lock()
	c := s.attached
	if c == nil || s.attachMode != proto.AttachRender {
		s.mu.Unlock()
		return
	}
	w := s.windows[s.focusedWin]
	if w == nil {
		s.visible = map[string]bool{}
		s.mu.Unlock()
		return
	}
	tiles, divs := s.currentTilesLocked(w)

	layout := proto.Layout{WindowID: w.id, Zoomed: w.zoomed}
	visible := make(map[string]bool, len(tiles))
	targets := make([]*managed, 0, len(tiles))
	sizes := make([]Tile, 0, len(tiles))
	for _, t := range tiles {
		visible[t.Pane] = true
		layout.Tiles = append(layout.Tiles, proto.LayoutTile{
			Pane: t.Pane, X: t.X, Y: t.Y, Cols: t.W, Rows: t.H,
			Focused: t.Pane == w.focusPane,
		})
		if m := s.instances[t.Pane]; m != nil {
			targets = append(targets, m)
			sizes = append(sizes, t)
		}
	}
	for _, d := range divs {
		layout.Dividers = append(layout.Dividers, proto.LayoutDivider{X: d.X, Y: d.Y, Len: d.Len, Vertical: d.Vertical})
	}
	s.visible = visible
	s.mu.Unlock()

	c.sendJSON(proto.TLayout, layout)
	for i, m := range targets {
		t := sizes[i]
		m.emuMu.Lock()
		curCols, curRows := m.emu.Size()
		if curCols != t.W || curRows != t.H {
			m.emu.Resize(t.W, t.H)
		}
		var rows [][]byte
		hdr := proto.TileHdr{ID: m.inst.ID, Cols: t.W, Full: true}
		if m.scroll > 0 {
			sbLen := m.emu.ScrollbackLen()
			m.scroll = min(m.scroll, sbLen)
			m.scrollSb = sbLen
			rows = m.emu.RenderScrolled(m.scroll)
			hdr.Scroll, hdr.ScrollLen = m.scroll, sbLen
		} else {
			rows, _ = m.emu.Snapshot()
		}
		m.emuMu.Unlock()
		if curCols != t.W || curRows != t.H {
			if st, _ := m.inst.State(); st == instance.Running {
				_ = m.inst.Resize(t.W, t.H)
			}
		}
		hdr.Rows = len(rows)
		s.sendTile(c, hdr, rowsToBatch(rows))
	}
}

// scrollOp moves the focused pane's scrollback view and ships the scrolled
// grid as a full tile. Offset 0 is the live view.
func (s *Server) scrollOp(c *conn, op proto.ScrollOp) error {
	s.mu.Lock()
	if s.attached != c {
		s.mu.Unlock()
		return fmt.Errorf("not attached")
	}
	w := s.windows[s.focusedWin]
	if w == nil {
		s.mu.Unlock()
		return fmt.Errorf("no focused window")
	}
	m := s.instances[w.focusPane]
	s.mu.Unlock()
	if m == nil {
		return fmt.Errorf("no focused pane")
	}

	amount := op.Amount
	if amount <= 0 {
		amount = 1
	}

	m.emuMu.Lock()
	sbLen := m.emu.ScrollbackLen()
	prev := m.scroll
	switch op.Op {
	case "up":
		m.scroll += amount
	case "down":
		m.scroll -= amount
	case "top":
		m.scroll = sbLen
	case "bottom", "reset":
		m.scroll = 0
	default:
		m.emuMu.Unlock()
		return fmt.Errorf("unknown scroll op %q", op.Op)
	}
	m.scroll = max(0, min(m.scroll, sbLen))
	m.scrollSb = sbLen
	changed := m.scroll != prev
	if !changed && op.Op != "reset" {
		m.emuMu.Unlock()
		return nil
	}
	cols, _ := m.emu.Size()
	var rows [][]byte
	hdr := proto.TileHdr{ID: m.inst.ID, Cols: cols, Full: true}
	if m.scroll > 0 {
		rows = m.emu.RenderScrolled(m.scroll)
		hdr.Scroll, hdr.ScrollLen = m.scroll, sbLen
	} else {
		rows, _ = m.emu.Snapshot()
	}
	m.emuMu.Unlock()

	hdr.Rows = len(rows)
	s.sendTile(c, hdr, rowsToBatch(rows))
	return nil
}

func rowsToBatch(rows [][]byte) []proto.RowData {
	batch := make([]proto.RowData, len(rows))
	for y, row := range rows {
		batch[y] = proto.RowData{Y: y, Data: row}
	}
	return batch
}

func (s *Server) sendTile(c *conn, hdr proto.TileHdr, batch []proto.RowData) {
	raw, err := json.Marshal(hdr)
	if err != nil {
		return
	}
	c.send(proto.TTile, proto.EncodePreview(raw, batch))
}
