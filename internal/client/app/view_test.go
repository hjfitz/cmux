package app

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/hjfitz/cmux/internal/proto"
)

func TestFitPadsToWidth(t *testing.T) {
	if got := fit("ab", 5); got != "ab   " {
		t.Fatalf("got %q", got)
	}
}

func TestFitTruncatesAnsiAware(t *testing.T) {
	styled := "\x1b[31mhello world\x1b[m"
	got := fit(styled, 5)
	if w := ansi.StringWidth(got); w != 5 {
		t.Fatalf("visible width = %d, want 5 (%q)", w, got)
	}
}

func TestEffectiveStatusPrefersLifecycleOverEnrichment(t *testing.T) {
	i := proto.InstanceInfo{Status: "crashed", ClaudeStatus: "busy"}
	if got := effectiveStatus(i); got != "error" {
		t.Fatalf("got %q, want error", got)
	}
}

func TestEffectiveStatusMapsBusyToWorking(t *testing.T) {
	i := proto.InstanceInfo{Status: "running", ClaudeStatus: "busy"}
	if got := effectiveStatus(i); got != "working" {
		t.Fatalf("got %q, want working", got)
	}
}

// testModel: two single-pane windows; beta is focused and busy, alpha waits.
func testModel() *Model {
	m := New(nil, nil, "/tmp")
	m.width, m.height = 100, 12
	m.instances = []proto.InstanceInfo{
		{ID: "a", Name: "alpha", WindowID: "wa", Status: "running", ClaudeStatus: "waiting", WaitingFor: "permission", StartedAt: time.Now().Add(-3 * time.Minute)},
		{ID: "b", Name: "beta", WindowID: "wb", Status: "running", ClaudeStatus: "busy", StartedAt: time.Now(), Focused: true},
	}
	m.windows = []proto.WindowInfo{
		{ID: "wa", Name: "alpha", Panes: []string{"a"}},
		{ID: "wb", Name: "beta", Panes: []string{"b"}, Focused: true},
	}
	m.focusedID = "b"
	return m
}

func TestSidebarShowsWaitingReason(t *testing.T) {
	m := testModel()
	joined := strings.Join(m.sidebarLines(12, 26), "\n")
	if !strings.Contains(joined, "(permiss") { // truncated to sidebar width
		t.Fatalf("sidebar should carry the waiting reason:\n%s", joined)
	}
}

func TestSidebarMarksFocusedWindow(t *testing.T) {
	m := testModel()
	joined := ansi.Strip(strings.Join(m.sidebarLines(12, 26), "\n"))
	if !strings.Contains(joined, "2*") {
		t.Fatalf("focused window should carry the * marker:\n%s", joined)
	}
}

func TestSplitWindowListsPaneSubRows(t *testing.T) {
	m := testModel()
	m.windows[1].Panes = []string{"b", "a"}
	m.instances[0].Title = "do-other-split-thing"
	lines := m.sidebarLines(12, 40)
	joined := ansi.Strip(strings.Join(lines, "\n"))
	if !strings.Contains(joined, "do-other-split-thing") {
		t.Fatalf("split window should list each pane's name:\n%s", joined)
	}
	// Sub-rows are indented under the window row, not top-level entries.
	for _, line := range lines {
		plain := ansi.Strip(line)
		if strings.Contains(plain, "do-other-split-thing") && !strings.HasPrefix(plain, "    ") {
			t.Fatalf("pane sub-row should be indented: %q", plain)
		}
	}
}

func TestSplitWindowMarksActivePane(t *testing.T) {
	m := testModel()
	m.windows[1].Panes = []string{"b", "a"} // b is the focused pane
	joined := ansi.Strip(strings.Join(m.sidebarLines(12, 40), "\n"))
	if !strings.Contains(joined, "▸") {
		t.Fatalf("active pane should carry the ▸ marker:\n%s", joined)
	}
}

func TestSinglePaneWindowHasNoSubRows(t *testing.T) {
	m := testModel()
	lines := m.sidebarLines(12, 40)
	for _, line := range lines {
		if strings.HasPrefix(ansi.Strip(line), "    ▸") {
			t.Fatalf("single-pane windows should not render sub-rows: %q", line)
		}
	}
}

func TestFocusedPaneBordersUseAccent(t *testing.T) {
	m := testModel()
	testLayout(m) // tile b (focused) is left of the divider at x=10
	accent := m.dividerRun(10, 0, 1)
	if !strings.Contains(accent, "39") {
		t.Fatalf("divider next to the focused tile should use the accent colour: %q", accent)
	}
	m.focusedTile = nil
	plain := m.dividerRun(10, 0, 1)
	if strings.Contains(plain, "[38;5;39") {
		t.Fatalf("divider without focus context should stay dim: %q", plain)
	}
}

func TestStatusBarFollowsListSelection(t *testing.T) {
	m := testModel()
	m.instances[0].CtxTokens = 12_000
	m.inSidebar = true
	m.sel = 0 // hovering alpha's window while attached to beta's
	bar := ansi.Strip(m.statusBar(160))
	if !strings.Contains(bar, " alpha ") || !strings.Contains(bar, "waiting(permission)") || !strings.Contains(bar, "ctx 12.0k") {
		t.Fatalf("bar should describe the hovered window: %s", bar)
	}
	if strings.Contains(bar, " beta ") {
		t.Fatalf("bar should drop the attached window while hovering: %s", bar)
	}
}

func TestStatusBarSnapsBackAfterLeavingList(t *testing.T) {
	m := testModel()
	m.inSidebar = true
	m.sel = 0
	m.leaveSidebar()
	bar := ansi.Strip(m.statusBar(160))
	if !strings.Contains(bar, " beta ") {
		t.Fatalf("bar should describe the attached window again: %s", bar)
	}
}

func TestStatusBarNamesActivePaneInSplit(t *testing.T) {
	m := testModel()
	m.windows[1].Panes = []string{"b", "a"}
	bar := ansi.Strip(m.statusBar(160))
	if !strings.Contains(bar, "▸ beta") {
		t.Fatalf("split window should name the active pane in the bar: %s", bar)
	}
}

func TestWindowStatusRollsUpWorstPane(t *testing.T) {
	m := testModel()
	m.windows[1].Panes = []string{"b", "a"} // busy + waiting
	status, waitingFor, _, _ := m.windowStatus(m.windows[1])
	if status != "waiting" || waitingFor != "permission" {
		t.Fatalf("roll-up = %s(%s), want waiting(permission)", status, waitingFor)
	}
}

func TestSidebarAggregateCounts(t *testing.T) {
	m := testModel()
	if got := m.aggregates(); got != "1 working · 1 waiting" {
		t.Fatalf("aggregates = %q", got)
	}
}

func TestSidebarLinesAreExactWidth(t *testing.T) {
	m := testModel()
	for i, line := range m.sidebarLines(12, 26) {
		if w := ansi.StringWidth(line); w != 26 {
			t.Fatalf("line %d width = %d, want 26 (%q)", i, w, line)
		}
	}
}

func TestViewHasExactlyHeightLines(t *testing.T) {
	m := testModel()
	if got := len(strings.Split(m.View(), "\n")); got != 12 {
		t.Fatalf("view has %d lines, want 12", got)
	}
}

func testLayout(m *Model) {
	m.applyLayout(proto.Layout{
		WindowID: "wb",
		Tiles: []proto.LayoutTile{
			{Pane: "b", X: 0, Y: 0, Cols: 10, Rows: 4, Focused: true},
			{Pane: "a", X: 11, Y: 0, Cols: 9, Rows: 4},
		},
		Dividers: []proto.LayoutDivider{{X: 10, Y: 0, Len: 4, Vertical: true}},
	})
	m.applyTile(TileMsg{Hdr: proto.TileHdr{ID: "b", Cols: 10, Rows: 4, Full: true},
		Rows: []proto.RowData{{Y: 0, Data: []byte("LEFTPANE")}}})
	m.applyTile(TileMsg{Hdr: proto.TileHdr{ID: "a", Cols: 9, Rows: 4, Full: true},
		Rows: []proto.RowData{{Y: 0, Data: []byte("RIGHT")}}})
}

func TestCompositeRowJoinsTilesWithDivider(t *testing.T) {
	m := testModel()
	testLayout(m)
	row := ansi.Strip(m.compositeRow(0))
	if row != "LEFTPANE  │RIGHT    " {
		t.Fatalf("row = %q", row)
	}
}

func TestCompositeRowBelowTilesIsDividerFree(t *testing.T) {
	m := testModel()
	testLayout(m)
	if got := ansi.StringWidth(m.compositeRow(1)); got != 20 {
		t.Fatalf("row width = %d, want 20", got)
	}
}

func TestTileFullResetReplacesGrid(t *testing.T) {
	m := testModel()
	testLayout(m)
	m.applyTile(TileMsg{Hdr: proto.TileHdr{ID: "b", Cols: 10, Rows: 4, Full: true},
		Rows: []proto.RowData{{Y: 1, Data: []byte("FRESH")}}})
	if strings.Contains(ansi.Strip(m.compositeRow(0)), "LEFTPANE") {
		t.Fatal("full tile frame must reset the previous grid")
	}
}

func TestStatusBarShowsFocusedVitals(t *testing.T) {
	m := testModel()
	m.instances[1].CtxTokens = 48_200
	m.instances[1].OutTokens = 12_100
	m.instances[1].CPUPercent = 3.2
	m.instances[1].RSSBytes = 412 << 20
	bar := ansi.Strip(m.statusBar(120))
	for _, want := range []string{"beta", "working", "ctx 48.2k", "out 12.1k", "3.2%", "412M"} {
		if !strings.Contains(bar, want) {
			t.Fatalf("status bar missing %q: %s", want, bar)
		}
	}
}

func TestStatusBarShowsAggregatesOnTheRight(t *testing.T) {
	m := testModel()
	m.instances[0].OutTokens = 1000
	m.instances[1].OutTokens = 500
	bar := ansi.Strip(m.statusBar(120))
	if !strings.Contains(bar, "2 inst") || !strings.Contains(bar, "Σout 1.5k") {
		t.Fatalf("status bar aggregates wrong: %s", bar)
	}
}

func TestStatusBarHighlightsFleetWaiting(t *testing.T) {
	m := testModel() // alpha is waiting(permission)
	bar := ansi.Strip(m.statusBar(140))
	if !strings.Contains(bar, "◐ 1 waiting") {
		t.Fatalf("fleet waiting count missing: %s", bar)
	}
}

func TestStatusBarChipShowsWindowTitle(t *testing.T) {
	m := testModel()
	m.windows[1].Title = "shiny-title"
	bar := ansi.Strip(m.statusBar(140))
	if !strings.Contains(bar, " shiny-title ") {
		t.Fatalf("chip should show the window title: %s", bar)
	}
}

func TestStatusBarShowsUsageMeters(t *testing.T) {
	m := testModel()
	m.usage = &proto.UsageInfo{FiveHourPct: 46, SevenDayPct: 34}
	bar := ansi.Strip(m.statusBar(160))
	if !strings.Contains(bar, "5h 46%") || !strings.Contains(bar, "wk 34%") {
		t.Fatalf("usage meters missing: %s", bar)
	}
}

func TestStatusBarOmitsUsageWhenAbsent(t *testing.T) {
	m := testModel()
	if bar := ansi.Strip(m.statusBar(160)); strings.Contains(bar, "5h ") {
		t.Fatalf("no usage data, no meter: %s", bar)
	}
}

func TestUsageMeterEscalatesColor(t *testing.T) {
	m := testModel()
	normal := m.usageMeter("5h", 46)
	warn := m.usageMeter("5h", 85)
	crit := m.usageMeter("5h", 97)
	if normal == warn || warn == crit {
		t.Fatal("thresholds should change the rendered style")
	}
	if !strings.Contains(ansi.Strip(crit), "97%") {
		t.Fatalf("crit meter = %q", crit)
	}
}

func TestStatusBarIsExactWidth(t *testing.T) {
	m := testModel()
	for _, w := range []int{30, 80, 200} {
		if got := ansi.StringWidth(m.statusBar(w)); got != w {
			t.Fatalf("width %d: bar is %d wide", w, got)
		}
	}
}

func TestShortModel(t *testing.T) {
	cases := map[string]string{
		"claude-fable-5":            "fable-5",
		"claude-haiku-4-5-20251001": "haiku-4-5",
		"claude-opus-5":             "opus-5",
		"custom-model":              "custom-model",
	}
	for in, want := range cases {
		if got := shortModel(in); got != want {
			t.Fatalf("shortModel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHumanTokens(t *testing.T) {
	cases := map[int64]string{999: "999", 1500: "1.5k", 2_500_000: "2.5M"}
	for n, want := range cases {
		if got := humanTokens(n); got != want {
			t.Fatalf("humanTokens(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestWaitSuffixCombinesReasonAndAge(t *testing.T) {
	got := waitSuffix("permission", time.Now().Add(-4*time.Minute))
	if got != " (permission 4m)" {
		t.Fatalf("waitSuffix = %q, want %q", got, " (permission 4m)")
	}
}

func TestWaitSuffixAgeOnlyWithoutReason(t *testing.T) {
	got := waitSuffix("", time.Now().Add(-30*time.Second))
	if got != " (30s)" {
		t.Fatalf("waitSuffix = %q, want %q", got, " (30s)")
	}
}

func TestWaitSuffixEmptyWhenNothingKnown(t *testing.T) {
	if got := waitSuffix("", time.Time{}); got != "" {
		t.Fatalf("waitSuffix = %q, want empty", got)
	}
}

func TestSidebarShowsWaitingAge(t *testing.T) {
	m := testModel()
	m.instances[0].WaitingSince = time.Now().Add(-7 * time.Minute)
	joined := strings.Join(m.sidebarLines(12, 40), "\n")
	if !strings.Contains(joined, "(permission 7m)") {
		t.Fatalf("sidebar should carry the waiting age:\n%s", joined)
	}
}

func TestFleetIndicatorShowsOldestWait(t *testing.T) {
	m := testModel()
	m.instances[0].WaitingSince = time.Now().Add(-3 * time.Minute)
	m.instances[1].ClaudeStatus = "waiting"
	m.instances[1].WaitingSince = time.Now().Add(-9 * time.Minute)
	if bar := m.statusBar(120); !strings.Contains(bar, "2 waiting 9m") {
		t.Fatalf("bar = %q, want oldest wait age", bar)
	}
}
