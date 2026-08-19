package registry

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeRecord(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newTestReader(dir string) *Reader {
	r := NewReader(dir)
	r.verify = func(int, string) bool { return true }
	return r
}

// A real record shape (redacted), including fields cmux does not consume.
const liveRecord = `{"pid":1234,"sessionId":"6db8c47e-de29-4bee-9a74-a85d6ce3d3f7",
"cwd":"/home/user/code","startedAt":%d,"procStart":"8888194","version":"2.1.234",
"peerProtocol":1,"kind":"interactive","entrypoint":"cli","tmux":"fuse:@2.%%12",
"messagingSocketPath":"/run/user/1000/cc-socks/1234.sock",
"name":"fuse-f5","nameSource":"derived","nameSince":1787043103457,
"status":"waiting","waitingFor":"permission","updatedAt":%d,"statusUpdatedAt":%d}`

func nowMs() int64 { return time.Now().UnixMilli() }

func TestLookupParsesLiveRecord(t *testing.T) {
	dir := t.TempDir()
	writeRecord(t, dir, "1234.json", sprintf(liveRecord, nowMs(), nowMs(), nowMs()))
	rec, ok := newTestReader(dir).Lookup(1234)
	if !ok {
		t.Fatal("expected a hit")
	}
	if rec.Status != "waiting" || rec.WaitingFor != "permission" || rec.SessionID == "" {
		t.Fatalf("rec = %+v", rec)
	}
}

func TestLookupToleratesUnknownFieldsAndStatuses(t *testing.T) {
	dir := t.TempDir()
	writeRecord(t, dir, "7.json",
		sprintf(`{"pid":7,"status":"some_future_status","futureField":{"x":1},"updatedAt":%d}`, nowMs()))
	rec, ok := newTestReader(dir).Lookup(7)
	if !ok || rec.Status != "some_future_status" {
		t.Fatalf("unknown fields/statuses must pass through, got ok=%v rec=%+v", ok, rec)
	}
}

func TestLookupMissesWhenFileAbsent(t *testing.T) {
	if _, ok := newTestReader(t.TempDir()).Lookup(999); ok {
		t.Fatal("expected a miss")
	}
}

func TestLookupMissesOnEmptyDir(t *testing.T) {
	if _, ok := newTestReader("").Lookup(1); ok {
		t.Fatal("disabled reader must always miss")
	}
}

func TestLookupMissesOnMalformedJSON(t *testing.T) {
	dir := t.TempDir()
	writeRecord(t, dir, "5.json", `{"pid":5,`)
	if _, ok := newTestReader(dir).Lookup(5); ok {
		t.Fatal("expected a miss")
	}
}

func TestLookupMissesOnStaleRecord(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-25 * time.Hour).UnixMilli()
	writeRecord(t, dir, "8.json", sprintf(`{"pid":8,"status":"busy","updatedAt":%d}`, old))
	if _, ok := newTestReader(dir).Lookup(8); ok {
		t.Fatal("expected a miss for a stale record")
	}
}

func TestLookupMissesOnPidMismatch(t *testing.T) {
	dir := t.TempDir()
	writeRecord(t, dir, "9.json", sprintf(`{"pid":10,"status":"busy","updatedAt":%d}`, nowMs()))
	if _, ok := newTestReader(dir).Lookup(9); ok {
		t.Fatal("expected a miss when the record's pid disagrees with the filename")
	}
}

func TestLookupMissesWhenProcStartDisagrees(t *testing.T) {
	dir := t.TempDir()
	writeRecord(t, dir, "11.json",
		sprintf(`{"pid":11,"status":"busy","procStart":"123","updatedAt":%d}`, nowMs()))
	r := NewReader(dir)
	r.verify = func(pid int, procStart string) bool { return false }
	if _, ok := r.Lookup(11); ok {
		t.Fatal("expected a miss for a reused pid")
	}
}

func TestProcStatStartTimeSurvivesHostileComm(t *testing.T) {
	// comm can contain spaces and parens: ((a b) c).
	stat := "42 ((a b) c) S 1 42 42 0 -1 4194560 100 0 0 0 1 1 0 0 20 0 1 0 987654 1000 1 18446744073709551615"
	got, ok := procStatStartTime(stat)
	if !ok || got != "987654" {
		t.Fatalf("got (%q, %v), want (987654, true)", got, ok)
	}
}

func sprintf(format string, args ...any) string {
	return fmt.Sprintf(format, args...)
}
