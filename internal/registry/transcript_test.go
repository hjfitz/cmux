package registry

import (
	"os"
	"path/filepath"
	"testing"
)

const (
	assistantLine = `{"type":"assistant","isSidechain":false,"message":{"usage":{"input_tokens":10,"output_tokens":500,"cache_read_input_tokens":40000}}}` + "\n"
	sidechainLine = `{"type":"assistant","isSidechain":true,"message":{"usage":{"input_tokens":99999,"output_tokens":300}}}` + "\n"
	controlLine   = `{"type":"mode","mode":"normal","sessionId":"s1"}` + "\n"
)

func newTestTailer(t *testing.T, cwd, sessionID, content string) (*Tailer, string) {
	t.Helper()
	projects := t.TempDir()
	tl := NewTailer(projects)
	path := tl.TranscriptPath(cwd, sessionID)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return tl, path
}

func TestTranscriptPathMungesCwd(t *testing.T) {
	tl := NewTailer("/projects")
	got := tl.TranscriptPath("/home/user/code/fuse", "abc")
	if got != "/projects/-home-user-code-fuse/abc.jsonl" {
		t.Fatalf("path = %q", got)
	}
}

func TestUsageSumsOutputAcrossAllCalls(t *testing.T) {
	tl, _ := newTestTailer(t, "/w", "s1", controlLine+assistantLine+sidechainLine)
	u := tl.Usage("/w", "s1")
	if u.OutTokens != 800 {
		t.Fatalf("out = %d, want 800 (main + sidechain)", u.OutTokens)
	}
}

func TestUsageContextIgnoresSidechains(t *testing.T) {
	tl, _ := newTestTailer(t, "/w", "s1", assistantLine+sidechainLine)
	u := tl.Usage("/w", "s1")
	if u.CtxTokens != 40010 {
		t.Fatalf("ctx = %d, want the main call's 40010, not the sidechain's", u.CtxTokens)
	}
}

func TestUsageAdvancesIncrementally(t *testing.T) {
	tl, path := newTestTailer(t, "/w", "s1", assistantLine)
	if u := tl.Usage("/w", "s1"); u.OutTokens != 500 {
		t.Fatalf("first read out = %d", u.OutTokens)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(assistantLine)
	_ = f.Close()
	if u := tl.Usage("/w", "s1"); u.OutTokens != 1000 {
		t.Fatalf("second read out = %d, want 1000", u.OutTokens)
	}
}

func TestUsageTornLineIsNotDoubleCounted(t *testing.T) {
	torn := assistantLine + `{"type":"assistant","message":{"usage":{"output_tok` // no newline
	tl, path := newTestTailer(t, "/w", "s1", torn)
	if u := tl.Usage("/w", "s1"); u.OutTokens != 500 {
		t.Fatalf("out = %d, want only the complete line counted", u.OutTokens)
	}
	// Complete the torn line; the tail must resume from the torn point.
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	_, _ = f.WriteString(`ens":7}}}` + "\n")
	_ = f.Close()
	if u := tl.Usage("/w", "s1"); u.OutTokens != 507 {
		t.Fatalf("out = %d, want 507 after completion", u.OutTokens)
	}
}

func TestUsageMissingTranscriptYieldsZeros(t *testing.T) {
	tl := NewTailer(t.TempDir())
	if u := tl.Usage("/nowhere", "ghost"); u != (Usage{}) {
		t.Fatalf("usage = %+v, want zeros", u)
	}
}
