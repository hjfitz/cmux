package daemon

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net"
	"os"
	"time"

	"github.com/hjfitz/cmux/internal/events"
)

// events.sock speaks plain JSON-lines so a plugin in any language — or socat
// in a pinch — can consume it without the binary framing of the client
// protocol. Verbs: {"v":1,"op":"state"} and {"v":1,"op":"subscribe"}.

func (s *Server) serveEvents() {
	for {
		nc, err := s.eventsLn.Accept()
		if err != nil {
			return
		}
		conn := nc
		go s.guard("events-conn", func() { s.handleEventsConn(conn) })
	}
}

type eventsReq struct {
	V  int    `json:"v"`
	Op string `json:"op"`
}

type eventsResp struct {
	V     int    `json:"v"`
	Op    string `json:"op"`
	OK    bool   `json:"ok"`
	Data  any    `json:"data,omitempty"`
	Error string `json:"error,omitempty"`
}

func (s *Server) handleEventsConn(nc net.Conn) {
	defer func() { _ = nc.Close() }()
	enc := json.NewEncoder(nc) // Encode terminates each value with '\n'
	sc := bufio.NewScanner(nc)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)

	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var req eventsReq
		if err := json.Unmarshal(line, &req); err != nil {
			_ = enc.Encode(eventsResp{V: events.V, OK: false, Error: "bad request"})
			continue
		}
		switch req.Op {
		case "state":
			s.mu.Lock()
			data := events.SnapshotData{Instances: s.eventInstancesLocked(), Daemon: s.daemonInfo()}
			s.mu.Unlock()
			if enc.Encode(eventsResp{V: events.V, Op: "state", OK: true, Data: data}) != nil {
				return
			}
		case "subscribe":
			s.streamEvents(nc, enc)
			return
		default:
			_ = enc.Encode(eventsResp{V: events.V, Op: req.Op, OK: false, Error: "unknown op"})
		}
	}
}

func (s *Server) daemonInfo() events.DaemonInfo {
	return events.DaemonInfo{Version: s.version, Pid: os.Getpid(), StartedAt: s.startedAt}
}

func (s *Server) streamEvents(nc net.Conn, enc *json.Encoder) {
	sub := s.bus.Subscribe(256)
	defer sub.Close()

	s.mu.Lock()
	snapshot := events.Event{
		V:     events.V,
		Seq:   s.bus.NextSeq(),
		TS:    time.Now().UTC(),
		Event: events.EvSnapshot,
		Data:  events.SnapshotData{Instances: s.eventInstancesLocked(), Daemon: s.daemonInfo()},
	}
	s.mu.Unlock()
	if enc.Encode(snapshot) != nil {
		return
	}

	hb := time.NewTicker(heartbeatInterval)
	defer hb.Stop()
	for {
		select {
		case ev, ok := <-sub.C:
			if !ok {
				return // bus closed: daemon shutting down (shutdown event already queued)
			}
			if enc.Encode(ev) != nil {
				return
			}
		case <-hb.C:
			ev := events.Event{V: events.V, Seq: s.bus.NextSeq(), TS: time.Now().UTC(), Event: events.EvHeartbeat}
			if enc.Encode(ev) != nil {
				return
			}
		case <-s.done:
			return
		}
	}
}
