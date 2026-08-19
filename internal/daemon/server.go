// Package daemon implements the cmux server: it owns the hosted claude
// instances and speaks the wire protocol to attached clients.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"runtime/debug"
	"sync"
	"syscall"
	"time"

	"github.com/hjfitz/cmux/internal/bus"
	"github.com/hjfitz/cmux/internal/events"
	"github.com/hjfitz/cmux/internal/hooks"
	"github.com/hjfitz/cmux/internal/instance"
	"github.com/hjfitz/cmux/internal/paths"
	"github.com/hjfitz/cmux/internal/proto"
	"github.com/hjfitz/cmux/internal/registry"
	"github.com/hjfitz/cmux/internal/sysstat"
	"github.com/hjfitz/cmux/internal/usage"
	"github.com/hjfitz/cmux/internal/vtadapter"
)

// ErrAlreadyRunning reports that another daemon holds the lock; the caller
// should treat this as success (someone else won the boot race).
var ErrAlreadyRunning = errors.New("daemon already running")

const (
	killEscalation = 3 * time.Second

	// flushInterval coalesces damage; syncRetry/maxSyncHold bound how long a
	// DEC-2026 synchronized update may hold a flush before we ship anyway.
	flushInterval = 16 * time.Millisecond
	syncRetry     = 4 * time.Millisecond
	maxSyncHold   = 150 * time.Millisecond

	registryPollInterval = 1500 * time.Millisecond
	heartbeatInterval    = 30 * time.Second
)

type Options struct {
	RuntimeDir      string // empty = paths.RuntimeDir()
	Version         string
	ClaudeBin       string // empty = instance.DefaultBin resolution
	SessionsDir     string // Claude Code registry dir; empty = default location
	ProjectsDir     string // Claude Code transcript tree; empty = default location
	HooksConfigPath string // empty = exec hooks disabled
	StateFile       string // window/session snapshot for restore; empty = disabled
	UsageFetcher    *usage.Fetcher
	DisableUsage    bool // no usage polling at all (tests must set this)
	Logger          *log.Logger
}

type managed struct {
	inst          *instance.Instance
	killRequested bool

	// name is the live identity (inst.Name stays as the spawn-time value
	// feeding CMUX_INSTANCE); nameExplicit means the user chose it (-n or
	// rename), so registry titles must not override it. Guarded by Server.mu.
	name         string
	nameExplicit bool
	windowID     string
	args         []string // extra claude args the pane was spawned with
	shell        bool     // hosts $SHELL instead of claude

	// Claude registry enrichment + the last event-taxonomy status published
	// for this instance. Guarded by Server.mu.
	claudeStatus string
	waitingFor   string
	waitingSince time.Time // when claudeStatus last became waiting
	title        string
	sessionID    string
	claudeCwd    string // claude's own cwd view (normalized; keys transcripts)
	eventStatus  string

	// Resource + token samples from the metrics poll. Guarded by Server.mu.
	cpuPercent float64
	rssBytes   int64
	outTokens  int64
	ctxTokens  int64
	model      string

	emuMu sync.Mutex
	emu   vtadapter.Terminal

	// Scrollback view state, guarded by emuMu. scroll is how many lines up
	// the client is looking (0 = live); scrollSb is the scrollback length
	// that offset was set against, so new output can grow the offset and
	// keep the viewed content pinned, tmux-style.
	scroll   int
	scrollSb int
}

type Server struct {
	opts       Options
	version    string
	ln         net.Listener
	eventsLn   net.Listener
	lockFile   *os.File
	logger     *log.Logger
	damage     chan string
	stateDirty chan struct{}
	done       chan struct{}
	bus        *bus.Bus
	hooksRun   *hooks.Runner
	startedAt  time.Time

	mu           sync.Mutex
	instances    map[string]*managed
	order        []string
	windows      map[string]*window
	winOrder     []string
	focusedWin   string
	focusedID    string          // focused pane (input target) within focusedWin
	previewID    string          // pane whose grid feeds the hover preview
	previewToken string          // the target the client asked to preview (window id)
	visible      map[string]bool // panes tiled in the current layout
	attached     *conn
	attachMode   string
	paneCols     int
	paneRows     int
	usage        *proto.UsageInfo
	restorable   []savedWindow // previous daemon's snapshot, held for restore
	closing      bool
}

func New(opts Options) (*Server, error) {
	dir := opts.RuntimeDir
	if dir == "" {
		var err error
		if dir, err = paths.RuntimeDir(); err != nil {
			return nil, err
		}
		opts.RuntimeDir = dir
	}

	lock, err := os.OpenFile(paths.LockPath(dir), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lock.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrAlreadyRunning
		}
		return nil, fmt.Errorf("acquire daemon lock: %w", err)
	}

	// Holding the lock proves any existing socket is stale.
	sock := paths.SocketPath(dir)
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		_ = lock.Close()
		return nil, err
	}

	logger := opts.Logger
	if logger == nil {
		logger = log.New(os.Stderr, "", log.LstdFlags|log.Lmsgprefix)
	}

	eventsSock := paths.EventsSocketPath(dir)
	_ = os.Remove(eventsSock)
	eventsLn, err := net.Listen("unix", eventsSock)
	if err != nil {
		_ = ln.Close()
		_ = lock.Close()
		return nil, err
	}

	s := &Server{
		opts:       opts,
		version:    opts.Version,
		ln:         ln,
		eventsLn:   eventsLn,
		lockFile:   lock,
		logger:     logger,
		damage:     make(chan string, 1024),
		stateDirty: make(chan struct{}, 1),
		done:       make(chan struct{}),
		bus:        bus.New(),
		startedAt:  time.Now(),
		instances:  make(map[string]*managed),
		windows:    make(map[string]*window),
		visible:    make(map[string]bool),
		paneCols:   80,
		paneRows:   24,
	}

	if opts.HooksConfigPath != "" {
		cfg, warnings, err := hooks.Load(opts.HooksConfigPath)
		if err != nil {
			s.logf("hooks disabled: %v", err)
		} else {
			for _, w := range warnings {
				s.logf("hooks: %s", w)
			}
			s.hooksRun = hooks.NewRunner(cfg, s.logf)
			sub := s.bus.Subscribe(256)
			go func() {
				for ev := range sub.C {
					s.hooksRun.Handle(ev)
				}
			}()
		}
	}

	sessionsDir := opts.SessionsDir
	if sessionsDir == "" {
		sessionsDir = paths.ClaudeSessionsDir()
	}
	projectsDir := opts.ProjectsDir
	if projectsDir == "" {
		projectsDir = paths.ClaudeProjectsDir()
	}
	go s.guardLoop("registry-poller", func() {
		s.registryPoller(registry.NewReader(sessionsDir), registry.NewTailer(projectsDir), sysstat.New())
	})
	go s.guard("events-accept", s.serveEvents)
	go s.guardLoop("broadcaster", s.broadcaster)
	s.mu.Lock()
	s.restorable = loadRestorable(opts.StateFile)
	s.mu.Unlock()
	go s.guardLoop("state-saver", s.stateSaver)

	if !opts.DisableUsage && os.Getenv("CMUX_NO_USAGE") == "" {
		fetcher := opts.UsageFetcher
		if fetcher == nil {
			fetcher = usage.NewFetcher()
		}
		go s.guardLoop("usage-poller", func() { s.usagePoller(fetcher) })
	}
	return s, nil
}

// ReloadHooks re-reads the hooks config (SIGHUP handler).
func (s *Server) ReloadHooks() {
	if s.hooksRun == nil || s.opts.HooksConfigPath == "" {
		return
	}
	cfg, warnings, err := hooks.Load(s.opts.HooksConfigPath)
	if err != nil {
		s.logf("hooks reload failed, keeping previous config: %v", err)
		return
	}
	for _, w := range warnings {
		s.logf("hooks: %s", w)
	}
	s.hooksRun.Reload(cfg)
	s.logf("hooks config reloaded (%d hooks)", len(cfg.Hooks))
}

func (s *Server) logf(format string, args ...any) { s.logger.Printf(format, args...) }

func shellBin() string {
	if sh := os.Getenv("SHELL"); sh != "" {
		return sh
	}
	return "/bin/sh"
}

// guard runs fn, converting a panic into a logged stack trace: one broken
// instance or connection must never take down the daemon and every hosted
// claude with it. Reports whether fn panicked.
func (s *Server) guard(name string, fn func()) (panicked bool) {
	defer func() {
		if r := recover(); r != nil {
			panicked = true
			s.logf("PANIC in %s: %v\n%s", name, r, debug.Stack())
		}
	}()
	fn()
	return false
}

// guardLoop restarts long-lived subsystems (broadcaster, poller) after a
// panic; a normal return ends the loop.
func (s *Server) guardLoop(name string, fn func()) {
	for {
		if !s.guard(name, fn) {
			return
		}
		select {
		case <-s.done:
			return
		default:
		}
		s.logf("%s restarting after panic", name)
	}
}

// Serve accepts clients until Shutdown. It blocks.
func (s *Server) Serve() error {
	s.logf("daemon listening on %s", paths.SocketPath(s.opts.RuntimeDir))
	for {
		nc, err := s.ln.Accept()
		if err != nil {
			s.mu.Lock()
			closing := s.closing
			s.mu.Unlock()
			if closing {
				return nil
			}
			return err
		}
		cn := newConn(s, nc)
		go s.guard("conn", cn.handle)
	}
}

// Shutdown terminates all children and stops the listener.
func (s *Server) Shutdown() {
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return
	}
	s.closing = true
	ms := make([]*managed, 0, len(s.instances))
	for _, m := range s.instances {
		ms = append(ms, m)
	}
	att := s.attached
	s.mu.Unlock()

	close(s.done)

	// Stop admitting clients before the (possibly slow) child teardown.
	_ = s.ln.Close()
	_ = os.Remove(paths.SocketPath(s.opts.RuntimeDir))
	s.bus.Publish(events.EvShutdown, nil, events.ShutdownData{Reason: "shutdown"})
	s.bus.Close()
	_ = s.eventsLn.Close()
	_ = os.Remove(paths.EventsSocketPath(s.opts.RuntimeDir))

	if att != nil {
		att.sendJSON(proto.TBye, proto.Bye{Reason: "server shutting down"})
	}
	s.logf("daemon shutting down, terminating %d instance(s)", len(ms))
	for _, m := range ms {
		m.inst.Kill(killEscalation)
	}
	deadline := time.After(killEscalation + time.Second)
	for _, m := range ms {
		for {
			if st, _ := m.inst.State(); st == instance.Exited {
				break
			}
			select {
			case <-deadline:
				goto done
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
done:
	_ = s.lockFile.Close()
}

// --- instance management ----------------------------------------------------

// newInstance creates a pane wrapped in its own new window (`cmux new`).
func (s *Server) newInstance(req proto.NewReq) proto.NewResp {
	resp := s.newPane(req)
	if resp.Error != "" {
		return resp
	}
	s.mu.Lock()
	if m := s.instances[resp.ID]; m != nil {
		s.newWindowLocked(m)
	}
	s.mu.Unlock()
	s.pushState()
	return resp
}

// newPane spawns a claude process and registers it, without placing it in
// any window (splitFocused does the placing for splits).
func (s *Server) newPane(req proto.NewReq) proto.NewResp {
	s.mu.Lock()
	name := s.uniqueNameLocked(req.Name, req.Cwd, nil)
	cols, rows := s.paneCols, s.paneRows
	s.mu.Unlock()

	bin := s.opts.ClaudeBin
	status := events.StatusBusy
	if req.Shell {
		bin = shellBin()
		status = events.StatusIdle // a shell isn't "working" the way claude is
	}
	inst, err := instance.Spawn(instance.SpawnOptions{
		Name: name,
		Cwd:  req.Cwd,
		Bin:  bin,
		Args: req.Args,
		Cols: cols,
		Rows: rows,
	})
	if err != nil {
		return proto.NewResp{Error: err.Error()}
	}

	m := &managed{
		inst:         inst,
		name:         inst.Name,
		nameExplicit: req.Name != "",
		args:         req.Args,
		shell:        req.Shell,
		emu:          vtadapter.New(cols, rows),
		eventStatus:  status,
	}
	s.mu.Lock()
	s.instances[inst.ID] = m
	s.order = append(s.order, inst.ID)
	s.mu.Unlock()

	go s.guard("ptyPump "+name, func() { s.ptyPump(m) })
	go s.guard("respPump "+name, func() { s.respPump(m) })
	go s.guard("waiter "+name, func() { s.waiter(m) })
	s.logf("pane %s (%s) started in %s, pid %d", inst.Name, inst.ID, inst.Cwd, inst.Pid())
	s.emit(events.EvCreated, m, nil)
	return proto.NewResp{ID: inst.ID, Name: inst.Name}
}

// uniqueNameLocked derives a name from the request (or cwd basename) and
// suffixes it until unique among instances other than skip.
func (s *Server) uniqueNameLocked(want, cwd string, skip *managed) string {
	base := want
	if base == "" {
		if cwd == "" {
			base = "claude"
		} else {
			base = pathBase(cwd)
		}
	}
	name := base
	for n := 2; ; n++ {
		taken := false
		for _, m := range s.instances {
			if m != skip && m.name == name {
				taken = true
				break
			}
		}
		if !taken {
			return name
		}
		name = fmt.Sprintf("%s-%d", base, n)
	}
}

func pathBase(p string) string {
	for len(p) > 1 && p[len(p)-1] == '/' {
		p = p[:len(p)-1]
	}
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			return p[i+1:]
		}
	}
	return p
}

// ptyPump feeds PTY output into the instance's emulator, tees raw bytes to a
// raw-mode client, and pings the broadcaster.
func (s *Server) ptyPump(m *managed) {
	buf := make([]byte, 32*1024)
	for {
		n, err := m.inst.Ptmx().Read(buf)
		if n > 0 {
			m.emuMu.Lock()
			_, _ = m.emu.Write(buf[:n])
			m.emuMu.Unlock()

			s.mu.Lock()
			att := s.attached
			mode := s.attachMode
			focused := s.focusedID == m.inst.ID
			relevant := s.visible[m.inst.ID] || s.previewID == m.inst.ID
			s.mu.Unlock()
			if att != nil {
				switch {
				case mode == proto.AttachRender && relevant:
					select {
					case s.damage <- m.inst.ID:
					default: // coalescing makes a dropped ping harmless
					}
				case mode != proto.AttachRender && focused:
					att.send(proto.TPassthru, append([]byte(nil), buf[:n]...))
				}
			}
		}
		if err != nil {
			return
		}
	}
}

// respPump drains the emulator's query responses back into the PTY. The
// response pipe is unbuffered, so this must keep draining even if the PTY
// write side is gone, or emulator writes would block.
func (s *Server) respPump(m *managed) {
	buf := make([]byte, 4096)
	r := m.emu.Responses()
	for {
		n, err := r.Read(buf)
		if n > 0 {
			_, _ = m.inst.Ptmx().Write(buf[:n])
		}
		if err != nil {
			return
		}
	}
}

func (s *Server) waiter(m *managed) {
	inst := m.inst
	code := inst.Wait()
	inst.Close()
	s.logf("instance %s (%s) exited with code %d", inst.Name, inst.ID, code)

	final := events.StatusExited
	if code != 0 {
		final = events.StatusCrashed
	}

	s.mu.Lock()
	from := m.eventStatus
	m.eventStatus = final
	liveName := m.name
	remove := m.killRequested
	if remove {
		s.removeLocked(inst.ID)
	} else if w := s.windows[m.windowID]; w != nil && countPanes(w.root) > 1 {
		// A split pane is ephemeral, tmux-style: on exit its tile collapses
		// and the record reaps. Only a window's last pane lingers as "done".
		s.removeLocked(inst.ID)
		remove = true
	}
	att := s.attached
	mode := s.attachMode
	wasFocused := s.focusedID == inst.ID
	windowsLeft := len(s.windows) > 0
	if wasFocused {
		if w := s.windows[s.focusedWin]; w != nil && w.focusPane != inst.ID {
			s.focusedID = w.focusPane
		} else if !windowsLeft {
			s.focusedID = ""
		}
	}
	s.mu.Unlock()

	// A raw client watches exactly one pane; a rendered client just sees
	// the layout heal around the corpse.
	if att != nil && wasFocused && mode != proto.AttachRender {
		att.sendJSON(proto.TBye, proto.Bye{Reason: fmt.Sprintf("pane %s exited (code %d)", liveName, code)})
	}
	s.pushLayout()
	s.pushState()
	s.emit(events.EvStatusChanged, m, events.StatusChangedData{From: from, To: final})
	s.emit(events.EvExited, m, events.ExitedData{Code: code, Crashed: code != 0})
	if remove {
		s.emit(events.EvRemoved, m, nil)
	}
}

// collapsePaneLocked removes a pane's tile from its window, promoting the
// sibling and moving window focus if needed.
func (s *Server) collapsePaneLocked(m *managed) {
	w := s.windows[m.windowID]
	if w == nil {
		return
	}
	root, ok := removeLeaf(w.root, m.inst.ID)
	if !ok {
		return
	}
	m.windowID = ""
	if root == nil {
		s.removeWindowLocked(w.id)
		return
	}
	w.root = root
	if w.focusPane == m.inst.ID {
		w.focusPane = firstPane(root)
		if s.focusedWin == w.id {
			s.focusedID = w.focusPane
		}
	}
}

func (s *Server) removeLocked(id string) {
	if m := s.instances[id]; m != nil && m.windowID != "" {
		s.collapsePaneLocked(m)
	}
	delete(s.instances, id)
	for i, oid := range s.order {
		if oid == id {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
}

// resolveLocked finds an instance by id, name, or claude title (in that
// precedence, so a title can never shadow another instance's name).
func (s *Server) resolveLocked(target string) *managed {
	if m, ok := s.instances[target]; ok {
		return m
	}
	for _, m := range s.instances {
		if m.name == target {
			return m
		}
	}
	for _, m := range s.instances {
		if m.title != "" && m.title == target {
			return m
		}
	}
	return nil
}

func (s *Server) listResp() proto.ListResp {
	s.mu.Lock()
	defer s.mu.Unlock()
	return proto.ListResp{Instances: s.listLocked(), Windows: s.windowInfosLocked(), Usage: s.usage}
}

func (s *Server) listLocked() []proto.InstanceInfo {
	infos := make([]proto.InstanceInfo, 0, len(s.order))
	for _, id := range s.order {
		m, ok := s.instances[id]
		if !ok {
			continue
		}
		infos = append(infos, s.infoLocked(m))
	}
	return infos
}

func (s *Server) infoLocked(m *managed) proto.InstanceInfo {
	st, code := m.inst.State()
	claudeStatus := m.claudeStatus
	if m.shell && claudeStatus == "" {
		claudeStatus = "shell"
	}
	info := proto.InstanceInfo{
		ID:           m.inst.ID,
		Name:         m.name,
		Title:        m.title,
		WindowID:     m.windowID,
		Cwd:          m.inst.Cwd,
		Pid:          m.inst.Pid(),
		Status:       "running",
		ClaudeStatus: claudeStatus,
		WaitingFor:   m.waitingFor,
		WaitingSince: m.waitingSince,
		SessionID:    m.sessionID,
		StartedAt:    m.inst.StartedAt,
		Attached:     s.attached != nil && s.focusedID == m.inst.ID,
		Focused:      s.focusedID == m.inst.ID,
		CPUPercent:   m.cpuPercent,
		RSSBytes:     m.rssBytes,
		OutTokens:    m.outTokens,
		CtxTokens:    m.ctxTokens,
		Model:        m.model,
	}
	if st == instance.Exited {
		c := code
		info.ExitCode = &c
		info.Status = "exited"
		if c != 0 {
			info.Status = "crashed"
		}
	}
	return info
}

// kill terminates a window (every pane in it) or a single pane.
func (s *Server) kill(target string) proto.KillResp {
	s.mu.Lock()
	var targets []*managed
	if w, ok := s.windows[target]; ok || s.resolveWindowLocked(target) != nil {
		if !ok {
			w = s.resolveWindowLocked(target)
		}
		for _, id := range panesIn(w.root) {
			if m := s.instances[id]; m != nil {
				targets = append(targets, m)
			}
		}
	} else if m := s.resolveLocked(target); m != nil {
		targets = append(targets, m)
	}
	if len(targets) == 0 {
		s.mu.Unlock()
		return proto.KillResp{Error: fmt.Sprintf("no window or pane %q", target)}
	}

	var toKill []*managed
	var removed []*managed
	for _, m := range targets {
		if st, _ := m.inst.State(); st == instance.Exited {
			s.removeLocked(m.inst.ID)
			removed = append(removed, m)
			continue
		}
		m.killRequested = true
		toKill = append(toKill, m)
	}
	s.mu.Unlock()

	for _, m := range toKill {
		m.inst.Kill(killEscalation)
	}
	if len(removed) > 0 {
		s.pushLayout()
		s.pushState()
		for _, m := range removed {
			s.emit(events.EvRemoved, m, nil)
		}
	}
	return proto.KillResp{}
}

// rename names a window (the unit the list shows). An explicit name wins
// over claude titles.
func (s *Server) rename(target, newName string) proto.RenameResp {
	if newName == "" {
		return proto.RenameResp{Error: "new name must not be empty"}
	}
	s.mu.Lock()
	w := s.resolveWindowLocked(target)
	if w == nil {
		s.mu.Unlock()
		return proto.RenameResp{Error: fmt.Sprintf("no window %q", target)}
	}
	oldName := w.name
	final := newName
	for n := 2; ; n++ {
		taken := false
		for _, other := range s.windows {
			if other != w && other.name == final {
				taken = true
				break
			}
		}
		if !taken {
			break
		}
		final = fmt.Sprintf("%s-%d", newName, n)
	}
	w.name = final
	w.nameExplicit = true
	focusPane := s.instances[w.focusPane]
	s.mu.Unlock()

	s.logf("window %s renamed %q -> %q", w.id, oldName, final)
	s.pushState()
	if focusPane != nil {
		s.emit(events.EvRenamed, focusPane, events.RenamedData{OldName: oldName, NewName: final})
	}
	return proto.RenameResp{Name: final}
}

// --- attach / focus / io ----------------------------------------------------

func (s *Server) attach(c *conn, req proto.Attach) error {
	if req.Mode == "" {
		req.Mode = proto.AttachRaw
	}
	s.mu.Lock()
	target := s.pickWindowLocked(req.Focus)
	if target == nil {
		s.mu.Unlock()
		return errors.New("no windows; create one with `cmux new`")
	}
	prev := s.attached
	s.attached = c
	s.attachMode = req.Mode
	s.focusedWin = target.id
	s.focusedID = target.focusPane
	s.previewID = ""
	s.previewToken = ""
	s.setPaneSizeLocked(req.Cols, req.Rows, req.SidebarCols)
	focusPane := s.instances[target.focusPane]
	all := make([]*managed, 0, len(s.instances))
	for _, m := range s.instances {
		all = append(all, m)
	}
	s.mu.Unlock()

	// A fresh client is never in scroll mode; stale offsets would render
	// scrolled tiles it has no way to leave.
	for _, m := range all {
		m.emuMu.Lock()
		m.scroll, m.scrollSb = 0, 0
		m.emuMu.Unlock()
	}

	if prev != nil && prev != c {
		prev.sendJSON(proto.TBye, proto.Bye{Reason: "attached from another client"})
		prev.closeAfterFlush()
	}
	if req.Mode == proto.AttachRender {
		s.pushLayout()
		s.pushState()
	} else if focusPane != nil {
		s.applyFocusSizeRaw(focusPane)
	}
	return nil
}

// pickWindowLocked resolves the attach target: explicit request, then the
// previously focused window, then the most recent one.
func (s *Server) pickWindowLocked(want string) *window {
	if want != "" {
		return s.resolveWindowLocked(want)
	}
	if w, ok := s.windows[s.focusedWin]; ok {
		return w
	}
	for i := len(s.winOrder) - 1; i >= 0; i-- {
		if w, ok := s.windows[s.winOrder[i]]; ok {
			return w
		}
	}
	return nil
}

func (s *Server) setPaneSizeLocked(cols, rows, sidebarCols int) {
	if sidebarCols > 0 {
		cols -= sidebarCols + 1 // +1 for the divider column
	}
	if cols > 0 && rows > 0 {
		s.paneCols, s.paneRows = cols, rows
	}
}

// applyFocusSizeRaw sizes a raw-mode client's single watched pane to the
// full pane area. An unchanged size still gets a jiggle so SIGWINCH forces
// the child to repaint onto the reattached client's blank screen.
func (s *Server) applyFocusSizeRaw(m *managed) {
	s.mu.Lock()
	cols, rows := s.paneCols, s.paneRows
	s.mu.Unlock()

	m.emuMu.Lock()
	curCols, curRows := m.emu.Size()
	if curCols != cols || curRows != rows {
		m.emu.Resize(cols, rows)
	}
	m.emuMu.Unlock()

	if curCols == cols && curRows == rows {
		if rows > 1 {
			go func() {
				_ = m.inst.Resize(cols, rows-1)
				time.Sleep(60 * time.Millisecond)
				_ = m.inst.Resize(cols, rows)
			}()
		}
		return
	}
	_ = m.inst.Resize(cols, rows)
}

// focus switches the attached client to another window.
func (s *Server) focus(c *conn, target string) error {
	s.mu.Lock()
	if s.attached != c {
		s.mu.Unlock()
		return errors.New("not attached")
	}
	w := s.resolveWindowLocked(target)
	if w == nil {
		s.mu.Unlock()
		return fmt.Errorf("no window %q", target)
	}
	s.focusedWin = w.id
	s.focusedID = w.focusPane
	s.previewID = ""
	s.previewToken = ""
	mode := s.attachMode
	focusPane := s.instances[w.focusPane]
	s.mu.Unlock()

	if mode == proto.AttachRender {
		s.pushLayout()
	} else if focusPane != nil {
		s.applyFocusSizeRaw(focusPane)
	}
	s.pushState()
	return nil
}

func (s *Server) resize(c *conn, req proto.Resize) {
	s.mu.Lock()
	if s.attached != c {
		s.mu.Unlock()
		return
	}
	s.setPaneSizeLocked(req.Cols, req.Rows, req.SidebarCols)
	mode := s.attachMode
	m := s.instances[s.focusedID]
	s.mu.Unlock()

	if mode == proto.AttachRender {
		// Re-laying out doubles as the client's force-repaint.
		s.pushLayout()
		return
	}
	if m == nil {
		return
	}
	if st, _ := m.inst.State(); st != instance.Running {
		return
	}
	s.applyFocusSizeRaw(m)
}

func (s *Server) input(c *conn, b []byte) {
	s.mu.Lock()
	var target *managed
	if s.attached == c {
		target = s.instances[s.focusedID]
	}
	s.mu.Unlock()
	if target == nil {
		return
	}
	if st, _ := target.inst.State(); st != instance.Running {
		return
	}
	if _, err := target.inst.Ptmx().Write(b); err != nil {
		s.logf("input: write to %s: %v", target.inst.Name, err)
	}
}

func (s *Server) dropConn(c *conn) {
	s.mu.Lock()
	if s.attached == c {
		s.attached = nil
		s.attachMode = ""
		s.previewID = ""
		s.previewToken = ""
	}
	s.mu.Unlock()
}

const (
	usagePollInterval = time.Minute
	usageMaxAge       = 15 * time.Minute
	usageRetryBackoff = 10 * time.Minute
)

// usageBucket bands a meter against the alert thresholds: 0 below 80%,
// 1 from 80%, 2 from 95%.
func usageBucket(pct float64) int {
	switch {
	case pct >= 95:
		return 2
	case pct >= 80:
		return 1
	default:
		return 0
	}
}

func bucketThreshold(b int) int {
	if b >= 2 {
		return 95
	}
	return 80
}

// usageCrossings reports which alert thresholds the meters crossed upward
// since the previous poll (one event per meter, at the highest band
// reached), plus the new band per meter. Downward moves fire nothing and
// re-arm the band.
func usageCrossings(prevFive, prevSeven int, u proto.UsageInfo) (fired []events.UsageThresholdData, five, seven int) {
	five, seven = usageBucket(u.FiveHourPct), usageBucket(u.SevenDayPct)
	if five > prevFive {
		fired = append(fired, events.UsageThresholdData{
			Meter: "five_hour", Pct: u.FiveHourPct, Threshold: bucketThreshold(five), ResetsAt: u.FiveHourReset,
		})
	}
	if seven > prevSeven {
		fired = append(fired, events.UsageThresholdData{
			Meter: "seven_day", Pct: u.SevenDayPct, Threshold: bucketThreshold(seven), ResetsAt: u.SevenDayReset,
		})
	}
	return fired, five, seven
}

// usagePoller keeps the account rate-limit meters fresh. Failures are quiet
// (logged on transition only) and repeated auth failures back off — an
// install without OAuth credentials just never shows the meters.
func (s *Server) usagePoller(f *usage.Fetcher) {
	failing := false
	var interval time.Duration
	var fiveBand, sevenBand int
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		snap, err := f.Fetch(ctx)
		cancel()

		var u *proto.UsageInfo
		if err == nil {
			u = &proto.UsageInfo{
				FiveHourPct:   snap.FiveHourPct,
				FiveHourReset: snap.FiveHourReset,
				SevenDayPct:   snap.SevenDayPct,
				SevenDayReset: snap.SevenDayReset,
				FetchedAt:     snap.FetchedAt,
			}
		}
		s.mu.Lock()
		if u != nil {
			s.usage = u
		} else if s.usage != nil && time.Since(s.usage.FetchedAt) > usageMaxAge {
			s.usage = nil // stale meters are worse than none
		}
		s.mu.Unlock()

		if err == nil {
			var fired []events.UsageThresholdData
			fired, fiveBand, sevenBand = usageCrossings(fiveBand, sevenBand, *u)
			for _, data := range fired {
				s.logf("usage: %s crossed %d%% (%.0f%%)", data.Meter, data.Threshold, data.Pct)
				s.bus.Publish(events.EvUsageThreshold, nil, data)
			}
			if failing {
				s.logf("usage meters recovered")
			}
			failing = false
			interval = usagePollInterval
			s.pushState()
		} else {
			if !failing {
				s.logf("usage meters unavailable: %v", err)
			}
			failing = true
			interval = usageRetryBackoff
		}

		select {
		case <-s.done:
			return
		case <-time.After(interval):
		}
	}
}

// setPreview starts or stops hover-previewing a window for the attached
// client (the window's focused pane's grid). Previewing never resizes or
// refocuses the target — the frame carries the grid at its existing size.
func (s *Server) setPreview(c *conn, target string) {
	s.mu.Lock()
	if s.attached != c {
		s.mu.Unlock()
		return
	}
	var m *managed
	if target != "" {
		if w := s.resolveWindowLocked(target); w != nil {
			m = s.instances[w.focusPane]
		}
	}
	if m == nil {
		s.previewID = ""
		s.previewToken = ""
		s.mu.Unlock()
		return
	}
	s.previewID = m.inst.ID
	s.previewToken = target
	s.mu.Unlock()
	s.sendPreview(c, m)
}

func (s *Server) sendPreview(c *conn, m *managed) {
	s.mu.Lock()
	token := s.previewToken
	s.mu.Unlock()
	if token == "" {
		return
	}

	m.emuMu.Lock()
	rows, cur := m.emu.Snapshot()
	cols, rowCount := m.emu.Size()
	m.emuMu.Unlock()

	// The header echoes the client's requested target (the window), not the
	// pane whose grid backs it.
	header, err := json.Marshal(proto.Snapshot{
		ID: token, Cols: cols, Rows: rowCount,
		Cursor: proto.CursorInfo{X: cur.X, Y: cur.Y, Visible: cur.Visible},
	})
	if err != nil {
		return
	}
	batch := make([]proto.RowData, len(rows))
	for y, row := range rows {
		batch[y] = proto.RowData{Y: y, Data: row}
	}
	c.send(proto.TPreview, proto.EncodePreview(header, batch))
}

// pushState sends the instance table to a rendered-mode client (the sidebar
// data source).
func (s *Server) pushState() {
	// Every state-changing path funnels through here, so it doubles as the
	// snapshot trigger (persisting works detached too).
	s.markStateDirty()

	s.mu.Lock()
	c := s.attached
	mode := s.attachMode
	var resp proto.ListResp
	if c != nil && mode == proto.AttachRender {
		resp = proto.ListResp{Instances: s.listLocked(), Windows: s.windowInfosLocked(), Usage: s.usage}
	}
	s.mu.Unlock()
	if c != nil && mode == proto.AttachRender {
		c.sendJSON(proto.TState, resp)
	}
}

// --- events + enrichment -------------------------------------------------------

// eventStatusFor maps a raw Claude registry status onto the event taxonomy.
func eventStatusFor(claudeStatus string) string {
	switch claudeStatus {
	case "waiting":
		return events.StatusWaitingInput
	case "idle", "shell":
		return events.StatusIdle
	default: // "busy", "", or an unknown future value
		return events.StatusBusy
	}
}

func (s *Server) eventInstanceLocked(m *managed) *events.Instance {
	st, code := m.inst.State()
	inst := &events.Instance{
		ID:         m.inst.ID,
		Name:       m.name,
		Title:      m.title,
		Cwd:        m.inst.Cwd,
		SessionID:  m.sessionID,
		Status:     m.eventStatus,
		WaitingFor: m.waitingFor,
		StartedAt:  m.inst.StartedAt,
		CPUPercent: m.cpuPercent,
		RSSBytes:   m.rssBytes,
		OutTokens:  m.outTokens,
		CtxTokens:  m.ctxTokens,
		Model:      m.model,
		WindowID:   m.windowID,
	}
	if st == instance.Exited {
		inst.Exit = &events.ExitInfo{Code: code, Crashed: code != 0}
	}
	return inst
}

func (s *Server) emit(event string, m *managed, data any) {
	s.mu.Lock()
	inst := s.eventInstanceLocked(m)
	s.mu.Unlock()
	s.bus.Publish(event, inst, data)
}

func (s *Server) eventInstancesLocked() []events.Instance {
	out := make([]events.Instance, 0, len(s.order))
	for _, id := range s.order {
		if m, ok := s.instances[id]; ok {
			out = append(out, *s.eventInstanceLocked(m))
		}
	}
	return out
}

// registryPoller periodically overlays Claude Code's own status registry,
// transcript token usage, and /proc resource samples onto running
// instances. Pure enrichment: a vanilla or version-skewed install simply
// never produces registry/transcript hits and everything stays
// process-truth.
func (s *Server) registryPoller(r *registry.Reader, tailer *registry.Tailer, stats *sysstat.Collector) {
	tick := time.NewTicker(registryPollInterval)
	defer tick.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-tick.C:
			s.pollRegistry(r, tailer, stats)
		}
	}
}

func (s *Server) pollRegistry(r *registry.Reader, tailer *registry.Tailer, stats *sysstat.Collector) {
	type transition struct {
		m    *managed
		data events.StatusChangedData
	}
	var transitions []transition
	stateChanged := false

	// Registry lookups, transcript tailing and the /proc sweep all do file
	// IO, so they run outside the server lock against a pid snapshot.
	type target struct {
		m   *managed
		pid int
	}
	s.mu.Lock()
	targets := make([]target, 0, len(s.order))
	for _, id := range s.order {
		m, ok := s.instances[id]
		if !ok {
			continue
		}
		if st, _ := m.inst.State(); st != instance.Running {
			continue
		}
		targets = append(targets, target{m, m.inst.Pid()})
	}
	s.mu.Unlock()

	pids := make([]int, len(targets))
	for i, tg := range targets {
		pids[i] = tg.pid
	}
	samples := stats.Collect(pids)

	type enrichment struct {
		rec   registry.Record
		hit   bool
		usage registry.Usage
	}
	found := make([]enrichment, len(targets))
	for i, tg := range targets {
		rec, ok := r.Lookup(tg.pid)
		found[i] = enrichment{rec: rec, hit: ok}
		if ok && rec.SessionID != "" {
			found[i].usage = tailer.Usage(rec.Cwd, rec.SessionID)
		}
	}

	s.mu.Lock()
	for i, tg := range targets {
		m := tg.m
		var cs, wf, title, sid, ccwd string
		if e := found[i]; e.hit {
			cs, wf, sid, ccwd = e.rec.Status, e.rec.WaitingFor, e.rec.SessionID, e.rec.Cwd
			// Auto-"derived" names like "fuse-f5" are worse than our
			// cwd-based default; anything else (ai titles ship with no
			// nameSource at all) improves the sidebar — unless the user
			// named the instance themselves.
			if e.rec.Name != "" && e.rec.NameSource != "derived" && !m.nameExplicit {
				title = e.rec.Name
			}
			m.outTokens, m.ctxTokens, m.model = e.usage.OutTokens, e.usage.CtxTokens, e.usage.Model
		}
		if cs != m.claudeStatus || wf != m.waitingFor || title != m.title || sid != m.sessionID {
			stateChanged = true
		}
		if cs == "waiting" {
			if m.claudeStatus != "waiting" {
				m.waitingSince = time.Now()
			}
		} else {
			m.waitingSince = time.Time{}
		}
		m.claudeStatus, m.waitingFor, m.title, m.sessionID, m.claudeCwd = cs, wf, title, sid, ccwd
		if sample, ok := samples[tg.pid]; ok {
			m.cpuPercent, m.rssBytes = sample.CPUPercent, sample.RSSBytes
		}
		if next := eventStatusFor(cs); next != m.eventStatus {
			from := m.eventStatus
			m.eventStatus = next
			transitions = append(transitions, transition{m, events.StatusChangedData{From: from, To: next, WaitingFor: wf}})
		}
	}
	s.mu.Unlock()

	for _, tr := range transitions {
		s.emit(events.EvStatusChanged, tr.m, tr.data)
	}
	// Metrics move every poll, so a rendered client gets a state push every
	// cycle; pushState no-ops when nothing is attached.
	if stateChanged || len(targets) > 0 {
		s.pushState()
	}
}

// broadcaster coalesces damage pings and ships rendered dirty rows for
// every visible tile to the attached rendered-mode client, and heals
// clients that had refreshable frames dropped under backlog.
func (s *Server) broadcaster() {
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	pending := make(map[string]bool)
	scheduled := false
	previewDirty := false
	var syncSince time.Time
	resyncTick := time.NewTicker(250 * time.Millisecond)
	defer resyncTick.Stop()

	for {
		select {
		case <-s.done:
			return
		case id := <-s.damage:
			s.mu.Lock()
			render := s.attached != nil && s.attachMode == proto.AttachRender
			vis := render && s.visible[id]
			if render && s.previewID == id && !s.visible[id] {
				previewDirty = true
			}
			s.mu.Unlock()
			if vis {
				pending[id] = true
				if !scheduled {
					scheduled = true
					syncSince = time.Time{}
					timer.Reset(flushInterval)
				}
			}
		case <-resyncTick.C:
			s.mu.Lock()
			c := s.attached
			hasWindow := s.windows[s.focusedWin] != nil
			pm := s.instances[s.previewID]
			s.mu.Unlock()
			// Resync only once the backlog has mostly drained, or the fresh
			// frames would just be dropped again.
			if c != nil && hasWindow && c.needsResync.Load() && len(c.out) < cap(c.out)/4 {
				c.needsResync.Store(false)
				s.pushLayout()
				s.pushState()
			}
			// Hover previews stay live at the ticker cadence — plenty for a
			// peek, cheap enough to leave running.
			if c != nil && pm != nil && previewDirty {
				previewDirty = false
				s.sendPreview(c, pm)
			}
		case <-timer.C:
			scheduled = false
			if len(pending) == 0 {
				continue
			}
			s.mu.Lock()
			c := s.attached
			render := c != nil && s.attachMode == proto.AttachRender
			type target struct {
				id string
				m  *managed
			}
			var targets []target
			for id := range pending {
				if m := s.instances[id]; render && s.visible[id] && m != nil {
					targets = append(targets, target{id, m})
				} else {
					delete(pending, id)
				}
			}
			s.mu.Unlock()
			if !render {
				clear(pending)
				continue
			}

			held := false
			for _, t := range targets {
				t.m.emuMu.Lock()
				if t.m.emu.InSync() {
					if syncSince.IsZero() {
						syncSince = time.Now()
					}
					if time.Since(syncSince) < maxSyncHold {
						t.m.emuMu.Unlock()
						held = true
						continue
					}
				}
				rows, _ := t.m.emu.Flush()
				cols, rowCount := t.m.emu.Size()
				scrolled := t.m.scroll > 0
				var hdr proto.TileHdr
				var full [][]byte
				if scrolled {
					// New output grows scrollback; grow the offset with it
					// so the viewed content stays pinned, tmux-style.
					sbLen := t.m.emu.ScrollbackLen()
					t.m.scroll = max(0, min(t.m.scroll+sbLen-t.m.scrollSb, sbLen))
					t.m.scrollSb = sbLen
					full = t.m.emu.RenderScrolled(t.m.scroll)
					hdr = proto.TileHdr{
						ID: t.id, Cols: cols, Rows: len(full), Full: true,
						Scroll: t.m.scroll, ScrollLen: sbLen,
					}
				}
				t.m.emuMu.Unlock()
				delete(pending, t.id)

				if scrolled {
					s.sendTile(c, hdr, rowsToBatch(full))
					continue
				}
				if len(rows) > 0 {
					batch := make([]proto.RowData, 0, len(rows))
					for y, row := range rows {
						batch = append(batch, proto.RowData{Y: y, Data: row})
					}
					s.sendTile(c, proto.TileHdr{ID: t.id, Cols: cols, Rows: rowCount}, batch)
				}
			}
			if held {
				scheduled = true
				timer.Reset(syncRetry)
			}
		}
	}
}
