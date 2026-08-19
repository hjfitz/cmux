// Package bridge mirrors daemon state onto the session D-Bus for the GNOME
// Shell extension. It is a plain events.sock subscriber — the daemon knows
// nothing about it, and nothing in cmux core depends on D-Bus.
package bridge

import (
	"encoding/json"
	"sort"

	"github.com/hjfitz/cmux/internal/events"
)

// state is the bridge's reduction of the event stream.
type state struct {
	connected bool
	instances map[string]events.Instance
}

func newState() *state {
	return &state{instances: make(map[string]events.Instance)}
}

// apply folds one event in. Every instance-scoped event carries the full
// instance snapshot, so reduction is a plain upsert.
func (s *state) apply(ev events.Event) {
	switch ev.Event {
	case events.EvSnapshot:
		s.instances = make(map[string]events.Instance)
		if data, ok := snapshotData(ev); ok {
			for _, i := range data.Instances {
				s.instances[i.ID] = i
			}
		}
		s.connected = true
	case events.EvRemoved:
		if ev.Instance != nil {
			delete(s.instances, ev.Instance.ID)
		}
	case events.EvHeartbeat:
		// nothing to fold
	case events.EvShutdown:
		s.disconnect()
	default:
		if ev.Instance != nil {
			s.instances[ev.Instance.ID] = *ev.Instance
		}
	}
}

func (s *state) disconnect() {
	s.connected = false
	s.instances = make(map[string]events.Instance)
}

// counts summarises the instance set for the top-bar label.
type counts struct {
	Running uint32
	Waiting uint32
	Idle    uint32
	Total   uint32
}

func (s *state) counts() counts {
	var c counts
	for _, i := range s.instances {
		c.Total++
		switch i.Status {
		case events.StatusBusy, events.StatusStarting:
			c.Running++
		case events.StatusWaitingInput:
			c.Waiting++
		case events.StatusIdle:
			c.Idle++
		}
	}
	return c
}

// instancesJSON renders the instance list (stable order) for the extension.
func (s *state) instancesJSON() string {
	list := make([]events.Instance, 0, len(s.instances))
	for _, i := range s.instances {
		list = append(list, i)
	}
	sort.Slice(list, func(a, b int) bool { return list[a].StartedAt.Before(list[b].StartedAt) })
	b, err := json.Marshal(list)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// snapshotData recovers SnapshotData whether the event was produced locally
// (typed) or decoded from the wire (map).
func snapshotData(ev events.Event) (events.SnapshotData, bool) {
	if data, ok := ev.Data.(events.SnapshotData); ok {
		return data, true
	}
	raw, err := json.Marshal(ev.Data)
	if err != nil {
		return events.SnapshotData{}, false
	}
	var data events.SnapshotData
	if err := json.Unmarshal(raw, &data); err != nil {
		return events.SnapshotData{}, false
	}
	return data, true
}
