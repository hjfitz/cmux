package hooks

import (
	"slices"
	"strings"

	"github.com/hjfitz/cmux/internal/events"
)

// matches reports whether an event fires this hook.
func (h *Hook) matches(ev events.Event) bool {
	if !h.matchesEventType(ev.Event) {
		return false
	}
	if len(h.To) > 0 && !slices.Contains(h.To, targetStatus(ev)) {
		return false
	}
	if len(h.From) > 0 {
		data, ok := ev.Data.(events.StatusChangedData)
		if !ok || !slices.Contains(h.From, data.From) {
			return false
		}
	}
	return true
}

func (h *Hook) matchesEventType(t string) bool {
	for _, pat := range h.Events {
		if pat == t || pat == "*" {
			return true
		}
		if prefix, ok := strings.CutSuffix(pat, "*"); ok && strings.HasPrefix(t, prefix) {
			return true
		}
	}
	return false
}

// targetStatus is what a `to` filter compares against: the transition target
// for status changes, otherwise the instance's current status.
func targetStatus(ev events.Event) string {
	if data, ok := ev.Data.(events.StatusChangedData); ok {
		return data.To
	}
	if ev.Instance != nil {
		return ev.Instance.Status
	}
	return ""
}
