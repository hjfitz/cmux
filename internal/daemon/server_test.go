package daemon_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hjfitz/cmux/internal/client"
	"github.com/hjfitz/cmux/internal/daemon"
	"github.com/hjfitz/cmux/internal/proto"
)

// startTestDaemon boots an in-process daemon on a private runtime dir whose
// "claude" is a small echo shell script. sessionsDir is the fake Claude Code
// registry the test may write records into.
func startTestDaemon(t *testing.T) (runtimeDir, sessionsDir string) {
	t.Helper()
	runtimeDir = t.TempDir()
	sessionsDir = t.TempDir()

	script := filepath.Join(t.TempDir(), "fakeclaude.sh")
	const body = "#!/bin/sh\necho ready\nwhile IFS= read -r line; do echo \"echo:$line\"; done\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	s, err := daemon.New(daemon.Options{
		RuntimeDir: runtimeDir, Version: "test", ClaudeBin: script, SessionsDir: sessionsDir, DisableUsage: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.Serve() }()
	t.Cleanup(s.Shutdown)
	return runtimeDir, sessionsDir
}

func dial(t *testing.T, dir string) *client.Conn {
	t.Helper()
	c, err := client.Dial(dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func newInstance(t *testing.T, c *client.Conn, cwd string) proto.NewResp {
	t.Helper()
	var resp proto.NewResp
	if err := c.Request(proto.TNewReq, proto.NewReq{Cwd: cwd}, proto.TNewResp, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Error != "" {
		t.Fatalf("new: %s", resp.Error)
	}
	return resp
}

// readOutputUntil accumulates passthru payloads until want appears.
func readOutputUntil(t *testing.T, c *client.Conn, want string) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	defer func() { _ = c.SetReadDeadline(time.Time{}) }()
	var got bytes.Buffer
	for {
		typ, payload, err := c.ReadFrame()
		if err != nil {
			t.Fatalf("waiting for %q, got err %v; output so far: %q", want, err, got.String())
		}
		if typ == proto.TPassthru {
			got.Write(payload)
			if strings.Contains(got.String(), want) {
				return
			}
		}
	}
}

func TestAttachRoundTripsInputAndOutput(t *testing.T) {
	dir, _ := startTestDaemon(t)
	c := dial(t, dir)
	resp := newInstance(t, c, t.TempDir())

	if err := c.WriteJSON(proto.TAttach, proto.Attach{Focus: resp.ID, Cols: 80, Rows: 24}); err != nil {
		t.Fatal(err)
	}
	if err := c.WriteRaw(proto.TInput, []byte("hi\r")); err != nil {
		t.Fatal(err)
	}
	readOutputUntil(t, c, "echo:hi")
}

func TestReattachAfterDetachReachesSameInstance(t *testing.T) {
	dir, _ := startTestDaemon(t)

	c1 := dial(t, dir)
	resp := newInstance(t, c1, t.TempDir())
	if err := c1.WriteJSON(proto.TAttach, proto.Attach{Focus: resp.ID, Cols: 80, Rows: 24}); err != nil {
		t.Fatal(err)
	}
	if err := c1.WriteJSON(proto.TDetach, struct{}{}); err != nil {
		t.Fatal(err)
	}
	c1.Close()

	c2 := dial(t, dir)
	if err := c2.WriteJSON(proto.TAttach, proto.Attach{Focus: resp.ID, Cols: 80, Rows: 24}); err != nil {
		t.Fatal(err)
	}
	if err := c2.WriteRaw(proto.TInput, []byte("again\r")); err != nil {
		t.Fatal(err)
	}
	readOutputUntil(t, c2, "echo:again")
}

func TestSecondAttachEvictsFirstClient(t *testing.T) {
	dir, _ := startTestDaemon(t)

	c1 := dial(t, dir)
	resp := newInstance(t, c1, t.TempDir())
	if err := c1.WriteJSON(proto.TAttach, proto.Attach{Focus: resp.ID, Cols: 80, Rows: 24}); err != nil {
		t.Fatal(err)
	}

	c2 := dial(t, dir)
	if err := c2.WriteJSON(proto.TAttach, proto.Attach{Focus: resp.ID, Cols: 80, Rows: 24}); err != nil {
		t.Fatal(err)
	}

	_ = c1.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		typ, _, err := c1.ReadFrame()
		if err != nil {
			t.Fatalf("first client should receive bye before close, got err %v", err)
		}
		if typ == proto.TBye {
			return
		}
	}
}

func TestListShowsRunningInstance(t *testing.T) {
	dir, _ := startTestDaemon(t)
	c := dial(t, dir)
	resp := newInstance(t, c, t.TempDir())

	var list proto.ListResp
	if err := c.Request(proto.TListReq, struct{}{}, proto.TListResp, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Instances) != 1 || list.Instances[0].ID != resp.ID || list.Instances[0].Status != "running" {
		t.Fatalf("got %+v, want one running instance %s", list.Instances, resp.ID)
	}
}

func TestKillRemovesInstance(t *testing.T) {
	dir, _ := startTestDaemon(t)
	c := dial(t, dir)
	resp := newInstance(t, c, t.TempDir())

	var kr proto.KillResp
	if err := c.Request(proto.TKillReq, proto.KillReq{Target: resp.Name}, proto.TKillResp, &kr); err != nil {
		t.Fatal(err)
	}
	if kr.Error != "" {
		t.Fatalf("kill: %s", kr.Error)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var list proto.ListResp
		if err := c.Request(proto.TListReq, struct{}{}, proto.TListResp, &list); err != nil {
			t.Fatal(err)
		}
		if len(list.Instances) == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("killed instance never left the list")
}

func TestFocusedInstanceExitSendsBye(t *testing.T) {
	dir, _ := startTestDaemon(t)
	c := dial(t, dir)
	resp := newInstance(t, c, t.TempDir())
	if err := c.WriteJSON(proto.TAttach, proto.Attach{Focus: resp.ID, Cols: 80, Rows: 24}); err != nil {
		t.Fatal(err)
	}
	// EOF on stdin ends the fake claude's read loop.
	if err := c.WriteRaw(proto.TInput, []byte{0x04}); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		typ, payload, err := c.ReadFrame()
		if err != nil {
			t.Fatalf("expected bye after instance exit, got err %v", err)
		}
		if typ == proto.TBye {
			if !strings.Contains(string(payload), "exited") {
				t.Fatalf("bye reason should mention exit, got %s", payload)
			}
			return
		}
	}
}

func TestSecondDaemonOnSameRuntimeDirRefusesToStart(t *testing.T) {
	dir, _ := startTestDaemon(t)
	_, err := daemon.New(daemon.Options{RuntimeDir: dir, Version: "test", DisableUsage: true})
	if err != daemon.ErrAlreadyRunning {
		t.Fatalf("got %v, want ErrAlreadyRunning", err)
	}
}
