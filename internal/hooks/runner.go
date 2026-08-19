package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/hjfitz/cmux/internal/events"
)

const maxConcurrent = 8

// Runner turns matching events into hook executions, applying per-
// (hook, instance) debounce and cooldown.
type Runner struct {
	logf func(format string, args ...any)
	sem  chan struct{}

	mu       sync.Mutex
	hooks    []Hook
	pending  map[string]*pendingFire
	lastFire map[string]time.Time
}

type pendingFire struct {
	timer *time.Timer
	ev    events.Event // latest matching payload; fired when the timer lands
}

func NewRunner(cfg Config, logf func(string, ...any)) *Runner {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Runner{
		logf:     logf,
		sem:      make(chan struct{}, maxConcurrent),
		hooks:    cfg.Hooks,
		pending:  make(map[string]*pendingFire),
		lastFire: make(map[string]time.Time),
	}
}

// Reload swaps the hook set; pending debounces are dropped.
func (r *Runner) Reload(cfg Config) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for key, p := range r.pending {
		p.timer.Stop()
		delete(r.pending, key)
	}
	r.hooks = cfg.Hooks
}

// Handle processes one event. Non-blocking: execution happens on background
// goroutines bounded by the concurrency cap.
func (r *Runner) Handle(ev events.Event) {
	instID := ""
	if ev.Instance != nil {
		instID = ev.Instance.ID
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.hooks {
		h := &r.hooks[i]
		key := h.Name + "|" + instID
		if !h.matches(ev) {
			// An instance whose state moved on no longer deserves the
			// pending alert: cancel-on-unmatch kills flapping.
			if p, ok := r.pending[key]; ok && instID != "" {
				p.timer.Stop()
				delete(r.pending, key)
			}
			continue
		}
		if last, ok := r.lastFire[key]; ok && time.Since(last) < h.Cooldown.Get() {
			continue
		}
		if h.Debounce.Get() <= 0 {
			r.lastFire[key] = time.Now()
			go r.exec(*h, ev)
			continue
		}
		if p, ok := r.pending[key]; ok {
			p.ev = ev // keep the latest payload
			continue
		}
		p := &pendingFire{ev: ev}
		hook := *h
		p.timer = time.AfterFunc(h.Debounce.Get(), func() { r.firePending(hook, key) })
		r.pending[key] = p
	}
}

func (r *Runner) firePending(h Hook, key string) {
	r.mu.Lock()
	p, ok := r.pending[key]
	if !ok {
		r.mu.Unlock()
		return
	}
	delete(r.pending, key)
	r.lastFire[key] = time.Now()
	ev := p.ev
	r.mu.Unlock()
	r.exec(h, ev)
}

func (r *Runner) exec(h Hook, ev events.Event) {
	r.sem <- struct{}{}
	defer func() { <-r.sem }()

	env := hookEnv(ev)
	argv := make([]string, len(h.Command))
	for i, a := range h.Command {
		argv[i] = expand(a, env)
	}

	ctx, cancel := context.WithTimeout(context.Background(), h.Timeout.Get())
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), envList(env)...)
	if ev.Instance != nil && ev.Instance.Cwd != "" {
		cmd.Dir = ev.Instance.Cwd
	}
	if payload, err := json.Marshal(ev); err == nil {
		cmd.Stdin = bytes.NewReader(payload)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 300 {
			msg = msg[:300]
		}
		r.logf("hook %s: %v %s", h.Name, err, msg)
	}
}

// hookEnv builds the CMUX_* variables for one event.
func hookEnv(ev events.Event) map[string]string {
	env := map[string]string{
		"CMUX_EVENT": ev.Event,
		"CMUX_SEQ":   fmt.Sprintf("%d", ev.Seq),
	}
	if i := ev.Instance; i != nil {
		env["CMUX_INSTANCE_ID"] = i.ID
		env["CMUX_INSTANCE_NAME"] = i.Name
		env["CMUX_CWD"] = i.Cwd
		env["CMUX_STATUS"] = i.Status
		env["CMUX_WAITING_FOR"] = i.WaitingFor
		if i.Exit != nil {
			env["CMUX_EXIT_CODE"] = fmt.Sprintf("%d", i.Exit.Code)
		}
	}
	if data, ok := ev.Data.(events.StatusChangedData); ok {
		env["CMUX_FROM"] = data.From
		env["CMUX_STATUS"] = data.To
		if data.WaitingFor != "" {
			env["CMUX_WAITING_FOR"] = data.WaitingFor
		}
	}
	if data, ok := ev.Data.(events.UsageThresholdData); ok {
		env["CMUX_METER"] = data.Meter
		env["CMUX_PCT"] = fmt.Sprintf("%.0f", data.Pct)
		env["CMUX_THRESHOLD"] = fmt.Sprintf("%d", data.Threshold)
	}
	return env
}

// expand substitutes ${CMUX_*} placeholders only, exactly and literally —
// no shell is involved and nothing else in the argument is rewritten, so
// hostile instance names cannot inject anything.
func expand(arg string, env map[string]string) string {
	for k, v := range env {
		arg = strings.ReplaceAll(arg, "${"+k+"}", v)
	}
	return arg
}

func envList(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}
