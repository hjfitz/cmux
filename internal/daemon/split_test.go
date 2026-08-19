package daemon_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/hjfitz/cmux/internal/client"
	"github.com/hjfitz/cmux/internal/proto"
)

func attachRender(t *testing.T, c *client.Conn, focus string) {
	t.Helper()
	if err := c.WriteJSON(proto.TAttach, proto.Attach{
		Focus: focus, Mode: proto.AttachRender, Cols: 121, Rows: 40,
	}); err != nil {
		t.Fatal(err)
	}
}

// readLayoutUntil scans frames until a layout satisfying pred arrives.
func readLayoutUntil(t *testing.T, c *client.Conn, pred func(proto.Layout) bool) proto.Layout {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	defer func() { _ = c.SetReadDeadline(time.Time{}) }()
	for {
		typ, payload, err := c.ReadFrame()
		if err != nil {
			t.Fatalf("waiting for layout: %v", err)
		}
		if typ != proto.TLayout {
			continue
		}
		var l proto.Layout
		if err := json.Unmarshal(payload, &l); err != nil {
			t.Fatal(err)
		}
		if pred(l) {
			return l
		}
	}
}

// listStreaming requests the list on an attached (streaming) conn, skipping
// interleaved tile/layout/state frames until the response arrives.
func listStreaming(t *testing.T, c *client.Conn) proto.ListResp {
	t.Helper()
	if err := c.WriteJSON(proto.TListReq, struct{}{}); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	defer func() { _ = c.SetReadDeadline(time.Time{}) }()
	for {
		typ, payload, err := c.ReadFrame()
		if err != nil {
			t.Fatalf("waiting for list_resp: %v", err)
		}
		if typ != proto.TListResp {
			continue
		}
		var list proto.ListResp
		if err := json.Unmarshal(payload, &list); err != nil {
			t.Fatal(err)
		}
		return list
	}
}

func splitOp(t *testing.T, c *client.Conn, dir string) {
	t.Helper()
	if err := c.WriteJSON(proto.TLayoutOp, proto.LayoutOp{Op: "split", Dir: dir}); err != nil {
		t.Fatal(err)
	}
}

func TestSplitTilesTheWindow(t *testing.T) {
	dir, _ := startTestDaemon(t)
	c := dial(t, dir)
	resp := newInstance(t, c, t.TempDir())
	attachRender(t, c, resp.ID)
	splitOp(t, c, "h")

	l := readLayoutUntil(t, c, func(l proto.Layout) bool { return len(l.Tiles) == 2 })
	if len(l.Dividers) != 1 || !l.Dividers[0].Vertical {
		t.Fatalf("layout = %+v, want one vertical divider", l)
	}
	if l.Tiles[0].Cols+l.Tiles[1].Cols+1 != 121 {
		t.Fatalf("tiles don't partition the width: %+v", l.Tiles)
	}
}

func TestSplitJoinsTheSameWindow(t *testing.T) {
	dir, _ := startTestDaemon(t)
	c := dial(t, dir)
	resp := newInstance(t, c, t.TempDir())
	attachRender(t, c, resp.ID)
	splitOp(t, c, "v")
	readLayoutUntil(t, c, func(l proto.Layout) bool { return len(l.Tiles) == 2 })

	list := listStreaming(t, c)
	if len(list.Windows) != 1 || len(list.Windows[0].Panes) != 2 {
		t.Fatalf("windows = %+v, want one window with two panes", list.Windows)
	}
}

func TestSplitFocusesTheNewPane(t *testing.T) {
	dir, _ := startTestDaemon(t)
	c := dial(t, dir)
	resp := newInstance(t, c, t.TempDir())
	attachRender(t, c, resp.ID)
	splitOp(t, c, "h")

	l := readLayoutUntil(t, c, func(l proto.Layout) bool { return len(l.Tiles) == 2 })
	for _, tile := range l.Tiles {
		if tile.Focused && tile.Pane == resp.ID {
			t.Fatalf("focus should move to the new pane, layout %+v", l)
		}
	}
}

func TestFocusDirReturnsToOriginalPane(t *testing.T) {
	dir, _ := startTestDaemon(t)
	c := dial(t, dir)
	resp := newInstance(t, c, t.TempDir())
	attachRender(t, c, resp.ID)
	splitOp(t, c, "h")
	readLayoutUntil(t, c, func(l proto.Layout) bool { return len(l.Tiles) == 2 })

	if err := c.WriteJSON(proto.TLayoutOp, proto.LayoutOp{Op: "focus_dir", Dir: "left"}); err != nil {
		t.Fatal(err)
	}
	readLayoutUntil(t, c, func(l proto.Layout) bool {
		for _, tile := range l.Tiles {
			if tile.Focused && tile.Pane == resp.ID {
				return true
			}
		}
		return false
	})
}

func TestResizeOpMovesTheDivider(t *testing.T) {
	dir, _ := startTestDaemon(t)
	c := dial(t, dir)
	resp := newInstance(t, c, t.TempDir())
	attachRender(t, c, resp.ID)
	splitOp(t, c, "h")
	first := readLayoutUntil(t, c, func(l proto.Layout) bool { return len(l.Tiles) == 2 })

	// The new (right) pane is focused; growing it leftward moves the divider.
	if err := c.WriteJSON(proto.TLayoutOp, proto.LayoutOp{Op: "resize", Dir: "left", Amount: 10}); err != nil {
		t.Fatal(err)
	}
	readLayoutUntil(t, c, func(l proto.Layout) bool {
		return len(l.Tiles) == 2 && l.Tiles[1].Cols == first.Tiles[1].Cols+10
	})
}

func TestZoomCollapsesToOneFullTile(t *testing.T) {
	dir, _ := startTestDaemon(t)
	c := dial(t, dir)
	resp := newInstance(t, c, t.TempDir())
	attachRender(t, c, resp.ID)
	splitOp(t, c, "h")
	readLayoutUntil(t, c, func(l proto.Layout) bool { return len(l.Tiles) == 2 })

	if err := c.WriteJSON(proto.TLayoutOp, proto.LayoutOp{Op: "zoom"}); err != nil {
		t.Fatal(err)
	}
	l := readLayoutUntil(t, c, func(l proto.Layout) bool { return l.Zoomed })
	if len(l.Tiles) != 1 || l.Tiles[0].Cols != 121 || l.Tiles[0].Rows != 40 {
		t.Fatalf("zoomed layout = %+v, want one full-area tile", l)
	}
}

func TestSplitPaneExitCollapsesAndReaps(t *testing.T) {
	dir, _ := startTestDaemon(t)
	c := dial(t, dir)
	resp := newInstance(t, c, t.TempDir())
	attachRender(t, c, resp.ID)
	splitOp(t, c, "h")
	readLayoutUntil(t, c, func(l proto.Layout) bool { return len(l.Tiles) == 2 })

	// EOF the focused (new) pane's shell: its tile must collapse away.
	if err := c.WriteRaw(proto.TInput, []byte{0x04}); err != nil {
		t.Fatal(err)
	}
	readLayoutUntil(t, c, func(l proto.Layout) bool {
		return len(l.Tiles) == 1 && l.Tiles[0].Pane == resp.ID
	})

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		list := listStreaming(t, c)
		if len(list.Windows) == 1 && len(list.Windows[0].Panes) == 1 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("collapsed pane never left the window")
}

func TestKillWindowKillsEveryPane(t *testing.T) {
	dir, _ := startTestDaemon(t)
	c := dial(t, dir)
	resp := newInstance(t, c, t.TempDir())
	attachRender(t, c, resp.ID)
	splitOp(t, c, "h")
	readLayoutUntil(t, c, func(l proto.Layout) bool { return len(l.Tiles) == 2 })

	wins := listStreaming(t, c).Windows
	if err := c.WriteJSON(proto.TKillReq, proto.KillReq{Target: wins[0].ID}); err != nil {
		t.Fatal(err)
	}
	// A second control conn keeps polling clean of streaming frames.
	c2 := dial(t, dir)
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		var list proto.ListResp
		if err := c2.Request(proto.TListReq, struct{}{}, proto.TListResp, &list); err != nil {
			t.Fatal(err)
		}
		if len(list.Instances) == 0 && len(list.Windows) == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("window kill left survivors")
}

func TestShellPaneShowsShellStatus(t *testing.T) {
	dir, _ := startTestDaemon(t)
	c := dial(t, dir)
	var resp proto.NewResp
	if err := c.Request(proto.TNewReq, proto.NewReq{Cwd: t.TempDir(), Shell: true}, proto.TNewResp, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Error != "" {
		t.Fatalf("new shell window: %s", resp.Error)
	}
	var list proto.ListResp
	if err := c.Request(proto.TListReq, struct{}{}, proto.TListResp, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Instances) != 1 || list.Instances[0].ClaudeStatus != "shell" {
		t.Fatalf("instances = %+v, want one shell pane", list.Instances)
	}
}
