package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hjfitz/cmux/internal/client"
	"github.com/hjfitz/cmux/internal/daemon"
	"github.com/hjfitz/cmux/internal/proto"
)

// startTickerDaemon hosts a fake claude that produces output on its own,
// so unfocused instances keep generating damage.
func startTickerDaemon(t *testing.T) (runtimeDir string) {
	t.Helper()
	runtimeDir = t.TempDir()
	script := filepath.Join(t.TempDir(), "ticker.sh")
	const body = "#!/bin/sh\nn=0\nwhile :; do n=$((n+1)); echo \"tick $n\"; sleep 0.2; done\n"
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

func readPreview(t *testing.T, c *client.Conn) (proto.Snapshot, []proto.RowData) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	defer func() { _ = c.SetReadDeadline(time.Time{}) }()
	for {
		typ, payload, err := c.ReadFrame()
		if err != nil {
			t.Fatalf("waiting for preview: %v", err)
		}
		if typ != proto.TPreview {
			continue
		}
		header, rows, err := proto.DecodePreview(payload)
		if err != nil {
			t.Fatal(err)
		}
		var snap proto.Snapshot
		if err := json.Unmarshal(header, &snap); err != nil {
			t.Fatal(err)
		}
		return snap, rows
	}
}

func gridText(rows []proto.RowData) string {
	var b strings.Builder
	for _, r := range rows {
		b.Write(r.Data)
		b.WriteByte('\n')
	}
	return b.String()
}

func TestPreviewCarriesAnotherInstancesGrid(t *testing.T) {
	dir, _ := startTestDaemon(t)
	c := dial(t, dir)
	a := newInstance(t, c, t.TempDir())
	b := newInstance(t, c, t.TempDir())

	// Put a marker on B's screen, then focus A.
	if err := c.WriteJSON(proto.TAttach, proto.Attach{Focus: b.ID, Cols: 80, Rows: 24}); err != nil {
		t.Fatal(err)
	}
	if err := c.WriteRaw(proto.TInput, []byte("marker\r")); err != nil {
		t.Fatal(err)
	}
	readOutputUntil(t, c, "echo:marker")
	if err := c.WriteJSON(proto.TFocus, proto.Focus{Target: a.ID}); err != nil {
		t.Fatal(err)
	}

	if err := c.WriteJSON(proto.TPreviewReq, proto.PreviewReq{Target: b.ID}); err != nil {
		t.Fatal(err)
	}
	snap, rows := readPreview(t, c)
	if snap.ID != b.ID {
		t.Fatalf("preview id = %s, want %s", snap.ID, b.ID)
	}
	if !strings.Contains(gridText(rows), "echo:marker") {
		t.Fatalf("preview grid missing B's content:\n%s", gridText(rows))
	}
}

func TestPreviewStaysLiveWhileHovered(t *testing.T) {
	dir := startTickerDaemon(t)
	c, err := client.Dial(dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)

	a := newInstance(t, c, t.TempDir())
	b := newInstance(t, c, t.TempDir())
	if err := c.WriteJSON(proto.TAttach, proto.Attach{Focus: b.ID, Mode: proto.AttachRender, Cols: 80, Rows: 24}); err != nil {
		t.Fatal(err)
	}
	if err := c.WriteJSON(proto.TPreviewReq, proto.PreviewReq{Target: a.ID}); err != nil {
		t.Fatal(err)
	}

	// A keeps ticking while hovered, so a second, newer frame must follow.
	_, first := readPreview(t, c)
	_, second := readPreview(t, c)
	if gridText(first) == gridText(second) {
		t.Fatal("second preview frame should reflect new output")
	}
}
