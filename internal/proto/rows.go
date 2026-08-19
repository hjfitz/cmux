package proto

import (
	"encoding/binary"
	"errors"
)

// RowData is one rendered terminal row inside a rows frame.
type RowData struct {
	Y    int
	Data []byte
}

var ErrMalformedRows = errors.New("proto: malformed rows payload")

// EncodeRows packs rows as repeated [uint16 BE y][uint32 BE len][bytes].
// One rows frame per flush keeps the client at one render per flush instead
// of one per row.
func EncodeRows(rows []RowData) []byte {
	size := 0
	for _, r := range rows {
		size += 6 + len(r.Data)
	}
	out := make([]byte, 0, size)
	for _, r := range rows {
		var hdr [6]byte
		binary.BigEndian.PutUint16(hdr[0:2], uint16(r.Y))
		binary.BigEndian.PutUint32(hdr[2:6], uint32(len(r.Data)))
		out = append(out, hdr[:]...)
		out = append(out, r.Data...)
	}
	return out
}

// EncodePreview packs one self-contained preview frame: a JSON Snapshot
// header (length-prefixed) followed by a rows blob. Self-contained so
// preview traffic can never interleave with the focused pane's frames.
func EncodePreview(header []byte, rows []RowData) []byte {
	body := EncodeRows(rows)
	out := make([]byte, 0, 2+len(header)+len(body))
	var hdr [2]byte
	binary.BigEndian.PutUint16(hdr[:], uint16(len(header)))
	out = append(out, hdr[:]...)
	out = append(out, header...)
	return append(out, body...)
}

// DecodePreview splits a preview frame into its header and rows.
func DecodePreview(payload []byte) (header []byte, rows []RowData, err error) {
	if len(payload) < 2 {
		return nil, nil, ErrMalformedRows
	}
	n := int(binary.BigEndian.Uint16(payload[0:2]))
	if 2+n > len(payload) {
		return nil, nil, ErrMalformedRows
	}
	header = payload[2 : 2+n]
	rows, err = DecodeRows(payload[2+n:])
	return header, rows, err
}

// DecodeRows unpacks an EncodeRows payload.
func DecodeRows(payload []byte) ([]RowData, error) {
	var rows []RowData
	for len(payload) > 0 {
		if len(payload) < 6 {
			return nil, ErrMalformedRows
		}
		y := int(binary.BigEndian.Uint16(payload[0:2]))
		n := int(binary.BigEndian.Uint32(payload[2:6]))
		payload = payload[6:]
		if n > len(payload) {
			return nil, ErrMalformedRows
		}
		rows = append(rows, RowData{Y: y, Data: payload[:n:n]})
		payload = payload[n:]
	}
	return rows, nil
}
