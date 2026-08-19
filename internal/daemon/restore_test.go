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

// renameStreaming renames on an attached conn, skipping interleaved frames.
func renameStreaming(t *testing.T, c *client.Conn, target, newName string) {
	t.Helper()
	if err := c.WriteJSON(proto.TRenameReq, proto.RenameReq{Target: target, NewName: newName}); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	defer func() { _ = c.SetReadDeadline(time.Time{}) }()
	for {
		typ, payload, err := c.ReadFrame()
		if err != nil {
			t.Fatalf("waiting for rename_resp: %v", err)
		}
		if typ != proto.TRenameResp {
			continue
		}
		var resp proto.RenameResp
		if err := json.Unmarshal(payload, &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Error != "" {
			t.Fatalf("rename: %s", resp.Error)
		}
		return
	}
}

// argsEchoScript stands in for claude and prints its argv on boot, so a
// restored pane's grid proves which --resume it was given.
func argsEchoScript(t *testing.T) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "fake.sh")
	const body = "#!/bin/sh\necho \"ARGS:$@\"\nwhile IFS= read -r l; do echo \"echo:$l\"; done\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

func startDaemonWithState(t *testing.T, runtimeDir, sessions, stateFile, script string) *daemon.Server {
	t.Helper()
	s, err := daemon.New(daemon.Options{
		RuntimeDir: runtimeDir, Version: "test", ClaudeBin: script,
		SessionsDir: sessions, StateFile: stateFile, DisableUsage: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.Serve() }()
	return s
}

func waitForFile(t *testing.T, path string, wants ...string) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path)
		if err == nil {
			ok := true
			for _, w := range wants {
				if !strings.Contains(string(raw), w) {
					ok = false
					break
				}
			}
			if ok {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	raw, _ := os.ReadFile(path)
	t.Fatalf("state file never contained %v:\n%s", wants, raw)
}

func TestRestoreRebuildsWindowsAndResumesSessions(t *testing.T) {
	runtimeDir := t.TempDir()
	sessions := t.TempDir()
	stateFile := filepath.Join(t.TempDir(), "state.json")
	script := argsEchoScript(t)

	// Life before the restart: one window, split in two, renamed.
	s1 := startDaemonWithState(t, runtimeDir, sessions, stateFile, script)
	c1 := dial(t, runtimeDir)
	created := newInstance(t, c1, t.TempDir())
	attachRender(t, c1, created.ID)
	splitOp(t, c1, "h")
	readLayoutUntil(t, c1, func(l proto.Layout) bool { return len(l.Tiles) == 2 })
	list := listStreaming(t, c1)
	renameStreaming(t, c1, list.Windows[0].ID, "workbench")
	for i, inst := range list.Instances {
		writeSessionRecord(t, sessions, inst.Pid, "busy", "")
		rewriteSessionID(t, sessions, inst.Pid, i+1)
	}
	waitForFile(t, stateFile, "workbench", "sess-1", "sess-2")
	c1.Close()
	s1.Shutdown()

	// A fresh daemon on the same state: restore everything.
	s2 := startDaemonWithState(t, runtimeDir, sessions, stateFile, script)
	t.Cleanup(s2.Shutdown)
	c2 := dial(t, runtimeDir)
	var resp proto.RestoreResp
	if err := c2.Request(proto.TRestoreReq, struct{}{}, proto.TRestoreResp, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Error != "" || resp.Restored != 1 {
		t.Fatalf("restore = %+v, want 1 window", resp)
	}

	wins := listWindows(t, c2)
	if len(wins) != 1 || wins[0].Name != "workbench" || len(wins[0].Panes) != 2 {
		t.Fatalf("restored windows = %+v", wins)
	}

	// The split layout came back, and each pane booted with its --resume.
	attachRender(t, c2, "")
	readLayoutUntil(t, c2, func(l proto.Layout) bool { return len(l.Tiles) == 2 })
	seen := map[string]bool{}
	_ = c2.SetReadDeadline(time.Now().Add(8 * time.Second))
	for !seen["sess-1"] || !seen["sess-2"] {
		typ, payload, err := c2.ReadFrame()
		if err != nil {
			t.Fatalf("waiting for resume args in grids (seen %v): %v", seen, err)
		}
		if typ != proto.TTile {
			continue
		}
		text := string(payload)
		if strings.Contains(text, "--resume sess-1") {
			seen["sess-1"] = true
		}
		if strings.Contains(text, "--resume sess-2") {
			seen["sess-2"] = true
		}
	}
}

// rewriteSessionID stamps a distinct session id into a fake registry record.
func rewriteSessionID(t *testing.T, sessionsDir string, pid, n int) {
	t.Helper()
	path := filepath.Join(sessionsDir, itoa(pid)+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out := strings.Replace(string(raw), `"sessionId":"sess-`+itoa(pid)+`"`, `"sessionId":"sess-`+itoa(n)+`"`, 1)
	if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := ""
	for n > 0 {
		digits = string(rune('0'+n%10)) + digits
		n /= 10
	}
	return digits
}

func TestRestoreRefusedWhenWindowsExist(t *testing.T) {
	runtimeDir := t.TempDir()
	stateFile := filepath.Join(t.TempDir(), "state.json")
	script := argsEchoScript(t)

	s1 := startDaemonWithState(t, runtimeDir, t.TempDir(), stateFile, script)
	c1 := dial(t, runtimeDir)
	newInstance(t, c1, t.TempDir())
	waitForFile(t, stateFile, "windows")
	c1.Close()
	s1.Shutdown()

	s2 := startDaemonWithState(t, runtimeDir, t.TempDir(), stateFile, script)
	t.Cleanup(s2.Shutdown)
	c2 := dial(t, runtimeDir)
	newInstance(t, c2, t.TempDir()) // daemon is no longer empty

	var resp proto.RestoreResp
	if err := c2.Request(proto.TRestoreReq, struct{}{}, proto.TRestoreResp, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Error == "" {
		t.Fatal("restore into a non-empty daemon must refuse")
	}
}

func TestRestoreWithNoSnapshotSaysSo(t *testing.T) {
	runtimeDir := t.TempDir()
	script := argsEchoScript(t)
	s := startDaemonWithState(t, runtimeDir, t.TempDir(), filepath.Join(t.TempDir(), "state.json"), script)
	t.Cleanup(s.Shutdown)
	c := dial(t, runtimeDir)
	var resp proto.RestoreResp
	if err := c.Request(proto.TRestoreReq, struct{}{}, proto.TRestoreResp, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Error == "" {
		t.Fatal("restore with no snapshot must report nothing to restore")
	}
}
