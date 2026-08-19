// Package proto defines the wire protocol spoken on cmux.sock: framed
// messages with JSON control payloads and raw binary payloads on the two hot
// paths (keyboard input and terminal output).
package proto

// Version is the protocol major version exchanged in the hello handshake.
// Unknown-field-tolerant JSON handles additive change; Version only moves for
// breaking change.
const Version = 1

// MaxFrameLen bounds a frame payload so a corrupt or hostile length prefix
// cannot make the reader allocate unbounded memory.
const MaxFrameLen = 4 << 20

type FrameType uint8

const (
	THello FrameType = iota + 1
	THelloAck
	TNewReq
	TNewResp
	TListReq
	TListResp
	TKillReq
	TKillResp
	TKillServerReq
	TKillServerResp
	TAttach
	TDetach
	TBye
	TFocus
	TResize
	TInput    // raw bytes: client keystrokes, verbatim
	TPassthru // raw bytes: PTY output, verbatim (raw attach mode)
	TSnapshot
	TRow // raw bytes: uint16 BE row index + rendered ANSI row
	TCursor
	TState
	TError
	// Append new types only — the numbering is the wire contract.
	TRenameReq
	TRenameResp
	TRows       // raw bytes: repeated [uint16 BE row][uint32 BE len][ANSI row]
	TPreviewReq // JSON PreviewReq: hover-preview a window (empty target clears)
	TPreview    // binary: uint16 BE header len + JSON Snapshot header + rows blob
	TLayoutOp   // JSON LayoutOp: split / focus_dir / resize / zoom
	TLayout     // JSON Layout: the focused window's tiles + dividers
	TTile       // binary: uint16 BE header len + JSON TileHdr + rows blob
	TRestoreReq
	TRestoreResp
	TScrollOp // JSON ScrollOp: move the focused pane's scrollback view
)

func (t FrameType) String() string {
	names := map[FrameType]string{
		THello: "hello", THelloAck: "hello_ack",
		TNewReq: "new_req", TNewResp: "new_resp",
		TListReq: "list_req", TListResp: "list_resp",
		TKillReq: "kill_req", TKillResp: "kill_resp",
		TKillServerReq: "kill_server_req", TKillServerResp: "kill_server_resp",
		TAttach: "attach", TDetach: "detach", TBye: "bye",
		TFocus: "focus", TResize: "resize",
		TInput: "input", TPassthru: "passthru",
		TSnapshot: "snapshot", TRow: "row", TCursor: "cursor",
		TState: "state", TError: "error",
		TRenameReq: "rename_req", TRenameResp: "rename_resp",
		TRows: "rows", TPreviewReq: "preview_req", TPreview: "preview",
		TLayoutOp: "layout_op", TLayout: "layout", TTile: "tile",
		TRestoreReq: "restore_req", TRestoreResp: "restore_resp",
		TScrollOp: "scroll_op",
	}
	if n, ok := names[t]; ok {
		return n
	}
	return "unknown"
}
