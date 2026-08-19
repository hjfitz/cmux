// Package events is the shared vocabulary of the plugin surface: the JSON
// event envelope streamed on events.sock and consumed by exec hooks, the
// GNOME bridge, and any other subscriber. Changes must stay additive —
// consumers are expected to ignore unknown event types and fields.
package events

import "time"

// V is the envelope version. Additive changes never bump it.
const V = 1

const (
	EvSnapshot      = "daemon.snapshot"
	EvCreated       = "instance.created"
	EvStatusChanged = "instance.status_changed"
	EvExited        = "instance.exited"
	EvRenamed       = "instance.renamed"
	EvRemoved       = "instance.removed"
	EvHeartbeat     = "daemon.heartbeat"
	EvShutdown      = "daemon.shutdown"
	// EvUsageThreshold fires when a rate-limit meter crosses 80% or 95% on
	// the way up (once per crossing; re-arms when the meter resets below).
	EvUsageThreshold = "usage.threshold"
)

// Instance statuses (already folded: lifecycle + claude enrichment).
const (
	StatusStarting     = "starting"
	StatusBusy         = "busy"
	StatusWaitingInput = "waiting_input"
	StatusIdle         = "idle"
	StatusExited       = "exited"
	StatusCrashed      = "crashed"
)

type ExitInfo struct {
	Code    int  `json:"code"`
	Crashed bool `json:"crashed"`
}

// Instance is the full current snapshot of one instance, attached to every
// instance-scoped event so consumers can stay stateless.
type Instance struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Title      string    `json:"title,omitempty"` // ai-derived display title
	Cwd        string    `json:"cwd"`
	SessionID  string    `json:"sessionId,omitempty"`
	Status     string    `json:"status"`
	WaitingFor string    `json:"waitingFor,omitempty"`
	StartedAt  time.Time `json:"startedAt"`
	Exit       *ExitInfo `json:"exit,omitempty"`
	CPUPercent float64   `json:"cpuPercent,omitempty"`
	RSSBytes   int64     `json:"rssBytes,omitempty"`
	OutTokens  int64     `json:"outTokens,omitempty"`
	CtxTokens  int64     `json:"ctxTokens,omitempty"`
	Model      string    `json:"model,omitempty"`
	WindowID   string    `json:"windowId,omitempty"`
}

type DaemonInfo struct {
	Version   string    `json:"version"`
	Pid       int       `json:"pid"`
	StartedAt time.Time `json:"startedAt"`
}

type StatusChangedData struct {
	From       string `json:"from"`
	To         string `json:"to"`
	WaitingFor string `json:"waitingFor,omitempty"`
}

type ExitedData struct {
	Code    int  `json:"code"`
	Crashed bool `json:"crashed"`
}

type RenamedData struct {
	OldName string `json:"oldName"`
	NewName string `json:"newName"`
}

type SnapshotData struct {
	Instances []Instance `json:"instances"`
	Daemon    DaemonInfo `json:"daemon"`
}

type ShutdownData struct {
	Reason string `json:"reason,omitempty"`
}

// UsageThresholdData is a daemon-scoped event (no instance): one account
// rate-limit meter crossed an alert threshold on the way up.
type UsageThresholdData struct {
	Meter     string    `json:"meter"`     // five_hour | seven_day
	Pct       float64   `json:"pct"`       // the meter's value at the crossing
	Threshold int       `json:"threshold"` // 80 | 95
	ResetsAt  time.Time `json:"resetsAt,omitzero"`
}

// Event is the envelope. Data holds one of the *Data types above (or nothing).
type Event struct {
	V        int       `json:"v"`
	Seq      uint64    `json:"seq"`
	TS       time.Time `json:"ts"`
	Event    string    `json:"event"`
	Instance *Instance `json:"instance,omitempty"`
	Data     any       `json:"data,omitempty"`
}
