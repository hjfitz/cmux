package proto

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	cases := []struct {
		name    string
		typ     FrameType
		payload []byte
	}{
		{"empty payload", TListReq, nil},
		{"json payload", THello, []byte(`{"proto":1}`)},
		{"binary payload", TInput, []byte{0x00, 0x01, 0x1b, 0xff}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := WriteFrame(&buf, tc.typ, tc.payload); err != nil {
				t.Fatalf("write: %v", err)
			}
			typ, payload, err := ReadFrame(&buf)
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			if typ != tc.typ || !bytes.Equal(payload, tc.payload) {
				t.Fatalf("got (%v, %q), want (%v, %q)", typ, payload, tc.typ, tc.payload)
			}
		})
	}
}

func TestWriteFrameRejectsOversizedPayload(t *testing.T) {
	err := WriteFrame(io.Discard, TInput, make([]byte, MaxFrameLen+1))
	if !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("got %v, want ErrFrameTooLarge", err)
	}
}

func TestReadFrameRejectsOversizedLength(t *testing.T) {
	hdr := make([]byte, 5)
	binary.BigEndian.PutUint32(hdr, MaxFrameLen+1)
	_, _, err := ReadFrame(bytes.NewReader(hdr))
	if !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("got %v, want ErrFrameTooLarge", err)
	}
}

func TestReadFrameTruncatedPayloadErrors(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteFrame(&buf, TInput, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	truncated := buf.Bytes()[:buf.Len()-2]
	_, _, err := ReadFrame(bytes.NewReader(truncated))
	if err == nil {
		t.Fatal("expected error for truncated payload")
	}
}

func FuzzReadFrame(f *testing.F) {
	var seed bytes.Buffer
	_ = WriteFrame(&seed, THello, []byte(`{"proto":1}`))
	f.Add(seed.Bytes())
	f.Add([]byte{0xff, 0xff, 0xff, 0xff, 0x01})
	f.Fuzz(func(t *testing.T, data []byte) {
		// Must never panic or over-allocate, whatever the bytes.
		_, _, _ = ReadFrame(bytes.NewReader(data))
	})
}
