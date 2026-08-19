package daemon

import (
	"encoding/json"
	"os"
	"time"

	"github.com/hjfitz/cmux/internal/proto"
)

// The daemon is the durability boundary — its death takes every hosted
// claude with it. What survives is this snapshot: windows, layouts, and
// each pane's claude session id, continuously persisted so a fresh daemon
// can rebuild the whole arrangement with `claude --resume` per pane.

type savedNode struct {
	Pane       string     `json:"pane,omitempty"`
	SideBySide bool       `json:"sideBySide,omitempty"`
	Ratio      float64    `json:"ratio,omitempty"`
	A          *savedNode `json:"a,omitempty"`
	B          *savedNode `json:"b,omitempty"`
}

type savedPane struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Cwd       string   `json:"cwd"`
	SessionID string   `json:"sessionId,omitempty"`
	Args      []string `json:"args,omitempty"`
	Shell     bool     `json:"shell,omitempty"`
}

type savedWindow struct {
	ID           string      `json:"id"`
	Name         string      `json:"name"`
	NameExplicit bool        `json:"nameExplicit,omitempty"`
	FocusPane    string      `json:"focusPane"`
	Zoomed       bool        `json:"zoomed,omitempty"`
	Layout       *savedNode  `json:"layout"`
	Panes        []savedPane `json:"panes"`
}

type savedState struct {
	SavedAt    time.Time     `json:"savedAt"`
	FocusedWin string        `json:"focusedWin,omitempty"`
	Windows    []savedWindow `json:"windows"`
}

func nodeToSaved(n *lnode) *savedNode {
	if n == nil {
		return nil
	}
	return &savedNode{
		Pane:       n.pane,
		SideBySide: n.sideBySide,
		Ratio:      n.ratio,
		A:          nodeToSaved(n.a),
		B:          nodeToSaved(n.b),
	}
}

// savedToNode rebuilds a layout tree, translating old pane ids to the newly
// spawned ones; a pane that failed to respawn collapses out of the tree.
func savedToNode(s *savedNode, paneMap map[string]string) *lnode {
	if s == nil {
		return nil
	}
	if s.Pane != "" {
		if id, ok := paneMap[s.Pane]; ok {
			return leaf(id)
		}
		return nil
	}
	a := savedToNode(s.A, paneMap)
	b := savedToNode(s.B, paneMap)
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return &lnode{sideBySide: s.SideBySide, ratio: s.Ratio, a: a, b: b}
}

func (s *Server) buildSavedStateLocked() savedState {
	state := savedState{SavedAt: time.Now(), FocusedWin: s.focusedWin}
	for _, wid := range s.winOrder {
		w, ok := s.windows[wid]
		if !ok {
			continue
		}
		sw := savedWindow{
			ID: w.id, Name: w.name, NameExplicit: w.nameExplicit,
			FocusPane: w.focusPane, Zoomed: w.zoomed,
			Layout: nodeToSaved(w.root),
		}
		for _, paneID := range panesIn(w.root) {
			m := s.instances[paneID]
			if m == nil {
				continue
			}
			sw.Panes = append(sw.Panes, savedPane{
				ID: paneID, Name: m.name, Cwd: m.inst.Cwd,
				SessionID: m.sessionID, Args: m.args, Shell: m.shell,
			})
		}
		state.Windows = append(state.Windows, sw)
	}
	return state
}

// markStateDirty schedules a snapshot write; the saver debounces bursts.
func (s *Server) markStateDirty() {
	select {
	case s.stateDirty <- struct{}{}:
	default:
	}
}

// stateSaver persists the snapshot at most twice a second, atomically.
func (s *Server) stateSaver() {
	if s.opts.StateFile == "" {
		return
	}
	for {
		select {
		case <-s.done:
			return
		case <-s.stateDirty:
			// Let a burst of mutations settle into one write.
			time.Sleep(500 * time.Millisecond)
			for {
				select {
				case <-s.stateDirty:
					continue
				default:
				}
				break
			}
			s.mu.Lock()
			state := s.buildSavedStateLocked()
			s.mu.Unlock()
			s.writeState(state)
		}
	}
}

func (s *Server) writeState(state savedState) {
	raw, err := json.Marshal(state)
	if err != nil {
		return
	}
	tmp := s.opts.StateFile + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		s.logf("state save: %v", err)
		return
	}
	if err := os.Rename(tmp, s.opts.StateFile); err != nil {
		s.logf("state save: %v", err)
	}
}

// loadRestorable reads the previous daemon's snapshot at startup. It is
// held in memory: the file itself is overwritten as soon as this daemon
// has state of its own.
func loadRestorable(path string) []savedWindow {
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var state savedState
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil
	}
	return state.Windows
}

// restore rebuilds the previous daemon's windows, resuming each pane's
// claude session where one was recorded. Only an empty daemon may restore —
// mixing a restore into live windows invites duplicates.
func (s *Server) restore() proto.RestoreResp {
	s.mu.Lock()
	if len(s.windows) > 0 {
		s.mu.Unlock()
		return proto.RestoreResp{Error: "windows already exist; restore only works on an empty daemon"}
	}
	saved := s.restorable
	s.restorable = nil
	s.mu.Unlock()

	if len(saved) == 0 {
		return proto.RestoreResp{Error: "nothing to restore"}
	}

	restored := 0
	for _, sw := range saved {
		paneMap := make(map[string]string, len(sw.Panes))
		for _, sp := range sw.Panes {
			args := append([]string(nil), sp.Args...)
			if sp.SessionID != "" && !sp.Shell {
				args = append(args, "--resume", sp.SessionID)
			}
			resp := s.newPane(proto.NewReq{Name: sp.Name, Cwd: sp.Cwd, Args: args, Shell: sp.Shell})
			if resp.Error != "" {
				s.logf("restore: pane %s: %s", sp.Name, resp.Error)
				continue
			}
			paneMap[sp.ID] = resp.ID
		}
		root := savedToNode(sw.Layout, paneMap)
		if root == nil {
			continue
		}

		s.mu.Lock()
		w := &window{
			id:           sw.ID,
			name:         sw.Name,
			nameExplicit: sw.NameExplicit,
			root:         root,
			zoomed:       sw.Zoomed,
			focusPane:    paneMap[sw.FocusPane],
		}
		if w.focusPane == "" {
			w.focusPane = firstPane(root)
		}
		for _, id := range panesIn(root) {
			if m := s.instances[id]; m != nil {
				m.windowID = w.id
			}
		}
		s.windows[w.id] = w
		s.winOrder = append(s.winOrder, w.id)
		if s.focusedWin == "" {
			s.focusedWin = w.id
			s.focusedID = w.focusPane
		}
		s.mu.Unlock()
		restored++
	}

	s.pushLayout()
	s.pushState()
	s.markStateDirty()
	return proto.RestoreResp{Restored: restored}
}
