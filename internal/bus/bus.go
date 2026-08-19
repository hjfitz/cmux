// Package bus fans daemon events out to subscribers (the events.sock
// listener and the in-daemon hooks runner). Publishing never blocks: a
// subscriber that falls behind loses events rather than stalling the daemon —
// the seq field lets it detect the gap.
package bus

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/hjfitz/cmux/internal/events"
)

type Sub struct {
	C   chan events.Event
	bus *Bus
}

func (s *Sub) Close() {
	s.bus.mu.Lock()
	defer s.bus.mu.Unlock()
	if _, ok := s.bus.subs[s]; ok {
		delete(s.bus.subs, s)
		close(s.C)
	}
}

type Bus struct {
	seq atomic.Uint64

	mu     sync.Mutex
	subs   map[*Sub]struct{}
	closed bool
}

func New() *Bus {
	return &Bus{subs: make(map[*Sub]struct{})}
}

func (b *Bus) Subscribe(buffer int) *Sub {
	if buffer <= 0 {
		buffer = 64
	}
	s := &Sub{C: make(chan events.Event, buffer), bus: b}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		close(s.C)
		return s
	}
	b.subs[s] = struct{}{}
	return s
}

// Publish stamps and delivers an event; slow subscribers are skipped.
func (b *Bus) Publish(event string, inst *events.Instance, data any) events.Event {
	ev := events.Event{
		V:        events.V,
		Seq:      b.seq.Add(1),
		TS:       time.Now().UTC(),
		Event:    event,
		Instance: inst,
		Data:     data,
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ev
	}
	for s := range b.subs {
		select {
		case s.C <- ev:
		default:
		}
	}
	return ev
}

// NextSeq stamps an event without publishing (per-connection events like the
// subscribe-time snapshot and heartbeats share the same sequence).
func (b *Bus) NextSeq() uint64 { return b.seq.Add(1) }

// Close publishes nothing further and closes all subscriber channels.
func (b *Bus) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for s := range b.subs {
		delete(b.subs, s)
		close(s.C)
	}
}
