package app

import "github.com/charmbracelet/lipgloss"

type theme struct {
	divider  lipgloss.Style
	header   lipgloss.Style
	selected lipgloss.Style
	dim      lipgloss.Style
	working  lipgloss.Style
	waiting  lipgloss.Style
	idle     lipgloss.Style
	done     lipgloss.Style
	errored  lipgloss.Style
	footer   lipgloss.Style
	notice   lipgloss.Style

	// Status bar segments. Everything on the bar must carry the bar
	// background or the row shows holes.
	bar        lipgloss.Style // base: bar background, plain text
	barName    lipgloss.Style // the focused instance chip
	barLabel   lipgloss.Style // dim metric labels ("ctx", "out", ...)
	barValue   lipgloss.Style // metric values
	barDim     lipgloss.Style // separators and low-priority text
	barWorking lipgloss.Style
	barWaiting lipgloss.Style
	barIdle    lipgloss.Style
	barError   lipgloss.Style

	// focusBorder paints divider cells adjacent to the focused pane so the
	// active split reads at a glance.
	focusBorder lipgloss.Style

	dividerBar string // pre-rendered "│", written once per body row per frame
	barSep     string // pre-rendered bar segment separator
}

func defaultTheme() theme {
	t := theme{
		divider:  lipgloss.NewStyle().Foreground(lipgloss.Color("240")),
		header:   lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("245")),
		selected: lipgloss.NewStyle().Reverse(true),
		dim:      lipgloss.NewStyle().Foreground(lipgloss.Color("243")),
		working:  lipgloss.NewStyle().Foreground(lipgloss.Color("42")),
		waiting:  lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Bold(true),
		idle:     lipgloss.NewStyle().Foreground(lipgloss.Color("245")),
		done:     lipgloss.NewStyle().Foreground(lipgloss.Color("39")),
		errored:  lipgloss.NewStyle().Foreground(lipgloss.Color("196")),
		footer:   lipgloss.NewStyle().Foreground(lipgloss.Color("245")),
		notice:   lipgloss.NewStyle().Foreground(lipgloss.Color("214")),
		bar:      lipgloss.NewStyle().Background(lipgloss.Color("236")).Foreground(lipgloss.Color("250")),
	}
	barBg := lipgloss.Color("236")
	t.barName = lipgloss.NewStyle().Background(lipgloss.Color("31")).Foreground(lipgloss.Color("231")).Bold(true)
	t.barLabel = lipgloss.NewStyle().Background(barBg).Foreground(lipgloss.Color("244"))
	t.barValue = lipgloss.NewStyle().Background(barBg).Foreground(lipgloss.Color("253"))
	t.barDim = lipgloss.NewStyle().Background(barBg).Foreground(lipgloss.Color("241"))
	t.barWorking = lipgloss.NewStyle().Background(barBg).Foreground(lipgloss.Color("42"))
	t.barWaiting = lipgloss.NewStyle().Background(barBg).Foreground(lipgloss.Color("214")).Bold(true)
	t.barIdle = lipgloss.NewStyle().Background(barBg).Foreground(lipgloss.Color("245"))
	t.barError = lipgloss.NewStyle().Background(barBg).Foreground(lipgloss.Color("196"))
	t.focusBorder = lipgloss.NewStyle().Foreground(lipgloss.Color("39"))
	t.dividerBar = t.divider.Render("│")
	t.barSep = t.barDim.Render("  │  ")
	return t
}

// barStatusStyle colors a status word on the bar background.
func (t theme) barStatusStyle(status string) lipgloss.Style {
	switch status {
	case "waiting":
		return t.barWaiting
	case "idle", "shell":
		return t.barIdle
	case "done":
		return t.barIdle
	case "error":
		return t.barError
	default:
		return t.barWorking
	}
}

// glyphFor maps an instance's effective status to its sidebar glyph+style.
func (t theme) glyphFor(status string) (string, lipgloss.Style) {
	switch status {
	case "busy", "working":
		return "●", t.working
	case "waiting":
		return "◐", t.waiting
	case "idle":
		return "○", t.idle
	case "shell":
		return "$", t.idle
	case "exited", "done":
		return "✔", t.done
	case "crashed", "error":
		return "✕", t.errored
	default:
		return "●", t.working // plain "running" with no enrichment
	}
}
