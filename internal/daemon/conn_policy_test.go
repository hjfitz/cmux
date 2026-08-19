package daemon

import (
	"io"
	"log"
	"net"
	"os"
	"testing"
	"time"

	"github.com/hjfitz/cmux/internal/client"
	"github.com/hjfitz/cmux/internal/proto"
)

// newStuffedConn builds a conn with a tiny outbox and no writer draining it,
// so overflow behaviour can be exercised directly.
func newStuffedConn(t *testing.T) *conn {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	c := &conn{
		s:    &Server{logger: log.New(io.Discard, "", 0)},
		nc:   a,
		out:  make(chan outFrame, 2),
		done: make(chan struct{}),
	}
	c.send(proto.TRows, []byte("1"))
	c.send(proto.TRows, []byte("2"))
	return c
}

func isClosed(c *conn) bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func TestOverflowingRowsFrameIsDroppedNotFatal(t *testing.T) {
	c := newStuffedConn(t)
	if ok := c.send(proto.TRows, []byte("3")); ok {
		t.Fatal("send should report the frame dropped")
	}
	if isClosed(c) {
		t.Fatal("a dropped refreshable frame must not cost the connection")
	}
	if !c.needsResync.Load() {
		t.Fatal("dropping a refreshable frame must mark the conn for resync")
	}
}

func TestOverflowingStateFrameIsDroppedNotFatal(t *testing.T) {
	c := newStuffedConn(t)
	c.sendJSON(proto.TState, proto.ListResp{})
	if isClosed(c) || !c.needsResync.Load() {
		t.Fatalf("state overflow: closed=%v resync=%v, want open+resync", isClosed(c), c.needsResync.Load())
	}
}

func TestOverflowingResponseFrameDropsClient(t *testing.T) {
	c := newStuffedConn(t)
	c.sendJSON(proto.TKillResp, proto.KillResp{})
	if !isClosed(c) {
		t.Fatal("a client that cannot accept control responses is gone and must be dropped")
	}
}

// TestResyncAfterDroppedFrames drives the real daemon path: mark the
// attached conn as needing resync and expect the broadcaster to deliver a
// fresh snapshot once the outbox is empty.
func TestResyncAfterDroppedFrames(t *testing.T) {
	runtimeDir, sessionsDir := startWhiteboxDaemon(t)
	_ = sessionsDir

	cl, err := client.Dial(runtimeDir, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cl.Close)
	var resp proto.NewResp
	if err := cl.Request(proto.TNewReq, proto.NewReq{Cwd: t.TempDir()}, proto.TNewResp, &resp); err != nil {
		t.Fatal(err)
	}
	if err := cl.WriteJSON(proto.TAttach, proto.Attach{Focus: resp.ID, Mode: proto.AttachRender, Cols: 80, Rows: 24}); err != nil {
		t.Fatal(err)
	}
	// Consume the attach-time snapshot burst first.
	readUntilSnapshot(t, cl)

	whiteboxServer.mu.Lock()
	att := whiteboxServer.attached
	whiteboxServer.mu.Unlock()
	if att == nil {
		t.Fatal("no attached conn")
		return
	}
	att.needsResync.Store(true)

	readUntilSnapshot(t, cl) // the healing snapshot
}

func readUntilSnapshot(t *testing.T, cl *client.Conn) {
	t.Helper()
	_ = cl.SetReadDeadline(time.Now().Add(5 * time.Second))
	defer func() { _ = cl.SetReadDeadline(time.Time{}) }()
	for {
		typ, _, err := cl.ReadFrame()
		if err != nil {
			t.Fatalf("waiting for layout: %v", err)
		}
		if typ == proto.TLayout {
			return
		}
	}
}

// whiteboxServer lets in-package tests reach daemon internals.
var whiteboxServer *Server

func startWhiteboxDaemon(t *testing.T) (runtimeDir, sessionsDir string) {
	t.Helper()
	runtimeDir = t.TempDir()
	sessionsDir = t.TempDir()
	script := t.TempDir() + "/fake.sh"
	if err := writeFile(script, "#!/bin/sh\necho ready\nwhile IFS= read -r l; do echo \"echo:$l\"; done\n"); err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{RuntimeDir: runtimeDir, Version: "test", ClaudeBin: script, SessionsDir: sessionsDir, DisableUsage: true})
	if err != nil {
		t.Fatal(err)
	}
	whiteboxServer = s
	go func() { _ = s.Serve() }()
	t.Cleanup(s.Shutdown)
	return runtimeDir, sessionsDir
}

func writeFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o755)
}
