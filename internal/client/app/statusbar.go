package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/hjfitz/cmux/internal/proto"
)

// statusBar renders the bottom row: a name chip and the focused instance's
// vitals on the left, fleet aggregates on the right, all on one continuous
// bar background.
func (m *Model) statusBar(w int) string {
	if w <= 0 {
		return ""
	}
	left := m.statusLeft()
	right := m.statusRight()

	pad := w - ansi.StringWidth(left) - ansi.StringWidth(right)
	if pad < 1 {
		// Not enough room for both: the focused instance wins.
		left = ansi.Truncate(left, w, "")
		return left + m.barFill(w-ansi.StringWidth(left))
	}
	return left + m.barFill(pad) + right
}

func (m *Model) barFill(n int) string {
	if n <= 0 {
		return ""
	}
	return m.th.bar.Render(strings.Repeat(" ", n))
}

// kv renders a dim label with a bright value: readable at a glance without
// the values drowning in equally-weighted text.
func (m *Model) kv(label, value string) string {
	return m.th.barLabel.Render(label+" ") + m.th.barValue.Render(value)
}

func (m *Model) statusLeft() string {
	// While browsing the list, the pane area previews the hovered window —
	// the bar follows it so the two never disagree, snapping back on leave.
	if m.inSidebar && m.sel >= 0 && m.sel < len(m.windows) {
		return m.windowSummary(m.windows[m.sel])
	}
	if m.inScroll {
		pos := "live"
		if m.scrollPos > 0 {
			pos = fmt.Sprintf("-%d/%d", m.scrollPos, m.scrollLen)
		}
		return m.th.barWaiting.Render(" ⇅ SCROLL "+pos+" ") +
			m.th.bar.Render(" ") +
			m.th.barDim.Render("j/k line · C-u/C-d half · PgUp/PgDn page · g/G ends · q quit")
	}

	var focused *proto.InstanceInfo
	for i := range m.instances {
		if m.instances[i].Focused {
			focused = &m.instances[i]
			break
		}
	}
	if focused == nil {
		return m.th.barName.Render(" cmux ") + m.th.bar.Render(" ") + m.th.barDim.Render("no focused instance")
	}

	// The chip names the focused WINDOW (the unit in the list); the vitals
	// after it belong to the focused pane within it.
	name := focused.Name
	if focused.Title != "" {
		name = focused.Title
	}
	for _, w := range m.windows {
		if w.Focused {
			name = windowDisplayName(w)
			break
		}
	}
	if m.layout != nil && m.layout.Zoomed {
		name += " 🔍"
	}
	chip := m.th.barName.Render(" " + name + " ")
	// In a split window, name the active pane right after the chip.
	for _, w := range m.windows {
		if w.Focused && len(w.Panes) > 1 {
			pane := focused.Name
			if focused.Title != "" {
				pane = focused.Title
			}
			chip += m.th.bar.Render(" ") + m.th.barValue.Render("▸ "+pane)
			break
		}
	}

	status := effectiveStatus(*focused)
	glyph, _ := m.th.glyphFor(status)
	word := status
	if status == "waiting" {
		word += strings.TrimPrefix(waitSuffix(focused.WaitingFor, focused.WaitingSince), " ")
	}
	statusSeg := m.th.barStatusStyle(status).Render(glyph + " " + word)

	segs := []string{statusSeg}
	if focused.Model != "" {
		segs = append(segs, m.th.barValue.Render(shortModel(focused.Model)))
	}
	if focused.CtxTokens > 0 {
		segs = append(segs, m.kv("ctx", humanTokens(focused.CtxTokens)))
	}
	if focused.OutTokens > 0 {
		segs = append(segs, m.kv("out", humanTokens(focused.OutTokens)))
	}
	if focused.CPUPercent >= 0.05 || focused.RSSBytes > 0 {
		segs = append(segs,
			m.kv("cpu", fmt.Sprintf("%.1f%%", focused.CPUPercent))+
				m.th.bar.Render(" ")+
				m.kv("mem", humanBytes(focused.RSSBytes)))
	}
	return chip + m.th.bar.Render(" ") + strings.Join(segs, m.th.barSep)
}

// windowSummary describes one window for the bar: its roll-up status, the
// vitals of the pane that carried it, and resources summed over its panes.
func (m *Model) windowSummary(win proto.WindowInfo) string {
	status, waitingFor, _, rep := m.windowStatus(win)
	chip := m.th.barName.Render(" " + windowDisplayName(win) + " ")

	glyph, _ := m.th.glyphFor(status)
	word := status
	if status == "waiting" {
		var since time.Time
		if rep != nil {
			since = rep.WaitingSince
		}
		word += strings.TrimPrefix(waitSuffix(waitingFor, since), " ")
	}
	segs := []string{m.th.barStatusStyle(status).Render(glyph + " " + word)}
	if rep != nil {
		if rep.Model != "" {
			segs = append(segs, m.th.barValue.Render(shortModel(rep.Model)))
		}
		if rep.CtxTokens > 0 {
			segs = append(segs, m.kv("ctx", humanTokens(rep.CtxTokens)))
		}
		if rep.OutTokens > 0 {
			segs = append(segs, m.kv("out", humanTokens(rep.OutTokens)))
		}
	}
	var cpu float64
	var rss int64
	for _, id := range win.Panes {
		if p := m.paneInfo(id); p != nil {
			cpu += p.CPUPercent
			rss += p.RSSBytes
		}
	}
	if rss > 0 {
		segs = append(segs,
			m.kv("cpu", fmt.Sprintf("%.1f%%", cpu))+
				m.th.bar.Render(" ")+
				m.kv("mem", humanBytes(rss)))
	}
	return chip + m.th.bar.Render(" ") + strings.Join(segs, m.th.barSep)
}

func (m *Model) statusRight() string {
	if len(m.instances) == 0 {
		return m.th.barDim.Render("cmux ")
	}
	var cpu float64
	var rss, out int64
	waiting := 0
	var oldestWait time.Time
	for _, i := range m.instances {
		cpu += i.CPUPercent
		rss += i.RSSBytes
		out += i.OutTokens
		if effectiveStatus(i) == "waiting" {
			waiting++
			if !i.WaitingSince.IsZero() && (oldestWait.IsZero() || i.WaitingSince.Before(oldestWait)) {
				oldestWait = i.WaitingSince
			}
		}
	}

	var segs []string
	// The one fleet signal that demands attention.
	if waiting > 0 {
		seg := fmt.Sprintf("◐ %d waiting", waiting)
		if age := shortElapsed(oldestWait); age != "" {
			seg += " " + age
		}
		segs = append(segs, m.th.barWaiting.Render(seg))
	}
	if m.usage != nil {
		segs = append(segs,
			m.usageMeter("5h", m.usage.FiveHourPct)+
				m.th.bar.Render(" ")+
				m.usageMeter("wk", m.usage.SevenDayPct))
	}
	segs = append(segs, m.th.barValue.Render(fmt.Sprintf("%d inst", len(m.instances))))
	if out > 0 {
		segs = append(segs, m.kv("Σout", humanTokens(out)))
	}
	if rss > 0 {
		segs = append(segs, m.kv("Σcpu", fmt.Sprintf("%.1f%%", cpu))+
			m.th.bar.Render(" ")+
			m.kv("Σmem", humanBytes(rss)))
	}
	return strings.Join(segs, m.th.barSep) + m.th.bar.Render(" ")
}

// usageMeter renders one rate-limit meter, escalating color as the limit
// nears: normal below 80%, orange to 94%, red at 95%+.
func (m *Model) usageMeter(label string, pct float64) string {
	value := fmt.Sprintf("%.0f%%", pct)
	style := m.th.barValue
	switch {
	case pct >= 95:
		style = m.th.barError
	case pct >= 80:
		style = m.th.barWaiting
	}
	return m.th.barLabel.Render(label+" ") + style.Render(value)
}

func humanTokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1fG", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.0fM", float64(n)/(1<<20))
	case n > 0:
		return fmt.Sprintf("%.0fK", float64(n)/(1<<10))
	default:
		return "0"
	}
}

// shortModel compresses a model id for the bar: "claude-fable-5" → "fable-5",
// "claude-haiku-4-5-20251001" → "haiku-4-5".
func shortModel(id string) string {
	id = strings.TrimPrefix(id, "claude-")
	if i := strings.LastIndex(id, "-"); i > 0 && isDateSuffix(id[i+1:]) {
		id = id[:i]
	}
	return id
}

func isDateSuffix(s string) bool {
	if len(s) != 8 {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
