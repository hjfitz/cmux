package sysstat

import (
	"os"
	"testing"
)

func readSelfStat() (string, error) {
	raw, err := os.ReadFile("/proc/self/stat")
	return string(raw), err
}

func TestParseStatExtractsSessionTicksRss(t *testing.T) {
	// comm with spaces and parens; session=42, utime=100, stime=50, rss=2000.
	stat := "77 ((a b) c) S 1 77 42 0 -1 4194560 10 0 0 0 100 50 0 0 20 0 1 0 12345 99999 2000 184467440737095 0 0 0 0 0 0 0 0 0 0 0 0 0"
	sid, ticks, pages, ok := parseStat(stat)
	if !ok || sid != 42 || ticks != 150 || pages != 2000 {
		t.Fatalf("got sid=%d ticks=%d pages=%d ok=%v", sid, ticks, pages, ok)
	}
}

func TestParseStatRejectsGarbage(t *testing.T) {
	if _, _, _, ok := parseStat("not a stat line"); ok {
		t.Fatal("garbage should not parse")
	}
}

func TestCollectOwnProcessTree(t *testing.T) {
	c := New()
	// This test process belongs to SOME session; ask for it via /proc/self.
	sid, _, _, ok := parseStatFile(t)
	if !ok {
		t.Skip("no /proc on this platform")
	}
	first := c.Collect([]int{sid})
	if first[sid].RSSBytes <= 0 {
		t.Fatalf("expected nonzero RSS for our own session, got %+v", first[sid])
	}
}

func parseStatFile(t *testing.T) (sid int, ticks uint64, pages int64, ok bool) {
	t.Helper()
	raw, err := readSelfStat()
	if err != nil {
		return 0, 0, 0, false
	}
	return parseStat(raw)
}
