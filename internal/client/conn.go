// Package client is the thin socket client used by CLI commands and the
// attach loop.
package client

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/hjfitz/cmux/internal/paths"
	"github.com/hjfitz/cmux/internal/proto"
)

type Conn struct {
	nc net.Conn
	r  *bufio.Reader

	wmu sync.Mutex // frames may be written from stdin pump + resize handler
}

// Dial connects and completes the hello handshake.
func Dial(runtimeDir, version string) (*Conn, error) {
	nc, err := net.DialTimeout("unix", paths.SocketPath(runtimeDir), 2*time.Second)
	if err != nil {
		return nil, err
	}
	c := &Conn{nc: nc, r: bufio.NewReaderSize(nc, 64*1024)}
	if err := c.WriteJSON(proto.THello, proto.Hello{Proto: proto.Version, Version: version}); err != nil {
		c.Close()
		return nil, err
	}
	t, payload, err := c.ReadFrame()
	if err != nil {
		c.Close()
		return nil, fmt.Errorf("handshake: %w", err)
	}
	if t == proto.TError {
		c.Close()
		return nil, errorFrame(payload)
	}
	if t != proto.THelloAck {
		c.Close()
		return nil, fmt.Errorf("handshake: unexpected frame %s", t)
	}
	return c, nil
}

func (c *Conn) Close() { _ = c.nc.Close() }

// SetReadDeadline bounds subsequent ReadFrame calls.
func (c *Conn) SetReadDeadline(t time.Time) error { return c.nc.SetReadDeadline(t) }

func (c *Conn) WriteJSON(t proto.FrameType, v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.WriteRaw(t, payload)
}

func (c *Conn) WriteRaw(t proto.FrameType, payload []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return proto.WriteFrame(c.nc, t, payload)
}

func (c *Conn) ReadFrame() (proto.FrameType, []byte, error) {
	return proto.ReadFrame(c.r)
}

// Request writes a JSON frame and decodes the next frame into out, which
// must be of the expected response type.
func (c *Conn) Request(reqT proto.FrameType, req any, respT proto.FrameType, out any) error {
	if err := c.WriteJSON(reqT, req); err != nil {
		return err
	}
	t, payload, err := c.ReadFrame()
	if err != nil {
		return err
	}
	if t == proto.TError {
		return errorFrame(payload)
	}
	if t != respT {
		return fmt.Errorf("expected %s, got %s", respT, t)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(payload, out)
}

func errorFrame(payload []byte) error {
	var e proto.ErrorMsg
	if json.Unmarshal(payload, &e) == nil && e.Msg != "" {
		return fmt.Errorf("daemon: %s", e.Msg)
	}
	return fmt.Errorf("daemon error")
}
