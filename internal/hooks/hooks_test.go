package hooks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hjfitz/cmux/internal/events"
)

// --- config ------------------------------------------------------------------

func TestEmbeddedDefaultConfigParses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := EnsureDefault(path); err != nil {
		t.Fatal(err)
	}
	cfg, warnings, err := Load(path)
	if err != nil {
		t.Fatalf("shipped default config must parse: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("shipped default config has unknown keys: %v", warnings)
	}
	if len(cfg.Hooks) != 3 {
		t.Fatalf("expected 3 enabled default hooks, got %d", len(cfg.Hooks))
	}
}

func TestEnsureDefaultNeverOverwrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("# mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDefault(path); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "# mine\n" {
		t.Fatal("EnsureDefault must not overwrite an existing config")
	}
}

func TestLoadWarnsOnUnknownKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	content := "[[hooks]]\nname = \"x\"\nevents = [\"instance.exited\"]\ncommand = [\"true\"]\ncooldwn = \"5s\"\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	_, warnings, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "cooldwn") {
		t.Fatalf("warnings = %v, want the cooldwn typo flagged", warnings)
	}
}

// --- matcher -------------------------------------------------------------------

func statusChange(id, from, to, waitingFor string) events.Event {
	return events.Event{
		Event:    events.EvStatusChanged,
		Instance: &events.Instance{ID: id, Name: id, Status: to, WaitingFor: waitingFor},
		Data:     events.StatusChangedData{From: from, To: to, WaitingFor: waitingFor},
	}
}

func TestMatcherToFilter(t *testing.T) {
	h := Hook{Events: []string{events.EvStatusChanged}, To: []string{"waiting_input"}}
	if !h.matches(statusChange("i", "busy", "waiting_input", "permission")) {
		t.Fatal("should match busy→waiting_input")
	}
	if h.matches(statusChange("i", "waiting_input", "busy", "")) {
		t.Fatal("should not match waiting_input→busy")
	}
}

func TestMatcherGlob(t *testing.T) {
	h := Hook{Events: []string{"instance.*"}}
	if !h.matches(events.Event{Event: events.EvExited, Instance: &events.Instance{}}) {
		t.Fatal("instance.* should match instance.exited")
	}
	if h.matches(events.Event{Event: events.EvHeartbeat}) {
		t.Fatal("instance.* should not match daemon.heartbeat")
	}
}

func TestMatcherFromFilterRequiresStatusChange(t *testing.T) {
	h := Hook{Events: []string{"instance.*"}, From: []string{"busy"}}
	if h.matches(events.Event{Event: events.EvExited, Instance: &events.Instance{Status: "exited"}}) {
		t.Fatal("a from filter must not match events without transition data")
	}
}

// --- runner --------------------------------------------------------------------

// fileWriterHook fires `sh -c 'echo fired >> <path>'`.
func fileWriterHook(t *testing.T, name string, debounce, cooldown time.Duration) (Hook, string) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "fired")
	return Hook{
		Name:     name,
		Events:   []string{events.EvStatusChanged},
		To:       []string{"waiting_input"},
		Command:  []string{"sh", "-c", "echo fired >> " + out},
		Debounce: Duration(debounce),
		Cooldown: Duration(cooldown),
		Timeout:  Duration(5 * time.Second),
	}, out
}

func fireCount(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	return strings.Count(string(b), "fired")
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition never became true")
}

func TestRunnerExecutesMatchingHook(t *testing.T) {
	h, out := fileWriterHook(t, "t1", 0, 0)
	r := NewRunner(Config{Hooks: []Hook{h}}, t.Logf)
	r.Handle(statusChange("i1", "busy", "waiting_input", "permission"))
	waitFor(t, func() bool { return fireCount(out) == 1 })
}

func TestRunnerDebounceCancelledWhenInstanceStopsMatching(t *testing.T) {
	h, out := fileWriterHook(t, "t2", 50*time.Millisecond, 0)
	r := NewRunner(Config{Hooks: []Hook{h}}, t.Logf)
	r.Handle(statusChange("i1", "busy", "waiting_input", ""))
	r.Handle(statusChange("i1", "waiting_input", "busy", "")) // flap back before debounce
	time.Sleep(150 * time.Millisecond)
	if got := fireCount(out); got != 0 {
		t.Fatalf("cancelled debounce still fired %d times", got)
	}
}

func TestRunnerDebounceFiresAfterSettling(t *testing.T) {
	h, out := fileWriterHook(t, "t3", 30*time.Millisecond, 0)
	r := NewRunner(Config{Hooks: []Hook{h}}, t.Logf)
	r.Handle(statusChange("i1", "busy", "waiting_input", ""))
	waitFor(t, func() bool { return fireCount(out) == 1 })
}

func TestRunnerCooldownSuppressesRefire(t *testing.T) {
	h, out := fileWriterHook(t, "t4", 0, time.Minute)
	r := NewRunner(Config{Hooks: []Hook{h}}, t.Logf)
	r.Handle(statusChange("i1", "busy", "waiting_input", ""))
	waitFor(t, func() bool { return fireCount(out) == 1 })
	r.Handle(statusChange("i1", "busy", "waiting_input", ""))
	time.Sleep(100 * time.Millisecond)
	if got := fireCount(out); got != 1 {
		t.Fatalf("cooldown breached: fired %d times", got)
	}
}

func TestRunnerCooldownIsPerInstance(t *testing.T) {
	h, out := fileWriterHook(t, "t5", 0, time.Minute)
	r := NewRunner(Config{Hooks: []Hook{h}}, t.Logf)
	r.Handle(statusChange("i1", "busy", "waiting_input", ""))
	r.Handle(statusChange("i2", "busy", "waiting_input", ""))
	waitFor(t, func() bool { return fireCount(out) == 2 })
}

func TestRunnerExpandsCmuxPlaceholdersOnly(t *testing.T) {
	out := filepath.Join(t.TempDir(), "expanded")
	h := Hook{
		Name:    "t6",
		Events:  []string{events.EvStatusChanged},
		Command: []string{"sh", "-c", "printf '%s' '${CMUX_INSTANCE_NAME}|${HOME}' > " + out},
		Timeout: Duration(5 * time.Second),
	}
	// The literal argument is pre-expanded by the runner for CMUX_ vars only;
	// single quotes keep the shell from touching what remains.
	r := NewRunner(Config{Hooks: []Hook{h}}, t.Logf)
	r.Handle(statusChange("inst-a", "busy", "waiting_input", ""))
	waitFor(t, func() bool { return fireCount(out) >= 0 && exists(out) })
	b, _ := os.ReadFile(out)
	if string(b) != "inst-a|${HOME}" {
		t.Fatalf("got %q, want CMUX var expanded and HOME left alone", b)
	}
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func TestRunnerStdinCarriesEventJSON(t *testing.T) {
	out := filepath.Join(t.TempDir(), "stdin")
	h := Hook{
		Name:    "t7",
		Events:  []string{events.EvStatusChanged},
		Command: []string{"sh", "-c", "cat > " + out},
		Timeout: Duration(5 * time.Second),
	}
	r := NewRunner(Config{Hooks: []Hook{h}}, t.Logf)
	r.Handle(statusChange("i9", "busy", "waiting_input", "question"))
	waitFor(t, func() bool {
		b, _ := os.ReadFile(out)
		return strings.Contains(string(b), `"instance.status_changed"`) && strings.Contains(string(b), `"question"`)
	})
}
