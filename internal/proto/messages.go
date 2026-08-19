package proto

import "time"

type Hello struct {
	Proto   int    `json:"proto"`
	Version string `json:"cmux"`
}

type NewReq struct {
	Name  string   `json:"name,omitempty"`
	Cwd   string   `json:"cwd,omitempty"`
	Args  []string `json:"args,omitempty"`
	Shell bool     `json:"shell,omitempty"` // host $SHELL instead of claude
}

type NewResp struct {
	ID    string `json:"id,omitempty"`
	Name  string `json:"name,omitempty"`
	Error string `json:"error,omitempty"`
}

// InstanceInfo is the per-instance row shared by list_resp and state frames.
// Status is cmux's own lifecycle truth (running/exited/crashed); the
// Claude-specific fields are enrichment and may be absent.
type InstanceInfo struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Title        string    `json:"title,omitempty"` // ai-derived display title
	WindowID     string    `json:"windowId,omitempty"`
	Cwd          string    `json:"cwd"`
	Pid          int       `json:"pid,omitempty"`
	Status       string    `json:"status"`
	ClaudeStatus string    `json:"claudeStatus,omitempty"`
	WaitingFor   string    `json:"waitingFor,omitempty"`
	WaitingSince time.Time `json:"waitingSince,omitzero"`
	SessionID    string    `json:"sessionId,omitempty"`
	StartedAt    time.Time `json:"startedAt"`
	ExitCode     *int      `json:"exitCode,omitempty"`
	Attached     bool      `json:"attached"`
	Focused      bool      `json:"focused"`
	CPUPercent   float64   `json:"cpuPercent,omitempty"`
	RSSBytes     int64     `json:"rssBytes,omitempty"`
	OutTokens    int64     `json:"outTokens,omitempty"`
	CtxTokens    int64     `json:"ctxTokens,omitempty"`
	Model        string    `json:"model,omitempty"`
}

// UsageInfo carries the account's rate-limit meters (Claude Code's /usage
// numbers). Absent when the daemon has no credentials or the endpoint is
// unreachable.
type UsageInfo struct {
	FiveHourPct   float64   `json:"fiveHourPct"`
	FiveHourReset time.Time `json:"fiveHourReset,omitempty"`
	SevenDayPct   float64   `json:"sevenDayPct"`
	SevenDayReset time.Time `json:"sevenDayReset,omitempty"`
	FetchedAt     time.Time `json:"fetchedAt"`
}

// WindowInfo is one window (a split arrangement of panes) in the list.
type WindowInfo struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Title   string   `json:"title,omitempty"` // focused pane's claude title
	Panes   []string `json:"panes"`           // pane instance ids
	Focused bool     `json:"focused"`
}

type ListResp struct {
	Instances []InstanceInfo `json:"instances"`
	Windows   []WindowInfo   `json:"windows,omitempty"`
	Usage     *UsageInfo     `json:"usage,omitempty"`
}

// LayoutOp is a client request to mutate the focused window's split tree.
type LayoutOp struct {
	Op     string `json:"op"`               // split | focus_dir | resize | zoom
	Dir    string `json:"dir,omitempty"`    // split: h|v; focus_dir/resize: left|right|up|down
	Amount int    `json:"amount,omitempty"` // resize step in cells
}

type LayoutTile struct {
	Pane    string `json:"pane"`
	X       int    `json:"x"`
	Y       int    `json:"y"`
	Cols    int    `json:"cols"`
	Rows    int    `json:"rows"`
	Focused bool   `json:"focused"`
}

type LayoutDivider struct {
	X        int  `json:"x"`
	Y        int  `json:"y"`
	Len      int  `json:"len"`
	Vertical bool `json:"vertical"`
}

// Layout describes the focused window's on-screen arrangement; the daemon
// owns all geometry so PTY sizes and the client compositor always agree.
type Layout struct {
	WindowID string          `json:"windowId"`
	Tiles    []LayoutTile    `json:"tiles"`
	Dividers []LayoutDivider `json:"dividers,omitempty"`
	Zoomed   bool            `json:"zoomed,omitempty"`
}

// TileHdr heads a tile frame: rows for one pane's grid. Full means the
// client must reset the pane's grid to Rows tall before applying. Scroll is
// how many lines up into scrollback the view sits (0 = live), ScrollLen the
// scrollback depth the offset was clamped against.
type TileHdr struct {
	ID        string `json:"id"`
	Cols      int    `json:"cols"`
	Rows      int    `json:"rows"`
	Full      bool   `json:"full,omitempty"`
	Scroll    int    `json:"scroll,omitempty"`
	ScrollLen int    `json:"scrollLen,omitempty"`
}

// ScrollOp moves the focused pane's scrollback view: up/down by Amount
// lines, top/bottom jump, reset returns to live (identical to bottom; sent
// on leaving scroll mode).
type ScrollOp struct {
	Op     string `json:"op"` // up | down | top | bottom | reset
	Amount int    `json:"amount,omitempty"`
}

type KillReq struct {
	Target string `json:"target"` // instance id or name
}

type KillResp struct {
	Error string `json:"error,omitempty"`
}

type RenameReq struct {
	Target  string `json:"target"` // instance id, name, or title
	NewName string `json:"newName"`
}

type RenameResp struct {
	Name  string `json:"name,omitempty"` // final name after dedup
	Error string `json:"error,omitempty"`
}

// Attach modes: "raw" streams PTY bytes verbatim (passthru frames, full
// terminal); "render" streams emulator-rendered rows for compositing next to
// the sidebar. Empty means raw.
const (
	AttachRaw    = "raw"
	AttachRender = "render"
)

type Attach struct {
	Focus       string `json:"focus,omitempty"` // instance id or name; empty = daemon picks
	Mode        string `json:"mode,omitempty"`
	Cols        int    `json:"cols"`
	Rows        int    `json:"rows"`
	SidebarCols int    `json:"sidebarCols,omitempty"`
}

type CursorInfo struct {
	X       int  `json:"x"`
	Y       int  `json:"y"`
	Visible bool `json:"visible"`
}

// Snapshot announces a full repaint of the focused pane: it is followed by
// one row frame per row. It doubles as the preview frame's header.
type Snapshot struct {
	ID     string     `json:"id"`
	Cols   int        `json:"cols"`
	Rows   int        `json:"rows"`
	Cursor CursorInfo `json:"cursor"`
}

// PreviewReq asks for hover-preview frames of an instance while browsing the
// session list. An empty target stops previewing. The previewed instance is
// never resized or refocused — its grid renders at its existing size.
type PreviewReq struct {
	Target string `json:"target,omitempty"`
}

type Focus struct {
	Target string `json:"target"`
}

type Resize struct {
	Cols        int `json:"cols"`
	Rows        int `json:"rows"`
	SidebarCols int `json:"sidebarCols,omitempty"`
}

type Bye struct {
	Reason string `json:"reason,omitempty"`
}

type ErrorMsg struct {
	Code string `json:"code,omitempty"`
	Msg  string `json:"msg"`
}

// RestoreResp reports a `cmux restore`: how many windows were rebuilt from
// the previous daemon's snapshot.
type RestoreResp struct {
	Restored int    `json:"restored"`
	Error    string `json:"error,omitempty"`
}
