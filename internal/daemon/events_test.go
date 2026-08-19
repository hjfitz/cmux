package daemon_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hjfitz/cmux/internal/events"
	"github.com/hjfitz/cmux/internal/paths"
	"github.com/hjfitz/cmux/internal/proto"
)

// writeSessionRecord fakes Claude Code's registry entry for a pid. No
// procStart, so the pid-reuse guard is bypassed (records without it are
// accepted on freshness alone).
func writeSessionRecord(t *testing.T, sessionsDir string, pid int, status, waitingFor string) {
	t.Helper()
	rec := fmt.Sprintf(`{"pid":%d,"sessionId":"sess-%d","status":%q,"waitingFor":%q,"updatedAt":%d}`,
		pid, pid, status, waitingFor, time.Now().UnixMilli())
	if err := os.WriteFile(filepath.Join(sessionsDir, fmt.Sprintf("%d.json", pid)), []byte(rec), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRegistryEnrichmentReachesList(t *testing.T) {
	dir, sessions := startTestDaemon(t)
	c := dial(t, dir)
	resp := newInstance(t, c, t.TempDir())

	var list proto.ListResp
	if err := c.Request(proto.TListReq, struct{}{}, proto.TListResp, &list); err != nil {
		t.Fatal(err)
	}
	writeSessionRecord(t, sessions, list.Instances[0].Pid, "waiting", "permission")

	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if err := c.Request(proto.TListReq, struct{}{}, proto.TListResp, &list); err != nil {
			t.Fatal(err)
		}
		i := list.Instances[0]
		if i.ID == resp.ID && i.ClaudeStatus == "waiting" && i.WaitingFor == "permission" {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("registry enrichment never reached list: %+v", list.Instances)
}

func dialEvents(t *testing.T, runtimeDir string) (net.Conn, *bufio.Scanner) {
	t.Helper()
	nc, err := net.DialTimeout("unix", paths.EventsSocketPath(runtimeDir), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = nc.Close() })
	sc := bufio.NewScanner(nc)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	return nc, sc
}

func TestEventsSocketStateReturnsInstances(t *testing.T) {
	dir, _ := startTestDaemon(t)
	c := dial(t, dir)
	newInstance(t, c, t.TempDir())

	nc, sc := dialEvents(t, dir)
	_, _ = fmt.Fprintln(nc, `{"v":1,"op":"state"}`)
	if !sc.Scan() {
		t.Fatal("no state response")
	}
	var resp struct {
		V    int                 `json:"v"`
		OK   bool                `json:"ok"`
		Data events.SnapshotData `json:"data"`
	}
	if err := json.Unmarshal(sc.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || len(resp.Data.Instances) != 1 || resp.Data.Instances[0].Status != events.StatusBusy {
		t.Fatalf("state = %s", sc.Text())
	}
}

func TestEventsSubscribeStreamsSnapshotThenTransitions(t *testing.T) {
	dir, sessions := startTestDaemon(t)
	c := dial(t, dir)
	newInstance(t, c, t.TempDir())

	var list proto.ListResp
	if err := c.Request(proto.TListReq, struct{}{}, proto.TListResp, &list); err != nil {
		t.Fatal(err)
	}

	nc, sc := dialEvents(t, dir)
	_ = nc.SetReadDeadline(time.Now().Add(8 * time.Second))
	_, _ = fmt.Fprintln(nc, `{"v":1,"op":"subscribe"}`)

	if !sc.Scan() {
		t.Fatal("no snapshot frame")
	}
	var first events.Event
	if err := json.Unmarshal(sc.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if first.Event != events.EvSnapshot {
		t.Fatalf("first frame = %s, want daemon.snapshot", first.Event)
	}

	writeSessionRecord(t, sessions, list.Instances[0].Pid, "waiting", "question")

	for sc.Scan() {
		var ev events.Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Event != events.EvStatusChanged {
			continue
		}
		var data events.StatusChangedData
		raw, _ := json.Marshal(ev.Data)
		_ = json.Unmarshal(raw, &data)
		if data.To != events.StatusWaitingInput || data.WaitingFor != "question" {
			t.Fatalf("transition = %+v", data)
		}
		if ev.Instance == nil || ev.Instance.Status != events.StatusWaitingInput {
			t.Fatalf("event instance = %+v", ev.Instance)
		}
		return
	}
	t.Fatal("never saw instance.status_changed")
}

func TestEventsSubscribeReportsExitAsCrashOrDone(t *testing.T) {
	dir, _ := startTestDaemon(t)
	c := dial(t, dir)
	resp := newInstance(t, c, t.TempDir())
	if err := c.WriteJSON(proto.TAttach, proto.Attach{Focus: resp.ID, Cols: 80, Rows: 24}); err != nil {
		t.Fatal(err)
	}

	nc, sc := dialEvents(t, dir)
	_ = nc.SetReadDeadline(time.Now().Add(8 * time.Second))
	_, _ = fmt.Fprintln(nc, `{"v":1,"op":"subscribe"}`)
	if !sc.Scan() {
		t.Fatal("no snapshot")
	}

	// EOF the fake claude: clean exit → "exited", not "crashed".
	if err := c.WriteRaw(proto.TInput, []byte{0x04}); err != nil {
		t.Fatal(err)
	}
	for sc.Scan() {
		var ev events.Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Event != events.EvExited {
			continue
		}
		var data events.ExitedData
		raw, _ := json.Marshal(ev.Data)
		_ = json.Unmarshal(raw, &data)
		if data.Crashed || data.Code != 0 {
			t.Fatalf("clean EOF exit reported as %+v", data)
		}
		return
	}
	t.Fatal("never saw instance.exited")
}

func TestWaitingSinceStampedOnWaitTransition(t *testing.T) {
	dir, sessions := startTestDaemon(t)
	c := dial(t, dir)
	newInstance(t, c, t.TempDir())

	var list proto.ListResp
	if err := c.Request(proto.TListReq, struct{}{}, proto.TListResp, &list); err != nil {
		t.Fatal(err)
	}
	if !list.Instances[0].WaitingSince.IsZero() {
		t.Fatalf("waitingSince should be zero before any wait: %+v", list.Instances[0])
	}
	writeSessionRecord(t, sessions, list.Instances[0].Pid, "waiting", "permission")

	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if err := c.Request(proto.TListReq, struct{}{}, proto.TListResp, &list); err != nil {
			t.Fatal(err)
		}
		if !list.Instances[0].WaitingSince.IsZero() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("waitingSince never stamped: %+v", list.Instances)
}

func TestWaitingSinceClearsWhenWaitEnds(t *testing.T) {
	dir, sessions := startTestDaemon(t)
	c := dial(t, dir)
	newInstance(t, c, t.TempDir())

	var list proto.ListResp
	if err := c.Request(proto.TListReq, struct{}{}, proto.TListResp, &list); err != nil {
		t.Fatal(err)
	}
	pid := list.Instances[0].Pid
	writeSessionRecord(t, sessions, pid, "waiting", "permission")
	waitFor := func(pred func(proto.InstanceInfo) bool, what string) {
		t.Helper()
		deadline := time.Now().Add(6 * time.Second)
		for time.Now().Before(deadline) {
			// Fresh struct per poll: omitzero-omitted fields would otherwise
			// keep a previous poll's value through unmarshal.
			var l proto.ListResp
			if err := c.Request(proto.TListReq, struct{}{}, proto.TListResp, &l); err != nil {
				t.Fatal(err)
			}
			if pred(l.Instances[0]) {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("%s never happened", what)
	}
	waitFor(func(i proto.InstanceInfo) bool { return !i.WaitingSince.IsZero() }, "waitingSince stamp")

	writeSessionRecord(t, sessions, pid, "busy", "")
	waitFor(func(i proto.InstanceInfo) bool { return i.WaitingSince.IsZero() }, "waitingSince clear")
}
