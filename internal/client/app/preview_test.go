package app

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/hjfitz/cmux/internal/proto"
)

func TestSidebarExpandsInListMode(t *testing.T) {
	m := testModel() // width 100
	if got := m.viewSidebarCols(); got != sidebarWidth {
		t.Fatalf("normal view sidebar = %d, want %d", got, sidebarWidth)
	}
	m.inSidebar = true
	if got := m.viewSidebarCols(); got != sidebarListWidth {
		t.Fatalf("list-mode view sidebar = %d, want %d", got, sidebarListWidth)
	}
}

func TestListExpansionDoesNotChangePtyLayout(t *testing.T) {
	m := testModel()
	before := m.paneWidth()
	m.inSidebar = true
	if got := m.paneWidth(); got != before {
		t.Fatalf("PTY pane width changed on list entry: %d -> %d", before, got)
	}
}

func TestViewStaysExactWidthInListMode(t *testing.T) {
	m := testModel()
	testLayout(m)
	m.inSidebar = true
	first := strings.Split(m.View(), "\n")[0]
	if w := ansi.StringWidth(first); w != m.width {
		t.Fatalf("list-mode line width = %d, want %d", w, m.width)
	}
}

func TestHoveringAnotherWindowRequestsPreview(t *testing.T) {
	m := testModel() // sel 0 = alpha's window; focused window is index 1
	m.inSidebar = true
	m.sel = 1
	m.moveSel(-1)
	if m.previewID != "wa" {
		t.Fatalf("previewID = %q, want alpha's window", m.previewID)
	}
}

func TestHoveringFocusedWindowClearsPreview(t *testing.T) {
	m := testModel()
	m.inSidebar = true
	m.sel = 0
	m.previewID = "wa"
	m.moveSel(1) // onto the focused window
	if m.previewID != "" {
		t.Fatalf("previewID = %q, want cleared on focused hover", m.previewID)
	}
}

func TestPreviewGridRendersInPane(t *testing.T) {
	m := testModel()
	testLayout(m) // focused window content includes LEFTPANE
	m.inSidebar = true
	m.previewID = "wa"
	m.Update(PreviewMsg{ID: "wa", Cols: 80, Rows: 2, Data: []proto.RowData{
		{Y: 0, Data: []byte("PREVIEW-CONTENT")},
	}})
	view := m.View()
	if !strings.Contains(view, "PREVIEW-CONTENT") || strings.Contains(view, "LEFTPANE") {
		t.Fatalf("pane should show the hovered window's grid:\n%s", view)
	}
}

func TestStalePreviewFrameIgnored(t *testing.T) {
	m := testModel()
	m.inSidebar = true
	m.previewID = "wa"
	m.Update(PreviewMsg{ID: "zzz", Rows: 1, Data: []proto.RowData{{Y: 0, Data: []byte("x")}}})
	if m.previewGrid != nil {
		t.Fatal("frame for a different window must be dropped")
	}
}

func TestLeavingSidebarDropsPreview(t *testing.T) {
	m := testModel()
	m.inSidebar = true
	m.previewID = "wa"
	m.previewGrid = make([]paneRow, 1)
	m.leaveSidebar()
	if m.previewID != "" || m.previewGrid != nil {
		t.Fatal("preview state must clear on leaving the list")
	}
}
