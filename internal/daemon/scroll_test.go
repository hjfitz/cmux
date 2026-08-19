package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hjfitz/cmux/internal/client"
	"github.com/hjfitz/cmux/internal/daemon"
	"github.com/hjfitz/cmux/internal/proto"
)

// startScrollDaemon hosts a fake claude that immediately prints 200 lines,
// so the pane accumulates scrollback right after spawn.
func startScrollDaemon(t *testing.T) (runtimeDir string) {
	t.Helper()
	runtimeDir = t.TempDir()
	script := filepath.Join(t.TempDir(), "lines.sh")
	const body = "#!/bin/sh\ni=1\nwhile [ $i -le 200 ]; do echo \"line $i\"; i=$((i+1)); done\nsleep 60\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := daemon.New(daemon.Options{
		RuntimeDir: runtimeDir, Version: "test", ClaudeBin: script, SessionsDir: t.TempDir(), DisableUsage: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.Serve() }()
	t.Cleanup(s.Shutdown)
	return runtimeDir
}

// tryReadTile scans frames for up to d looking for a tile matching pred;
// a read timeout just reports "not yet".
func tryReadTile(t *testing.T, c *client.Conn, d time.Duration, pred func(proto.TileHdr) bool) (proto.TileHdr, bool) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(d))
	defer func() { _ = c.SetReadDeadline(time.Time{}) }()
	for {
		typ, payload, err := c.ReadFrame()
		if err != nil {
			return proto.TileHdr{}, false
		}
		if typ != proto.TTile {
			continue
		}
		header, _, err := proto.DecodePreview(payload)
		if err != nil {
			t.Fatal(err)
		}
		var hdr proto.TileHdr
		if err := json.Unmarshal(header, &hdr); err != nil {
			t.Fatal(err)
		}
		if pred(hdr) {
			return hdr, true
		}
	}
}

// scrollToTop keeps sending "top" until scrollback exists and a scrolled
// full tile comes back (the pane's output needs a moment to pump through).
func scrollToTop(t *testing.T, c *client.Conn) proto.TileHdr {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if err := c.WriteJSON(proto.TScrollOp, proto.ScrollOp{Op: "top"}); err != nil {
			t.Fatal(err)
		}
		if hdr, ok := tryReadTile(t, c, 500*time.Millisecond, func(h proto.TileHdr) bool {
			return h.Scroll > 0
		}); ok {
			return hdr
		}
	}
	t.Fatal("never received a scrolled tile")
	return proto.TileHdr{}
}

func TestScrollTopShipsAFullScrolledTile(t *testing.T) {
	dir := startScrollDaemon(t)
	c := dial(t, dir)
	resp := newInstance(t, c, t.TempDir())
	attachRender(t, c, resp.ID)

	hdr := scrollToTop(t, c)
	if !hdr.Full || hdr.Scroll != hdr.ScrollLen {
		t.Fatalf("hdr = %+v, want a full tile pinned at the top of scrollback", hdr)
	}
}

func TestScrollResetReturnsToLive(t *testing.T) {
	dir := startScrollDaemon(t)
	c := dial(t, dir)
	resp := newInstance(t, c, t.TempDir())
	attachRender(t, c, resp.ID)
	scrollToTop(t, c)

	if err := c.WriteJSON(proto.TScrollOp, proto.ScrollOp{Op: "reset"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := tryReadTile(t, c, 5*time.Second, func(h proto.TileHdr) bool {
		return h.Full && h.Scroll == 0
	}); !ok {
		t.Fatal("reset should ship a full live tile")
	}
}
