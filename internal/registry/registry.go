// Package registry reads Claude Code's live-session records
// (~/.claude/sessions/<pid>.json) as optional status enrichment. The format
// is undocumented private state of a fast-moving CLI, so everything here is
// tolerant: missing directory, missing file, unknown fields, unknown status
// values and version skew all degrade to "no enrichment", never to an error
// the caller must handle.
package registry

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Record is the subset of the session record cmux consumes. Unknown fields
// are ignored by design.
type Record struct {
	Pid        int    `json:"pid"`
	SessionID  string `json:"sessionId"`
	Cwd        string `json:"cwd"`
	ProcStart  string `json:"procStart"`
	Name       string `json:"name"`
	NameSource string `json:"nameSource"`
	Status     string `json:"status"`
	WaitingFor string `json:"waitingFor"`
	StartedAt  int64  `json:"startedAt"` // ms epoch
	UpdatedAt  int64  `json:"updatedAt"` // ms epoch
}

// maxAge mirrors the staleness window Claude Code itself applies to peers.
const maxAge = 24 * time.Hour

type Reader struct {
	dir    string
	now    func() time.Time
	verify func(pid int, procStart string) bool
}

// NewReader reads records from dir. An empty dir disables enrichment
// entirely (every Lookup misses).
func NewReader(dir string) *Reader {
	return &Reader{dir: dir, now: time.Now, verify: procStartMatches}
}

// Lookup returns the live record for pid, or ok=false when there is none,
// it is stale, malformed, or belongs to a previous occupant of the pid.
func (r *Reader) Lookup(pid int) (Record, bool) {
	if r.dir == "" {
		return Record{}, false
	}
	raw, err := os.ReadFile(filepath.Join(r.dir, fmt.Sprintf("%d.json", pid)))
	if err != nil {
		return Record{}, false
	}
	var rec Record
	if err := json.Unmarshal(raw, &rec); err != nil {
		return Record{}, false
	}
	if rec.Pid != pid || rec.Status == "" {
		return Record{}, false
	}
	ts := rec.UpdatedAt
	if ts == 0 {
		ts = rec.StartedAt
	}
	if ts == 0 || r.now().Sub(time.UnixMilli(ts)) > maxAge {
		return Record{}, false
	}
	// Guard against a stale record from a previous process that had this pid.
	if rec.ProcStart != "" && !r.verify(pid, rec.ProcStart) {
		return Record{}, false
	}
	return rec, true
}
