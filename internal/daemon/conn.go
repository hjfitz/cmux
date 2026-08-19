package daemon

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hjfitz/cmux/internal/proto"
)

type outFrame struct {
	t       proto.FrameType
	payload []byte
}

// conn wraps one client connection. All writes flow through the out channel
// to a single writer goroutine so the daemon never blocks on a slow client.
type conn struct {
	s    *Server
	nc   net.Conn
	out  chan outFrame
	done chan struct{}
	once sync.Once

	// needsResync is set when a refreshable frame was dropped on overflow;
	// the broadcaster sends a fresh snapshot once the outbox drains.
	needsResync atomic.Bool
}

// refreshable frames describe screen/list state that a later snapshot fully
// restores, so under backlog they are dropped (staling the view briefly)
// instead of costing the client its connection.
func refreshable(t proto.FrameType) bool {
	switch t {
	case proto.TRow, proto.TRows, proto.TSnapshot, proto.TCursor, proto.TState, proto.TPreview:
		return true
	}
	return false
}

func newConn(s *Server, nc net.Conn) *conn {
	return &conn{
		s:    s,
		nc:   nc,
		out:  make(chan outFrame, 512),
		done: make(chan struct{}),
	}
}

func (c *conn) close() {
	c.once.Do(func() {
		close(c.done)
		_ = c.nc.Close()
		c.s.dropConn(c)
	})
}

// frameTypeClose is a writer-internal sentinel: flush everything queued
// before it, then close the connection.
const frameTypeClose proto.FrameType = 0

// closeAfterFlush closes the connection once already-queued frames (e.g. a
// bye) have reached the socket.
func (c *conn) closeAfterFlush() {
	select {
	case c.out <- outFrame{frameTypeClose, nil}:
	default:
		c.close()
	}
}

// send queues a frame. On overflow, refreshable frames are dropped and the
// connection marked for resync; anything else must be deliverable, so an
// overflowing client is dropped.
func (c *conn) send(t proto.FrameType, payload []byte) bool {
	select {
	case c.out <- outFrame{t, payload}:
		return true
	case <-c.done:
		return false
	default:
		if refreshable(t) {
			c.needsResync.Store(true)
			return false
		}
		c.s.logf("conn: outbox full (%s frame, %d queued), dropping client", t, len(c.out))
		c.close()
		return false
	}
}

func (c *conn) sendJSON(t proto.FrameType, v any) bool {
	payload, err := json.Marshal(v)
	if err != nil {
		c.s.logf("conn: marshal %s: %v", t, err)
		return false
	}
	return c.send(t, payload)
}

func (c *conn) sendError(msg string) {
	c.sendJSON(proto.TError, proto.ErrorMsg{Msg: msg})
}

// writeDeadline bounds one frame write: a peer that accepts nothing for this
// long is gone, and a write error beats queue-overflow heuristics.
const writeDeadline = 10 * time.Second

func (c *conn) writeLoop() {
	w := bufio.NewWriterSize(c.nc, 64*1024)
	for {
		select {
		case f := <-c.out:
			if f.t == frameTypeClose {
				_ = w.Flush()
				c.close()
				return
			}
			_ = c.nc.SetWriteDeadline(time.Now().Add(writeDeadline))
			if err := proto.WriteFrame(w, f.t, f.payload); err != nil {
				c.close()
				return
			}
			// Flush only once the queue drains so bursts coalesce.
			if len(c.out) == 0 {
				if err := w.Flush(); err != nil {
					c.close()
					return
				}
			}
		case <-c.done:
			return
		}
	}
}

func (c *conn) handle() {
	defer c.close()
	go c.writeLoop()

	_ = c.nc.SetReadDeadline(time.Now().Add(5 * time.Second))
	t, payload, err := proto.ReadFrame(c.nc)
	if err != nil || t != proto.THello {
		return
	}
	var hello proto.Hello
	if err := json.Unmarshal(payload, &hello); err != nil || hello.Proto != proto.Version {
		c.sendError("unsupported protocol version")
		return
	}
	_ = c.nc.SetReadDeadline(time.Time{})
	if !c.sendJSON(proto.THelloAck, proto.Hello{Proto: proto.Version, Version: c.s.version}) {
		return
	}

	for {
		t, payload, err := proto.ReadFrame(c.nc)
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				c.s.logf("conn: read: %v", err)
			}
			return
		}
		switch t {
		case proto.TNewReq:
			var req proto.NewReq
			_ = json.Unmarshal(payload, &req)
			c.sendJSON(proto.TNewResp, c.s.newInstance(req))
		case proto.TListReq:
			c.sendJSON(proto.TListResp, c.s.listResp())
		case proto.TKillReq:
			var req proto.KillReq
			_ = json.Unmarshal(payload, &req)
			c.sendJSON(proto.TKillResp, c.s.kill(req.Target))
		case proto.TRenameReq:
			var req proto.RenameReq
			_ = json.Unmarshal(payload, &req)
			c.sendJSON(proto.TRenameResp, c.s.rename(req.Target, req.NewName))
		case proto.TKillServerReq:
			c.sendJSON(proto.TKillServerResp, struct{}{})
			c.closeAfterFlush()
			<-c.done // ack flushed; now it is safe to tear the world down
			c.s.Shutdown()
			return
		case proto.TAttach:
			var req proto.Attach
			_ = json.Unmarshal(payload, &req)
			if err := c.s.attach(c, req); err != nil {
				c.sendError(err.Error())
				return
			}
		case proto.TFocus:
			var req proto.Focus
			_ = json.Unmarshal(payload, &req)
			if err := c.s.focus(c, req.Target); err != nil {
				c.sendError(err.Error())
			}
		case proto.TResize:
			var req proto.Resize
			_ = json.Unmarshal(payload, &req)
			c.s.resize(c, req)
		case proto.TPreviewReq:
			var req proto.PreviewReq
			_ = json.Unmarshal(payload, &req)
			c.s.setPreview(c, req.Target)
		case proto.TLayoutOp:
			var op proto.LayoutOp
			_ = json.Unmarshal(payload, &op)
			if err := c.s.layoutOp(c, op); err != nil {
				c.sendError(err.Error())
			}
		case proto.TScrollOp:
			var op proto.ScrollOp
			_ = json.Unmarshal(payload, &op)
			if err := c.s.scrollOp(c, op); err != nil {
				c.sendError(err.Error())
			}
		case proto.TRestoreReq:
			c.sendJSON(proto.TRestoreResp, c.s.restore())
		case proto.TInput:
			c.s.input(c, payload)
		case proto.TDetach:
			return
		default:
			c.s.logf("conn: unhandled frame type %s", t)
		}
	}
}
