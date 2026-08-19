package daemon

// The split layout of one window: a binary tree whose leaves are panes.
// All geometry is computed daemon-side so pane PTYs, emulators, and the
// client's compositor always agree.

const (
	minPaneCols = 10
	minPaneRows = 3
)

type lnode struct {
	pane       string // leaf: pane id; "" for splits
	sideBySide bool   // split axis: true = children left|right
	ratio      float64
	a, b       *lnode
}

func leaf(pane string) *lnode { return &lnode{pane: pane} }

// Tile is one pane's rectangle within the window area.
type Tile struct {
	Pane       string
	X, Y, W, H int
}

// Divider is a one-cell-thick separator between tiles.
type Divider struct {
	X, Y, Len int
	Vertical  bool
}

// computeLayout resolves the tree into tiles and dividers for an area.
func computeLayout(n *lnode, x, y, w, h int) (tiles []Tile, divs []Divider) {
	if n == nil || w <= 0 || h <= 0 {
		return nil, nil
	}
	var walk func(n *lnode, x, y, w, h int)
	walk = func(n *lnode, x, y, w, h int) {
		if n.pane != "" {
			tiles = append(tiles, Tile{Pane: n.pane, X: x, Y: y, W: w, H: h})
			return
		}
		if n.sideBySide {
			aw := clampSpan(int(n.ratio*float64(w-1)), w-1, minPaneCols)
			divs = append(divs, Divider{X: x + aw, Y: y, Len: h, Vertical: true})
			walk(n.a, x, y, aw, h)
			walk(n.b, x+aw+1, y, w-1-aw, h)
			return
		}
		ah := clampSpan(int(n.ratio*float64(h-1)), h-1, minPaneRows)
		divs = append(divs, Divider{X: x, Y: y + ah, Len: w, Vertical: false})
		walk(n.a, x, y, w, ah)
		walk(n.b, x, y+ah+1, w, h-1-ah)
	}
	walk(n, x, y, w, h)
	return tiles, divs
}

// clampSpan keeps both sides of a split at least min wide where the space
// allows it; in truly cramped areas the first side keeps priority.
func clampSpan(span, total, min int) int {
	if span < min {
		span = min
	}
	if span > total-min {
		span = total - min
	}
	if span < 1 {
		span = 1
	}
	if span > total-1 {
		span = total - 1
	}
	return span
}

// splitLeaf replaces the pane leaf with a split of (old, new), focusing
// space equally. Returns false if the pane is not in the tree.
func splitLeaf(n *lnode, pane, newPane string, sideBySide bool) bool {
	if n == nil {
		return false
	}
	if n.pane == pane {
		old := leaf(n.pane)
		n.pane = ""
		n.sideBySide = sideBySide
		n.ratio = 0.5
		n.a = old
		n.b = leaf(newPane)
		return true
	}
	if n.pane != "" {
		return false
	}
	return splitLeaf(n.a, pane, newPane, sideBySide) || splitLeaf(n.b, pane, newPane, sideBySide)
}

// removeLeaf deletes a pane, promoting its sibling. Returns the new root
// and whether the pane was found; removing the only leaf yields nil.
func removeLeaf(n *lnode, pane string) (*lnode, bool) {
	if n == nil {
		return nil, false
	}
	if n.pane == pane {
		return nil, true
	}
	if n.pane != "" {
		return n, false
	}
	if a, ok := removeLeaf(n.a, pane); ok {
		if a == nil {
			return n.b, true
		}
		n.a = a
		return n, true
	}
	if b, ok := removeLeaf(n.b, pane); ok {
		if b == nil {
			return n.a, true
		}
		n.b = b
		return n, true
	}
	return n, false
}

func firstPane(n *lnode) string {
	if n == nil {
		return ""
	}
	if n.pane != "" {
		return n.pane
	}
	return firstPane(n.a)
}

func panesIn(n *lnode) []string {
	if n == nil {
		return nil
	}
	if n.pane != "" {
		return []string{n.pane}
	}
	return append(panesIn(n.a), panesIn(n.b)...)
}

// focusDir picks the tile reached by moving from a pane's tile in a
// direction ("left"/"right"/"up"/"down"): the nearest tile in that
// direction whose perpendicular span overlaps.
func focusDir(tiles []Tile, from, dir string) string {
	var src *Tile
	for i := range tiles {
		if tiles[i].Pane == from {
			src = &tiles[i]
		}
	}
	if src == nil {
		return ""
	}
	best := ""
	bestDist := 1 << 30
	for i := range tiles {
		t := &tiles[i]
		if t.Pane == from {
			continue
		}
		var ahead bool
		var dist int
		switch dir {
		case "left":
			ahead = t.X+t.W <= src.X && overlaps(t.Y, t.H, src.Y, src.H)
			dist = src.X - (t.X + t.W)
		case "right":
			ahead = t.X >= src.X+src.W && overlaps(t.Y, t.H, src.Y, src.H)
			dist = t.X - (src.X + src.W)
		case "up":
			ahead = t.Y+t.H <= src.Y && overlaps(t.X, t.W, src.X, src.W)
			dist = src.Y - (t.Y + t.H)
		case "down":
			ahead = t.Y >= src.Y+src.H && overlaps(t.X, t.W, src.X, src.W)
			dist = t.Y - (src.Y + src.H)
		}
		if ahead && dist < bestDist {
			best, bestDist = t.Pane, dist
		}
	}
	return best
}

func overlaps(a, alen, b, blen int) bool {
	return a < b+blen && b < a+alen
}

// spanOf measures a subtree's extent along one axis from the computed tiles.
func spanOf(n *lnode, tiles []Tile, sideAxis bool) int {
	lo, hi := 1<<30, 0
	for _, pane := range panesIn(n) {
		for _, t := range tiles {
			if t.Pane != pane {
				continue
			}
			start, end := t.Y, t.Y+t.H
			if sideAxis {
				start, end = t.X, t.X+t.W
			}
			if start < lo {
				lo = start
			}
			if end > hi {
				hi = end
			}
		}
	}
	if hi <= lo {
		return 0
	}
	return hi - lo
}

// resizeDir moves the border of a pane in a direction by delta cells,
// tmux-style: the nearest ancestor split of the matching axis whose divider
// IS that border adjusts its ratio. tiles must be the current computeLayout
// result — the delta is scaled by that ancestor's real span so a 10-cell
// step is 10 cells even inside nested splits. Returns false when there is
// no such border (edge of the window).
func resizeDir(root *lnode, tiles []Tile, pane, dir string, delta int) bool {
	sideAxis := dir == "left" || dir == "right"
	// Find the path from root to the pane's leaf.
	var path []*lnode
	var find func(n *lnode) bool
	find = func(n *lnode) bool {
		if n == nil {
			return false
		}
		path = append(path, n)
		if n.pane == pane {
			return true
		}
		if n.pane == "" && (find(n.a) || find(n.b)) {
			return true
		}
		path = path[:len(path)-1]
		return false
	}
	if !find(root) {
		return false
	}
	// tmux semantics: resize-pane -L moves a border LEFT (and so on), using
	// the nearest divider on the matching axis — whichever side of the pane
	// it sits on. The divider of the nearest matching ancestor is that
	// border.
	for i := len(path) - 2; i >= 0; i-- {
		n := path[i]
		if n.sideBySide != sideAxis {
			continue
		}
		axis := spanOf(n, tiles, sideAxis)
		if axis <= 1 {
			return false
		}
		d := float64(delta) / float64(axis-1)
		if dir == "right" || dir == "down" {
			n.ratio += d // divider moves right/down
		} else {
			n.ratio -= d // divider moves left/up
		}
		if n.ratio < 0.05 {
			n.ratio = 0.05
		}
		if n.ratio > 0.95 {
			n.ratio = 0.95
		}
		return true
	}
	return false
}
