package app

import (
	"strings"
	"testing"

	"github.com/hjfitz/cmux/internal/client"
	"github.com/hjfitz/cmux/internal/proto"
)

func sidebarKey(m *Model, k client.SidebarKey, r rune) {
	m.updateSidebarKey(SidebarKeyMsg{Key: k, Rune: r})
}

func TestSidebarJKNavigate(t *testing.T) {
	m := testModel()
	m.inSidebar = true
	sidebarKey(m, client.KeyRune, 'j')
	if m.sel != 1 {
		t.Fatalf("sel = %d after j, want 1", m.sel)
	}
	sidebarKey(m, client.KeyRune, 'k')
	if m.sel != 0 {
		t.Fatalf("sel = %d after k, want 0", m.sel)
	}
}

func TestSidebarQLeaves(t *testing.T) {
	m := testModel()
	m.inSidebar = true
	sidebarKey(m, client.KeyRune, 'q')
	if m.inSidebar {
		t.Fatal("q should leave the sidebar")
	}
}

func TestRenameTargetsSelectedWindow(t *testing.T) {
	m := testModel()
	m.inSidebar = true
	m.sel = 0
	sidebarKey(m, client.KeyRune, 'r')
	if !m.renaming || m.renameID != "wa" {
		t.Fatalf("renaming=%v renameID=%q, want window wa", m.renaming, m.renameID)
	}
}

func TestKillConfirmTargetsSelectedWindow(t *testing.T) {
	m := testModel()
	m.inSidebar = true
	m.sel = 1
	sidebarKey(m, client.KeyRune, 'x')
	if m.confirmKill != "wb" {
		t.Fatalf("confirmKill = %q, want wb", m.confirmKill)
	}
}

func TestRenameBufferEditing(t *testing.T) {
	m := testModel()
	m.inSidebar = true
	sidebarKey(m, client.KeyRune, 'r')
	sidebarKey(m, client.KeyRune, 'a')
	sidebarKey(m, client.KeyRune, 'q') // q is text during a rename, not "leave"
	sidebarKey(m, client.KeyBackspace, 0)
	if m.renameBuf != "a" || !m.inSidebar {
		t.Fatalf("buf = %q inSidebar=%v, want \"a\" true", m.renameBuf, m.inSidebar)
	}
}

func TestRenamePromptRendered(t *testing.T) {
	m := testModel()
	m.inSidebar = true
	sidebarKey(m, client.KeyRune, 'r')
	sidebarKey(m, client.KeyRune, 'a')
	if line := m.bottomLine(26); !strings.Contains(line, "rename: a▌") {
		t.Fatalf("bottom line = %q", line)
	}
}

func TestRenameEscCancelsButStaysInSidebar(t *testing.T) {
	m := testModel()
	m.inSidebar = true
	sidebarKey(m, client.KeyRune, 'r')
	sidebarKey(m, client.KeyRune, 'a')
	sidebarKey(m, client.KeyEsc, 0)
	if m.renaming || m.renameBuf != "" || !m.inSidebar {
		t.Fatalf("esc should cancel rename in place: renaming=%v buf=%q inSidebar=%v", m.renaming, m.renameBuf, m.inSidebar)
	}
}

func TestRenameCommitWithEmptyBufferJustLeaves(t *testing.T) {
	m := testModel() // nil conn: an empty commit must not attempt a write
	m.inSidebar = true
	sidebarKey(m, client.KeyRune, 'r')
	sidebarKey(m, client.KeyEnter, 0)
	if m.renaming || m.inSidebar {
		t.Fatal("empty rename commit should cancel and leave the sidebar")
	}
}

func TestSidebarShowsWindowTitleOverName(t *testing.T) {
	m := testModel()
	m.windows[0].Title = "shiny-ai-title"
	joined := strings.Join(m.sidebarLines(12, 26), "\n")
	if !strings.Contains(joined, "shiny-ai-t") || strings.Contains(joined, "alpha") {
		t.Fatalf("title should replace the name in the sidebar:\n%s", joined)
	}
}

func TestStateMsgClampsSelectionToWindows(t *testing.T) {
	m := testModel()
	m.inSidebar = true
	m.sel = 1
	m.Update(StateMsg{
		Instances: m.instances[:1],
		Windows:   []proto.WindowInfo{m.windows[0]},
	})
	if m.sel != 0 {
		t.Fatalf("sel = %d after window list shrank, want 0", m.sel)
	}
}

func TestCycleWindowWraps(t *testing.T) {
	m := testModel() // two windows; beta (index 1) is focused
	if got := m.nextWindowIndex(1); got != 0 {
		t.Fatalf("next from last should wrap to 0, got %d", got)
	}
	if got := m.nextWindowIndex(-1); got != 0 {
		t.Fatalf("prev from focused index 1 should be 0, got %d", got)
	}
}
