package cli

import (
	"bytes"
	"testing"
)

func TestPrefixScannerPassesPlainBytesThrough(t *testing.T) {
	var s prefixScanner
	out, action := s.process([]byte("hello \x1b[A world"))
	if action != actionNone || !bytes.Equal(out, []byte("hello \x1b[A world")) {
		t.Fatalf("got (%q, %v)", out, action)
	}
}

func TestPrefixScannerDetachCommand(t *testing.T) {
	var s prefixScanner
	out, action := s.process([]byte("ab\x01d"))
	if action != actionDetach {
		t.Fatalf("got action %v, want detach", action)
	}
	if !bytes.Equal(out, []byte("ab")) {
		t.Fatalf("bytes before detach should pass through, got %q", out)
	}
}

func TestPrefixScannerDoublePrefixSendsLiteral(t *testing.T) {
	var s prefixScanner
	out, action := s.process([]byte("\x01\x01x"))
	if action != actionNone || !bytes.Equal(out, []byte("\x01x")) {
		t.Fatalf("got (%q, %v)", out, action)
	}
}

func TestPrefixScannerUnknownCommandIsSwallowed(t *testing.T) {
	var s prefixScanner
	out, action := s.process([]byte("a\x01zb"))
	if action != actionNone || !bytes.Equal(out, []byte("ab")) {
		t.Fatalf("got (%q, %v)", out, action)
	}
}

func TestPrefixScannerPendingStateSurvivesChunkBoundary(t *testing.T) {
	var s prefixScanner
	out1, action1 := s.process([]byte("x\x01"))
	if action1 != actionNone || !bytes.Equal(out1, []byte("x")) {
		t.Fatalf("first chunk: got (%q, %v)", out1, action1)
	}
	_, action2 := s.process([]byte("d"))
	if action2 != actionDetach {
		t.Fatalf("second chunk: got %v, want detach", action2)
	}
}
