package daemon

import "testing"

func tileFor(t *testing.T, tiles []Tile, pane string) Tile {
	t.Helper()
	for _, tl := range tiles {
		if tl.Pane == pane {
			return tl
		}
	}
	t.Fatalf("no tile for %s in %+v", pane, tiles)
	return Tile{}
}

func TestSingleLeafFillsArea(t *testing.T) {
	tiles, divs := computeLayout(leaf("a"), 0, 0, 100, 40)
	if len(tiles) != 1 || len(divs) != 0 {
		t.Fatalf("tiles=%v divs=%v", tiles, divs)
	}
	if tl := tiles[0]; tl.X != 0 || tl.Y != 0 || tl.W != 100 || tl.H != 40 {
		t.Fatalf("tile = %+v", tl)
	}
}

func TestSideBySideSplitHalvesWithDivider(t *testing.T) {
	root := leaf("a")
	if !splitLeaf(root, "a", "b", true) {
		t.Fatal("split failed")
	}
	tiles, divs := computeLayout(root, 0, 0, 101, 40)
	a, b := tileFor(t, tiles, "a"), tileFor(t, tiles, "b")
	if a.W != 50 || b.W != 50 || b.X != 51 {
		t.Fatalf("a=%+v b=%+v", a, b)
	}
	if len(divs) != 1 || !divs[0].Vertical || divs[0].X != 50 || divs[0].Len != 40 {
		t.Fatalf("divs = %+v", divs)
	}
}

func TestStackedSplitHalvesWithDivider(t *testing.T) {
	root := leaf("a")
	splitLeaf(root, "a", "b", false)
	tiles, divs := computeLayout(root, 0, 0, 80, 41)
	b := tileFor(t, tiles, "b")
	if b.Y != 21 || b.H != 20 {
		t.Fatalf("b = %+v", b)
	}
	if len(divs) != 1 || divs[0].Vertical || divs[0].Y != 20 || divs[0].Len != 80 {
		t.Fatalf("divs = %+v", divs)
	}
}

func TestTilesPartitionTheArea(t *testing.T) {
	root := leaf("a")
	splitLeaf(root, "a", "b", true)
	splitLeaf(root, "b", "c", false)
	tiles, divs := computeLayout(root, 0, 0, 120, 40)

	covered := 0
	for _, tl := range tiles {
		covered += tl.W * tl.H
	}
	for _, d := range divs {
		covered += d.Len
	}
	if covered != 120*40 {
		t.Fatalf("tiles+dividers cover %d cells, want %d", covered, 120*40)
	}
}

func TestRemoveLeafPromotesSibling(t *testing.T) {
	root := leaf("a")
	splitLeaf(root, "a", "b", true)
	newRoot, ok := removeLeaf(root, "a")
	if !ok || newRoot == nil || newRoot.pane != "b" {
		t.Fatalf("root = %+v ok=%v", newRoot, ok)
	}
}

func TestRemoveOnlyLeafYieldsNil(t *testing.T) {
	newRoot, ok := removeLeaf(leaf("a"), "a")
	if !ok || newRoot != nil {
		t.Fatalf("root = %+v ok=%v", newRoot, ok)
	}
}

func TestFocusDirPicksAdjacentTile(t *testing.T) {
	root := leaf("a")
	splitLeaf(root, "a", "b", true)  // a | b
	splitLeaf(root, "b", "c", false) // b over c
	tiles, _ := computeLayout(root, 0, 0, 120, 40)

	if got := focusDir(tiles, "a", "right"); got != "b" && got != "c" {
		t.Fatalf("right of a = %q", got)
	}
	if got := focusDir(tiles, "c", "up"); got != "b" {
		t.Fatalf("up of c = %q", got)
	}
	if got := focusDir(tiles, "b", "left"); got != "a" {
		t.Fatalf("left of b = %q", got)
	}
	if got := focusDir(tiles, "a", "left"); got != "" {
		t.Fatalf("left of a should be nothing, got %q", got)
	}
}

func TestResizeDirMovesTheRightBorder(t *testing.T) {
	root := leaf("a")
	splitLeaf(root, "a", "b", true)
	before, _ := computeLayout(root, 0, 0, 101, 40)
	aBefore := tileFor(t, before, "a").W

	if !resizeDir(root, before, "a", "right", 10) {
		t.Fatal("resize failed")
	}
	after, _ := computeLayout(root, 0, 0, 101, 40)
	if got := tileFor(t, after, "a").W; got != aBefore+10 {
		t.Fatalf("a width %d -> %d, want +10", aBefore, got)
	}
}

func TestResizeDirFromInnerChildPullsDivider(t *testing.T) {
	root := leaf("a")
	splitLeaf(root, "a", "b", true)
	before, _ := computeLayout(root, 0, 0, 101, 40)
	bBefore := tileFor(t, before, "b").W

	// b pressing "left" grows b by moving the shared divider left.
	if !resizeDir(root, before, "b", "left", 10) {
		t.Fatal("resize failed")
	}
	after, _ := computeLayout(root, 0, 0, 101, 40)
	if got := tileFor(t, after, "b").W; got != bBefore+10 {
		t.Fatalf("b width %d -> %d, want +10", bBefore, got)
	}
}

func TestResizeLeftOnLeftmostPaneShrinksIt(t *testing.T) {
	// tmux semantics: -L moves the nearest matching border left, so the
	// leftmost pane shrinks via its right border.
	root := leaf("a")
	splitLeaf(root, "a", "b", true)
	before, _ := computeLayout(root, 0, 0, 101, 40)
	aBefore := tileFor(t, before, "a").W
	if !resizeDir(root, before, "a", "left", 10) {
		t.Fatal("resize should act via the right border")
	}
	after, _ := computeLayout(root, 0, 0, 101, 40)
	if got := tileFor(t, after, "a").W; got != aBefore-10 {
		t.Fatalf("a width %d -> %d, want -10", aBefore, got)
	}
}

func TestResizeOnUnsplitAxisIsNoop(t *testing.T) {
	root := leaf("a")
	splitLeaf(root, "a", "b", true) // only a vertical divider exists
	tl, _ := computeLayout(root, 0, 0, 101, 40)
	if resizeDir(root, tl, "a", "up", 10) {
		t.Fatal("no stacked split; vertical resize should report false")
	}
}

func TestMinimumPaneSizeHolds(t *testing.T) {
	root := leaf("a")
	splitLeaf(root, "a", "b", true)
	for i := 0; i < 20; i++ {
		func() { tl, _ := computeLayout(root, 0, 0, 100, 40); resizeDir(root, tl, "a", "right", 10) }()
	}
	tiles, _ := computeLayout(root, 0, 0, 100, 40)
	if b := tileFor(t, tiles, "b"); b.W < minPaneCols {
		t.Fatalf("b squeezed to %d cols", b.W)
	}
}

func TestPanesInListsAllLeaves(t *testing.T) {
	root := leaf("a")
	splitLeaf(root, "a", "b", true)
	splitLeaf(root, "b", "c", false)
	got := panesIn(root)
	if len(got) != 3 {
		t.Fatalf("panes = %v", got)
	}
}
