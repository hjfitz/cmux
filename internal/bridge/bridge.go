package bridge

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math/rand"
	"net"
	"time"

	"github.com/hjfitz/cmux/internal/events"
	"github.com/hjfitz/cmux/internal/paths"
)

const (
	backoffMin = 250 * time.Millisecond
	backoffMax = 5 * time.Second
)

// Run connects the session D-Bus export to the daemon's events.sock and
// blocks forever, reconnecting with backoff whenever the daemon goes away.
func Run(version string, logf func(string, ...any)) error {
	runtimeDir, err := paths.RuntimeDir()
	if err != nil {
		return err
	}
	exp, err := exportDBus(logf)
	if err != nil {
		return err
	}
	if exp == nil {
		return nil // another bridge owns the name; nothing to do
	}
	defer exp.close()
	logf("bridge up on %s, watching %s", busName, paths.EventsSocketPath(runtimeDir))

	st := newState()
	backoff := backoffMin
	for {
		err := streamOnce(runtimeDir, st, exp)
		st.disconnect()
		exp.publish(st)
		if err != nil {
			logf("daemon stream: %v (retrying)", err)
		}
		jitter := time.Duration(rand.Int63n(int64(backoff) / 2))
		time.Sleep(backoff/2 + jitter)
		if backoff < backoffMax {
			backoff *= 2
		} else {
			backoff = backoffMax
		}
	}
}

// streamOnce subscribes and folds events until the connection dies. A
// successful subscribe resets the caller's backoff via the snapshot publish.
func streamOnce(runtimeDir string, st *state, exp *export) error {
	nc, err := net.DialTimeout("unix", paths.EventsSocketPath(runtimeDir), 2*time.Second)
	if err != nil {
		return err
	}
	defer func() { _ = nc.Close() }()
	if _, err := fmt.Fprintf(nc, `{"v":%d,"op":"subscribe"}`+"\n", events.V); err != nil {
		return err
	}

	sc := bufio.NewScanner(nc)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		var ev events.Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			continue
		}
		st.apply(ev)
		exp.publish(st)
		if ev.Event == events.EvShutdown {
			return nil
		}
	}
	return sc.Err()
}
