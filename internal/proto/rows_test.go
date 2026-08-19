package proto

import (
	"bytes"
	"errors"
	"testing"
)

func TestRowsRoundTrip(t *testing.T) {
	in := []RowData{
		{Y: 0, Data: []byte("\x1b[mhello")},
		{Y: 42, Data: nil},
		{Y: 3, Data: []byte{0x00, 0xff}},
	}
	out, err := DecodeRows(EncodeRows(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(in) {
		t.Fatalf("got %d rows, want %d", len(out), len(in))
	}
	for i := range in {
		if out[i].Y != in[i].Y || !bytes.Equal(out[i].Data, in[i].Data) {
			t.Fatalf("row %d = %+v, want %+v", i, out[i], in[i])
		}
	}
}

func TestDecodeRowsEmptyPayload(t *testing.T) {
	rows, err := DecodeRows(nil)
	if err != nil || len(rows) != 0 {
		t.Fatalf("got (%v, %v), want empty ok", rows, err)
	}
}

func TestDecodeRowsTornHeaderRejected(t *testing.T) {
	payload := EncodeRows([]RowData{{Y: 1, Data: []byte("abc")}})
	if _, err := DecodeRows(payload[:len(payload)-1]); !errors.Is(err, ErrMalformedRows) {
		t.Fatalf("got %v, want ErrMalformedRows", err)
	}
}

func TestPreviewRoundTrip(t *testing.T) {
	header := []byte(`{"id":"abc","cols":80,"rows":2}`)
	rows := []RowData{{Y: 0, Data: []byte("top")}, {Y: 1, Data: []byte("bottom")}}
	h, r, err := DecodePreview(EncodePreview(header, rows))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(h, header) || len(r) != 2 || !bytes.Equal(r[1].Data, []byte("bottom")) {
		t.Fatalf("got header %q rows %+v", h, r)
	}
}

func TestDecodePreviewTornHeaderRejected(t *testing.T) {
	full := EncodePreview([]byte("headerheader"), nil)
	if _, _, err := DecodePreview(full[:5]); !errors.Is(err, ErrMalformedRows) {
		t.Fatalf("got %v, want ErrMalformedRows", err)
	}
}

func TestDecodeRowsLengthBombRejected(t *testing.T) {
	payload := []byte{0x00, 0x01, 0xff, 0xff, 0xff, 0xff, 'x'}
	if _, err := DecodeRows(payload); !errors.Is(err, ErrMalformedRows) {
		t.Fatalf("got %v, want ErrMalformedRows", err)
	}
}
