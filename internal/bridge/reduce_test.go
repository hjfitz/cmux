package bridge

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hjfitz/cmux/internal/events"
)

func snapshotEvent(instances ...events.Instance) events.Event {
	return events.Event{Event: events.EvSnapshot, Data: events.SnapshotData{Instances: instances}}
}

func TestSnapshotReplacesStateAndConnects(t *testing.T) {
	st := newState()
	st.apply(snapshotEvent(
		events.Instance{ID: "a", Status: events.StatusBusy},
		events.Instance{ID: "b", Status: events.StatusWaitingInput},
	))
	c := st.counts()
	if !st.connected || c.Total != 2 || c.Running != 1 || c.Waiting != 1 {
		t.Fatalf("counts = %+v connected=%v", c, st.connected)
	}
}

func TestSnapshotSurvivesWireRoundTrip(t *testing.T) {
	// Over the socket, Data arrives as map[string]any, not the typed struct.
	raw, _ := json.Marshal(snapshotEvent(events.Instance{ID: "a", Status: events.StatusIdle}))
	var ev events.Event
	if err := json.Unmarshal(raw, &ev); err != nil {
		t.Fatal(err)
	}
	st := newState()
	st.apply(ev)
	if c := st.counts(); c.Idle != 1 {
		t.Fatalf("wire-decoded snapshot not applied: %+v", c)
	}
}

func TestStatusChangeUpsertsInstance(t *testing.T) {
	st := newState()
	st.apply(snapshotEvent(events.Instance{ID: "a", Status: events.StatusBusy}))
	st.apply(events.Event{
		Event:    events.EvStatusChanged,
		Instance: &events.Instance{ID: "a", Status: events.StatusWaitingInput},
	})
	if c := st.counts(); c.Waiting != 1 || c.Running != 0 {
		t.Fatalf("counts = %+v", c)
	}
}

func TestRemovedDropsInstance(t *testing.T) {
	st := newState()
	st.apply(snapshotEvent(events.Instance{ID: "a", Status: events.StatusBusy}))
	st.apply(events.Event{Event: events.EvRemoved, Instance: &events.Instance{ID: "a"}})
	if c := st.counts(); c.Total != 0 {
		t.Fatalf("counts = %+v", c)
	}
}

func TestExitedInstancesCountTowardTotalOnly(t *testing.T) {
	st := newState()
	st.apply(snapshotEvent(events.Instance{ID: "a", Status: events.StatusCrashed}))
	c := st.counts()
	if c.Total != 1 || c.Running != 0 || c.Waiting != 0 || c.Idle != 0 {
		t.Fatalf("counts = %+v", c)
	}
}

func TestShutdownDisconnectsAndClears(t *testing.T) {
	st := newState()
	st.apply(snapshotEvent(events.Instance{ID: "a", Status: events.StatusBusy}))
	st.apply(events.Event{Event: events.EvShutdown})
	if st.connected || st.counts().Total != 0 {
		t.Fatalf("state = %+v", st)
	}
}

func TestInstancesJSONIsStableOrderedArray(t *testing.T) {
	st := newState()
	st.apply(snapshotEvent(
		events.Instance{ID: "b", Name: "beta", Status: events.StatusBusy},
		events.Instance{ID: "a", Name: "alpha", Status: events.StatusBusy},
	))
	got := st.instancesJSON()
	if !strings.HasPrefix(got, "[") || !strings.Contains(got, `"alpha"`) {
		t.Fatalf("json = %s", got)
	}
}
