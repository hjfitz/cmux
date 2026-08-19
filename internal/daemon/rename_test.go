package daemon_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hjfitz/cmux/internal/client"
	"github.com/hjfitz/cmux/internal/events"
	"github.com/hjfitz/cmux/internal/proto"
)

func rename(t *testing.T, c *client.Conn, target, newName string) proto.RenameResp {
	t.Helper()
	var resp proto.RenameResp
	if err := c.Request(proto.TRenameReq, proto.RenameReq{Target: target, NewName: newName}, proto.TRenameResp, &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func listOne(t *testing.T, c *client.Conn) proto.InstanceInfo {
	t.Helper()
	var list proto.ListResp
	if err := c.Request(proto.TListReq, struct{}{}, proto.TListResp, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Instances) != 1 {
		t.Fatalf("expected 1 instance, got %d", len(list.Instances))
	}
	return list.Instances[0]
}

func listWindows(t *testing.T, c *client.Conn) []proto.WindowInfo {
	t.Helper()
	var list proto.ListResp
	if err := c.Request(proto.TListReq, struct{}{}, proto.TListResp, &list); err != nil {
		t.Fatal(err)
	}
	return list.Windows
}

func TestRenameChangesWindowName(t *testing.T) {
	dir, _ := startTestDaemon(t)
	c := dial(t, dir)
	newInstance(t, c, t.TempDir())

	if resp := rename(t, c, listOne(t, c).Name, "checkout"); resp.Error != "" {
		t.Fatalf("rename: %s", resp.Error)
	}
	wins := listWindows(t, c)
	if len(wins) != 1 || wins[0].Name != "checkout" {
		t.Fatalf("windows = %+v, want one named checkout", wins)
	}
}

func TestRenameCollisionGetsSuffix(t *testing.T) {
	dir, _ := startTestDaemon(t)
	c := dial(t, dir)
	a := newInstance(t, c, t.TempDir())
	b := newInstance(t, c, t.TempDir())

	resp := rename(t, c, b.ID, a.Name)
	if resp.Error != "" || resp.Name != a.Name+"-2" {
		t.Fatalf("resp = %+v, want deduped %s-2", resp, a.Name)
	}
}

func TestRenamedWindowResolvesByNewName(t *testing.T) {
	dir, _ := startTestDaemon(t)
	c := dial(t, dir)
	resp := newInstance(t, c, t.TempDir())
	rename(t, c, resp.Name, "fresh")

	var kr proto.KillResp
	if err := c.Request(proto.TKillReq, proto.KillReq{Target: "fresh"}, proto.TKillResp, &kr); err != nil {
		t.Fatal(err)
	}
	if kr.Error != "" {
		t.Fatalf("killing by the new window name should work: %s", kr.Error)
	}
}

func TestRenameUnknownTargetErrors(t *testing.T) {
	dir, _ := startTestDaemon(t)
	c := dial(t, dir)
	if resp := rename(t, c, "nope", "x"); resp.Error == "" {
		t.Fatal("expected an error for an unknown target")
	}
}

func TestRenameEmitsRenamedEvent(t *testing.T) {
	dir, _ := startTestDaemon(t)
	c := dial(t, dir)
	created := newInstance(t, c, t.TempDir())

	nc, sc := dialEvents(t, dir)
	_ = nc.SetReadDeadline(time.Now().Add(8 * time.Second))
	_, _ = fmt.Fprintln(nc, `{"v":1,"op":"subscribe"}`)
	if !sc.Scan() {
		t.Fatal("no snapshot")
	}

	rename(t, c, created.ID, "renamed-via-wire")
	for sc.Scan() {
		var ev events.Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Event != events.EvRenamed {
			continue
		}
		var data events.RenamedData
		raw, _ := json.Marshal(ev.Data)
		_ = json.Unmarshal(raw, &data)
		if data.OldName != created.Name || data.NewName != "renamed-via-wire" {
			t.Fatalf("renamed data = %+v", data)
		}
		return
	}
	t.Fatal("never saw instance.renamed")
}

// --- claude-title enrichment rules -------------------------------------------

func writeNamedRecord(t *testing.T, sessionsDir string, pid int, name, nameSource string) {
	t.Helper()
	rec := map[string]any{
		"pid": pid, "sessionId": "s", "status": "busy",
		"name": name, "updatedAt": time.Now().UnixMilli(),
	}
	if nameSource != "" {
		rec["nameSource"] = nameSource
	}
	raw, _ := json.Marshal(rec)
	if err := os.WriteFile(filepath.Join(sessionsDir, fmt.Sprintf("%d.json", pid)), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func waitForTitle(t *testing.T, c *client.Conn, want string) {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	var last proto.InstanceInfo
	for time.Now().Before(deadline) {
		last = listOne(t, c)
		if last.Title == want {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("title = %q, want %q (instance %+v)", last.Title, want, last)
}

func TestClaudeTitleWithoutNameSourceIsUsed(t *testing.T) {
	dir, sessions := startTestDaemon(t)
	c := dial(t, dir)
	newInstance(t, c, t.TempDir())
	// Real ai-titled sessions carry no nameSource field at all.
	writeNamedRecord(t, sessions, listOne(t, c).Pid, "shiny-ai-title", "")
	waitForTitle(t, c, "shiny-ai-title")
}

func TestDerivedClaudeNameIsIgnored(t *testing.T) {
	dir, sessions := startTestDaemon(t)
	c := dial(t, dir)
	newInstance(t, c, t.TempDir())
	writeNamedRecord(t, sessions, listOne(t, c).Pid, "fuse-f5", "derived")

	time.Sleep(3200 * time.Millisecond) // two poll cycles
	if got := listOne(t, c).Title; got != "" {
		t.Fatalf("derived name leaked into title: %q", got)
	}
}

func TestExplicitRenameBlocksClaudeTitle(t *testing.T) {
	dir, sessions := startTestDaemon(t)
	c := dial(t, dir)
	created := newInstance(t, c, t.TempDir())
	rename(t, c, created.ID, "my-name")
	writeNamedRecord(t, sessions, listOne(t, c).Pid, "shiny-ai-title", "")

	time.Sleep(3200 * time.Millisecond)
	wins := listWindows(t, c)
	if len(wins) != 1 || wins[0].Title != "" || wins[0].Name != "my-name" {
		t.Fatalf("explicitly named window should hide the claude title, got %+v", wins)
	}
}
