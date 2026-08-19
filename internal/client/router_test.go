package client

import (
	"bytes"
	"testing"
)

type routerSink struct {
	forwarded bytes.Buffer
	events    []RouterEvent
}

func newTestRouter() (*Router, *routerSink) {
	sink := &routerSink{}
	r := NewRouter(nil,
		func(b []byte) error { sink.forwarded.Write(b); return nil },
		func(ev RouterEvent) { sink.events = append(sink.events, ev) },
	)
	return r, sink
}

func (s *routerSink) sidebarKeys() []SidebarKey {
	var out []SidebarKey
	for _, ev := range s.events {
		if ev.Sidebar != nil {
			out = append(out, *ev.Sidebar)
		}
	}
	return out
}

func (s *routerSink) lastMode() (RouterMode, bool) {
	for i := len(s.events) - 1; i >= 0; i-- {
		if s.events[i].Mode != nil {
			return *s.events[i].Mode, true
		}
	}
	return 0, false
}

func TestRouterForwardsPlainBytes(t *testing.T) {
	r, sink := newTestRouter()
	r.process([]byte("hello \x1b[A"))
	if got := sink.forwarded.String(); got != "hello \x1b[A" {
		t.Fatalf("forwarded %q", got)
	}
}

func TestRouterPrefixCommandEmitsWithoutForwarding(t *testing.T) {
	r, sink := newTestRouter()
	r.process([]byte("ab\x01dcd"))
	if len(sink.events) != 1 || sink.events[0].Command != 'd' {
		t.Fatalf("events = %+v, want one command 'd'", sink.events)
	}
	if got := sink.forwarded.String(); got != "abcd" {
		t.Fatalf("forwarded %q, want %q", got, "abcd")
	}
}

func TestRouterDoublePrefixForwardsLiteral(t *testing.T) {
	r, sink := newTestRouter()
	r.process([]byte("\x01\x01"))
	if got := sink.forwarded.String(); got != "\x01" {
		t.Fatalf("forwarded %q, want literal prefix", got)
	}
}

func TestRouterPrefixSEntersSidebarMode(t *testing.T) {
	r, sink := newTestRouter()
	r.process([]byte("\x01s"))
	mode, ok := sink.lastMode()
	if !ok || mode != ModeSidebar {
		t.Fatalf("events = %+v, want sidebar mode change", sink.events)
	}
}

func TestRouterSidebarKeysAreDecodedNotForwarded(t *testing.T) {
	r, sink := newTestRouter()
	r.process([]byte("\x01s"))
	r.process([]byte("j"))      // plain rune now — semantics live in the model
	r.process([]byte("\x1b[B")) // down arrow
	r.process([]byte{0x7f})     // backspace
	keys := sink.sidebarKeys()
	want := []SidebarKey{KeyRune, KeyDown, KeyBackspace}
	if len(keys) != len(want) {
		t.Fatalf("keys = %v, want %v", keys, want)
	}
	for i := range want {
		if keys[i] != want[i] {
			t.Fatalf("keys = %v, want %v", keys, want)
		}
	}
	if sink.forwarded.Len() != 0 {
		t.Fatalf("sidebar keys must not reach the PTY, forwarded %q", sink.forwarded.String())
	}
}

func TestRouterSidebarRunesCarryTheCharacter(t *testing.T) {
	r, sink := newTestRouter()
	r.process([]byte("\x01s"))
	r.process([]byte("q")) // q is an ordinary rune to the router (rename typing)
	last := sink.events[len(sink.events)-1]
	if last.Sidebar == nil || *last.Sidebar != KeyRune || last.Rune != 'q' {
		t.Fatalf("event = %+v, want KeyRune 'q'", last)
	}
}

func TestRouterEnterDoesNotSelfExitSidebar(t *testing.T) {
	r, sink := newTestRouter()
	r.process([]byte("\x01s"))
	r.process([]byte("\r"))
	r.process([]byte("x")) // still sidebar: decoded, not forwarded
	if sink.forwarded.Len() != 0 {
		t.Fatalf("router left sidebar mode on its own, forwarded %q", sink.forwarded.String())
	}
}

func TestRouterSetModeResumesForwarding(t *testing.T) {
	r, sink := newTestRouter()
	r.process([]byte("\x01s"))
	r.SetMode(ModePassthrough) // the model's decision
	r.process([]byte("after"))
	mode, ok := sink.lastMode()
	if !ok || mode != ModePassthrough {
		t.Fatalf("mode = %v, want passthrough event from SetMode", mode)
	}
	if got := sink.forwarded.String(); got != "after" {
		t.Fatalf("forwarded %q, want %q", got, "after")
	}
}

func TestRouterSetModeQuietSwitchesWithoutEmitting(t *testing.T) {
	r, sink := newTestRouter()
	r.process([]byte("\x01s"))
	events := len(sink.events)
	r.SetModeQuiet(ModePassthrough) // the model's in-Update path: no emit
	if len(sink.events) != events {
		t.Fatalf("quiet mode switch emitted %d event(s)", len(sink.events)-events)
	}
	r.process([]byte("after"))
	if got := sink.forwarded.String(); got != "after" {
		t.Fatalf("forwarded %q, want %q", got, "after")
	}
}

func TestRouterBareEscAtChunkEndEmitsEsc(t *testing.T) {
	r, sink := newTestRouter()
	r.process([]byte("\x01s"))
	r.process([]byte("\x1b")) // whole chunk = a real Esc keypress
	keys := sink.sidebarKeys()
	if len(keys) != 1 || keys[0] != KeyEsc {
		t.Fatalf("keys = %v, want [KeyEsc]", keys)
	}
}

func TestRouterCsiSequenceSplitMidChunk(t *testing.T) {
	r, sink := newTestRouter()
	r.process([]byte("\x01s"))
	r.process([]byte("\x1b[")) // ESC mid-chunk (not last byte) starts a sequence
	r.process([]byte("A"))     // final byte arrives in the next chunk
	keys := sink.sidebarKeys()
	if len(keys) != 1 || keys[0] != KeyUp {
		t.Fatalf("keys = %v, want [KeyUp]", keys)
	}
}

func TestRouterPrefixBracketEntersScrollMode(t *testing.T) {
	r, sink := newTestRouter()
	r.process([]byte("\x01["))
	mode, ok := sink.lastMode()
	if !ok || mode != ModeScroll {
		t.Fatalf("events = %+v, want scroll mode change", sink.events)
	}
}

func TestRouterDecodesPageAndHalfPageKeys(t *testing.T) {
	r, sink := newTestRouter()
	r.process([]byte("\x01["))
	r.process([]byte("\x1b[5~"))
	r.process([]byte("\x1b[6~"))
	r.process([]byte{0x15}) // C-u
	r.process([]byte{0x04}) // C-d
	keys := sink.sidebarKeys()
	want := []SidebarKey{KeyPgUp, KeyPgDn, KeyCtrlU, KeyCtrlD}
	if len(keys) != len(want) {
		t.Fatalf("keys = %v, want %v", keys, want)
	}
	for i := range want {
		if keys[i] != want[i] {
			t.Fatalf("keys = %v, want %v", keys, want)
		}
	}
	if sink.forwarded.Len() != 0 {
		t.Fatalf("scroll keys must not reach the PTY, forwarded %q", sink.forwarded.String())
	}
}
