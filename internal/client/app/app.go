// Package app is the bubbletea UI for a rendered attach session: the focused
// instance's terminal blitted on the left, the instance sidebar on the right.
// It renders and reacts to messages only — raw keyboard input is owned by the
// client's Router, which feeds it messages.
package app

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/hjfitz/cmux/internal/client"
	"github.com/hjfitz/cmux/internal/proto"
)

const (
	sidebarWidth = 26
	// Browsing the list widens it so full titles read; the pane is clipped
	// view-side and NO PTY is resized — leaving the list restores the exact
	// layout with zero SIGWINCH churn.
	sidebarListWidth = 50
)

// --- messages (sent by the socket reader and the input router) --------------

type (
	// LayoutMsg replaces the whole tile arrangement of the focused window.
	LayoutMsg struct {
		Layout proto.Layout
	}
	// TileMsg carries one flush of rows for one pane's grid: one
	// Update/View cycle per flush keeps the client off the critical path.
	TileMsg struct {
		Hdr  proto.TileHdr
		Rows []proto.RowData
	}
	// PreviewMsg carries a hovered window's grid at its own size.
	PreviewMsg struct {
		ID         string
		Cols, Rows int
		Data       []proto.RowData
	}
	StateMsg struct {
		Instances []proto.InstanceInfo
		Windows   []proto.WindowInfo
		Usage     *proto.UsageInfo
	}
	ByeMsg struct {
		Reason string
		Lost   bool // connection dropped without a bye
	}
	ErrorNoticeMsg struct {
		Msg string
	}
	NewCreatedMsg struct {
		ID, Name, Error string
	}
	ModeMsg struct {
		Mode client.RouterMode
	}
	SidebarKeyMsg struct {
		Key  client.SidebarKey
		Rune rune
	}
	CommandMsg struct {
		Command byte
	}

	tickMsg time.Time
)

// Model is the root bubbletea model.
type Model struct {
	conn   *client.Conn
	router *client.Router // nil in view-only tests
	cwd    string
	th     theme

	width, height int

	// The focused window's tile arrangement and one grid per visible pane.
	layout  *proto.Layout
	grids   map[string][]paneRow
	divVert map[[2]int]bool // divider cells that are vertical bars

	// Cached sidebar block; rebuilt only when something other than row
	// traffic changes (the row path is the hot path).
	sbCache  []string
	sbDirty  bool
	sbCacheW int
	sbCacheH int

	instances []proto.InstanceInfo
	windows   []proto.WindowInfo
	usage     *proto.UsageInfo
	focusedID string // focused pane id (from InstanceInfo.Focused)

	sidebarVisible bool
	inSidebar      bool
	sel            int
	confirmKill    string // instance id awaiting y/n
	renaming       bool
	renameID       string
	renameBuf      string

	previewID   string
	previewGrid []paneRow
	focusedTile *proto.LayoutTile

	inScroll  bool
	scrollPos int // focused pane's lines-up-from-live (0 = live)
	scrollLen int // scrollback depth it was clamped against

	notice       string
	lastError    string
	detachReason string
}

func New(conn *client.Conn, router *client.Router, cwd string) *Model {
	return &Model{
		conn: conn, router: router, cwd: cwd, th: defaultTheme(),
		sidebarVisible: true,
		grids:          make(map[string][]paneRow),
	}
}

// leaveSidebar returns input ownership to the PTY. The router's ModeMsg will
// follow, but local state flips immediately so the very next frame is right.
func (m *Model) leaveSidebar() {
	m.inSidebar = false
	m.confirmKill = ""
	m.renaming = false
	m.renameBuf = ""
	m.clearPreview(true)
	if m.router != nil {
		// Quiet: this runs inside Update, and the router's normal emit
		// path would deadlock the event loop it is called from.
		m.router.SetModeQuiet(client.ModePassthrough)
	}
}

// requestPreview asks the daemon for the selected window's grid; hovering
// the focused window just shows it live, so preview clears instead.
func (m *Model) requestPreview() {
	if !m.inSidebar || m.sel < 0 || m.sel >= len(m.windows) {
		return
	}
	w := m.windows[m.sel]
	if w.Focused {
		m.clearPreview(true)
		return
	}
	if w.ID == m.previewID {
		return
	}
	m.previewID = w.ID
	m.previewGrid = nil
	if m.conn != nil {
		_ = m.conn.WriteJSON(proto.TPreviewReq, proto.PreviewReq{Target: w.ID})
	}
}

func (m *Model) clearPreview(tellDaemon bool) {
	if tellDaemon && m.previewID != "" && m.conn != nil {
		_ = m.conn.WriteJSON(proto.TPreviewReq, proto.PreviewReq{})
	}
	m.previewID = ""
	m.previewGrid = nil
}

// DetachReason is read by the CLI after the program exits.
func (m *Model) DetachReason() string { return m.detachReason }

func (m *Model) Init() tea.Cmd { return tick() }

func tick() tea.Cmd {
	return tea.Tick(15*time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// sidebarCols is the PTY-layout sidebar width: what the daemon sizes the
// focused instance against. Browsing the list never changes it.
func (m *Model) sidebarCols() int {
	if !m.sidebarVisible {
		return 0
	}
	return sidebarWidth
}

// viewSidebarCols is the width the sidebar is DRAWN at: wider while
// browsing, clipping the pane view-side only.
func (m *Model) viewSidebarCols() int {
	if m.inSidebar {
		w := sidebarListWidth
		if maxW := m.width / 2; w > maxW {
			w = maxW
		}
		if w < sidebarWidth {
			w = sidebarWidth
		}
		return w
	}
	return m.sidebarCols()
}

func (m *Model) sendResize() {
	if m.width == 0 || m.height <= 1 {
		return
	}
	// The bottom row is the status bar, so the pane gets one row less.
	_ = m.conn.WriteJSON(proto.TResize, proto.Resize{
		Cols: m.width, Rows: m.height - 1, SidebarCols: m.sidebarCols(),
	})
}

// paneRow keeps both the wire bytes and the display-ready fitted string so
// View() is a plain join on the hot path.
type paneRow struct {
	raw  []byte
	disp string
	w    int
}

func (m *Model) applyTile(msg TileMsg) {
	if m.focusedTile != nil && msg.Hdr.ID == m.focusedTile.Pane {
		m.scrollPos, m.scrollLen = msg.Hdr.Scroll, msg.Hdr.ScrollLen
	}
	grid := m.grids[msg.Hdr.ID]
	if msg.Hdr.Full || len(grid) != msg.Hdr.Rows {
		grid = make([]paneRow, msg.Hdr.Rows)
	}
	for _, r := range msg.Rows {
		if r.Y < 0 || r.Y >= len(grid) {
			continue
		}
		grid[r.Y] = paneRow{raw: r.Data, disp: fit(string(r.Data), msg.Hdr.Cols), w: msg.Hdr.Cols}
	}
	m.grids[msg.Hdr.ID] = grid
}

func (m *Model) applyLayout(l proto.Layout) {
	m.layout = &l
	m.focusedTile = nil
	for i := range l.Tiles {
		if l.Tiles[i].Focused {
			t := l.Tiles[i]
			m.focusedTile = &t
		}
	}
	m.divVert = make(map[[2]int]bool, len(l.Dividers))
	keep := make(map[string]bool, len(l.Tiles))
	for _, t := range l.Tiles {
		keep[t.Pane] = true
	}
	for id := range m.grids {
		if !keep[id] {
			delete(m.grids, id)
		}
	}
	for _, d := range l.Dividers {
		if !d.Vertical {
			continue
		}
		for i := 0; i < d.Len; i++ {
			m.divVert[[2]int{d.X, d.Y + i}] = true
		}
	}
}

// paneWidth is the PTY-layout pane width (what rows arrive sized for).
func (m *Model) paneWidth() int {
	w := m.width
	if sb := m.sidebarCols(); sb > 0 {
		w -= sb + 1
	}
	return w
}

// viewPaneWidth is the pane width actually drawn this frame.
func (m *Model) viewPaneWidth() int {
	w := m.width
	if sb := m.viewSidebarCols(); sb > 0 {
		w -= sb + 1
	}
	return w
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	// Tile traffic is the only hot path; everything else may invalidate the
	// cached sidebar block.
	switch msg.(type) {
	case TileMsg:
	default:
		m.sbDirty = true
	}

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.sendResize()

	case LayoutMsg:
		m.applyLayout(msg.Layout)

	case TileMsg:
		m.applyTile(msg)

	case PreviewMsg:
		// Stale frames (already left the list or moved on) are dropped.
		if m.inSidebar && msg.ID == m.previewID {
			grid := make([]paneRow, msg.Rows)
			w := m.viewPaneWidth()
			for _, r := range msg.Data {
				if r.Y >= 0 && r.Y < len(grid) {
					grid[r.Y] = paneRow{raw: r.Data, disp: fit(string(r.Data), w), w: w}
				}
			}
			m.previewGrid = grid
		}

	case StateMsg:
		m.instances = msg.Instances
		m.windows = msg.Windows
		m.usage = msg.Usage
		m.focusedID = ""
		for _, i := range msg.Instances {
			if i.Focused {
				m.focusedID = i.ID
			}
		}
		if m.sel >= len(m.windows) {
			m.sel = max(0, len(m.windows)-1)
			m.requestPreview()
		}

	case ByeMsg:
		if m.detachReason != "" {
			// A quit (e.g. detach) is already in flight; the connection
			// closing behind it is expected, not news.
			return m, tea.Quit
		}
		m.detachReason = msg.Reason
		if msg.Lost {
			// A hard drop right after a daemon error usually IS that error
			// (e.g. attach refused), so surface it instead.
			if m.lastError != "" {
				m.detachReason = m.lastError
			} else if m.detachReason == "" {
				m.detachReason = "connection to daemon lost"
			}
		}
		return m, tea.Quit

	case ErrorNoticeMsg:
		m.lastError = msg.Msg
		m.notice = msg.Msg

	case NewCreatedMsg:
		if msg.Error != "" {
			m.notice = msg.Error
		} else {
			_ = m.conn.WriteJSON(proto.TFocus, proto.Focus{Target: msg.ID})
		}

	case ModeMsg:
		m.inSidebar = msg.Mode == client.ModeSidebar
		if msg.Mode == client.ModeScroll {
			m.enterScroll()
		} else {
			m.inScroll = false
		}
		if m.inSidebar {
			if !m.sidebarVisible {
				// Explicit layout change (unlike list expansion, which is
				// view-side only): the pane must actually shrink.
				m.sidebarVisible = true
				m.sendResize()
			}
			m.notice = ""
			m.syncSelToFocused()
		} else {
			m.confirmKill = ""
			m.renaming = false
			m.renameBuf = ""
			m.clearPreview(true)
		}

	case SidebarKeyMsg:
		if m.inScroll {
			m.updateScrollKey(msg)
		} else {
			m.updateSidebarKey(msg)
		}

	case CommandMsg:
		return m.updateCommand(msg.Command)

	case tickMsg:
		return m, tick() // re-render for elapsed times
	}
	return m, nil
}

func (m *Model) syncSelToFocused() {
	for i, w := range m.windows {
		if w.Focused {
			m.sel = i
			return
		}
	}
}

func (m *Model) layoutOp(op, dir string, amount int) {
	_ = m.conn.WriteJSON(proto.TLayoutOp, proto.LayoutOp{Op: op, Dir: dir, Amount: amount})
}

// updateCommand handles prefix commands. The bindings mirror the user's
// tmux config: -/C-d and |/C-f split, h/j/k/l (+ctrl) move pane focus,
// C-q/C-w/C-e/C-r resize by 10, z zooms, c/C-c opens a new window.
func (m *Model) updateCommand(cmd byte) (tea.Model, tea.Cmd) {
	switch cmd {
	case 'd':
		_ = m.conn.WriteJSON(proto.TDetach, struct{}{})
		m.detachReason = "detached"
		return m, tea.Quit
	case 'c', 0x03: // C-c, like tmux new-window
		_ = m.conn.WriteJSON(proto.TNewReq, proto.NewReq{Cwd: m.cwd})
	case 'N': // shift-n: a plain terminal window instead of claude
		_ = m.conn.WriteJSON(proto.TNewReq, proto.NewReq{Cwd: m.cwd, Shell: true})
	case 'n':
		m.cycleWindow(1)
	case 'p':
		m.cycleWindow(-1)
	case '-', 0x04: // C-d
		m.layoutOp("split", "v", 0)
	case '|', 0x06: // C-f
		m.layoutOp("split", "h", 0)
	case 'h', 0x08:
		m.layoutOp("focus_dir", "left", 0)
	case 'j', 0x0a:
		m.layoutOp("focus_dir", "down", 0)
	case 'k', 0x0b:
		m.layoutOp("focus_dir", "up", 0)
	case 'l', 0x0c:
		m.layoutOp("focus_dir", "right", 0)
	case 0x11: // C-q
		m.layoutOp("resize", "left", 10)
	case 0x17: // C-w
		m.layoutOp("resize", "down", 10)
	case 0x05: // C-e
		m.layoutOp("resize", "up", 10)
	case 0x12: // C-r
		m.layoutOp("resize", "right", 10)
	case 'z':
		m.layoutOp("zoom", "", 0)
	case 'r':
		m.sendResize() // daemon re-lays-out on every resize: force repaint
	default:
		if cmd >= '1' && cmd <= '9' {
			n := int(cmd - '1')
			if n < len(m.windows) {
				m.focusWindow(m.windows[n])
			}
		}
	}
	return m, nil
}

func (m *Model) focusWindow(w proto.WindowInfo) {
	_ = m.conn.WriteJSON(proto.TFocus, proto.Focus{Target: w.ID})
}

// cycleWindow moves to the next/previous window in list order, wrapping.
func (m *Model) cycleWindow(delta int) {
	if len(m.windows) < 2 {
		return
	}
	m.focusWindow(m.windows[m.nextWindowIndex(delta)])
}

func (m *Model) nextWindowIndex(delta int) int {
	n := len(m.windows)
	if n == 0 {
		return 0
	}
	cur := 0
	for i, w := range m.windows {
		if w.Focused {
			cur = i
			break
		}
	}
	return (cur + delta + n) % n
}

// enterScroll starts browsing the focused pane's scrollback. There is
// nothing to browse without a focused tile, so it bounces straight back.
func (m *Model) enterScroll() {
	if m.focusedTile == nil {
		m.inScroll = false
		if m.router != nil {
			m.router.SetModeQuiet(client.ModePassthrough)
		}
		return
	}
	m.inScroll = true
}

func (m *Model) leaveScroll() {
	m.inScroll = false
	m.scrollOp("reset", 0)
	if m.router != nil {
		m.router.SetModeQuiet(client.ModePassthrough)
	}
}

func (m *Model) scrollOp(op string, amount int) {
	if m.conn == nil {
		return
	}
	_ = m.conn.WriteJSON(proto.TScrollOp, proto.ScrollOp{Op: op, Amount: amount})
}

// updateScrollKey drives scroll mode, tmux-copy-mode style: j/k/arrows one
// line, C-u/C-d half a page, PgUp/PgDn a page, g/G ends, q/Esc/Enter leave.
func (m *Model) updateScrollKey(msg SidebarKeyMsg) {
	page := 10
	if m.focusedTile != nil && m.focusedTile.Rows > 1 {
		page = m.focusedTile.Rows
	}
	switch msg.Key {
	case client.KeyUp:
		m.scrollOp("up", 1)
	case client.KeyDown:
		m.scrollOp("down", 1)
	case client.KeyCtrlU:
		m.scrollOp("up", page/2)
	case client.KeyCtrlD:
		m.scrollOp("down", page/2)
	case client.KeyPgUp:
		m.scrollOp("up", page)
	case client.KeyPgDn:
		m.scrollOp("down", page)
	case client.KeyEsc, client.KeyEnter:
		m.leaveScroll()
	case client.KeyRune:
		switch msg.Rune {
		case 'k':
			m.scrollOp("up", 1)
		case 'j':
			m.scrollOp("down", 1)
		case 'u':
			m.scrollOp("up", page/2)
		case 'd':
			m.scrollOp("down", page/2)
		case 'g':
			m.scrollOp("top", 0)
		case 'G':
			m.scrollOp("bottom", 0)
		case 'q':
			m.leaveScroll()
		}
	}
}

func (m *Model) updateSidebarKey(msg SidebarKeyMsg) {
	if m.renaming {
		m.updateRenameKey(msg)
		return
	}
	if m.confirmKill != "" {
		if msg.Key == client.KeyRune && msg.Rune == 'y' {
			_ = m.conn.WriteJSON(proto.TKillReq, proto.KillReq{Target: m.confirmKill})
		}
		m.confirmKill = ""
		return
	}
	switch msg.Key {
	case client.KeyUp:
		m.moveSel(-1)
	case client.KeyDown:
		m.moveSel(1)
	case client.KeyEnter:
		if m.sel < len(m.windows) {
			m.focusWindow(m.windows[m.sel])
		}
		m.leaveSidebar()
	case client.KeyEsc:
		m.leaveSidebar()
	case client.KeyRune:
		switch msg.Rune {
		case 'j':
			m.moveSel(1)
		case 'k':
			m.moveSel(-1)
		case 'q':
			m.leaveSidebar()
		case 'x':
			if m.sel < len(m.windows) {
				m.confirmKill = m.windows[m.sel].ID
			}
		case 'r':
			if m.sel < len(m.windows) {
				m.renaming = true
				m.renameID = m.windows[m.sel].ID
				m.renameBuf = ""
			}
		}
	}
}

// moveSel shifts the selection and hover-previews whatever it lands on.
func (m *Model) moveSel(delta int) {
	next := m.sel + delta
	if next < 0 || next >= len(m.windows) {
		return
	}
	m.sel = next
	m.requestPreview()
}

func (m *Model) updateRenameKey(msg SidebarKeyMsg) {
	switch msg.Key {
	case client.KeyRune:
		m.renameBuf += string(msg.Rune)
	case client.KeyBackspace:
		if len(m.renameBuf) > 0 {
			runes := []rune(m.renameBuf)
			m.renameBuf = string(runes[:len(runes)-1])
		}
	case client.KeyEnter:
		if m.renameBuf != "" {
			_ = m.conn.WriteJSON(proto.TRenameReq, proto.RenameReq{Target: m.renameID, NewName: m.renameBuf})
		}
		m.leaveSidebar()
	case client.KeyEsc:
		// Cancel the rename but stay in the sidebar.
		m.renaming = false
		m.renameBuf = ""
	}
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
