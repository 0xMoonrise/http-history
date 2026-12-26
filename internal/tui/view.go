package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/0xMoonrise/http-history/internal/history"
)

var (
	stHead   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#cdd6f4")).Background(lipgloss.Color("#313244"))
	stSelect = lipgloss.NewStyle().Foreground(lipgloss.Color("#1e1e2e")).Background(lipgloss.Color("#ffcc80"))
	stSelDim = lipgloss.NewStyle().Foreground(lipgloss.Color("#ffcc80")).Background(lipgloss.Color("#45475a"))
	stActive = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#ffb86c"))
	stDim    = lipgloss.NewStyle().Foreground(lipgloss.Color(colDim))
	stErr    = lipgloss.NewStyle().Foreground(lipgloss.Color(colErr))
	stOK     = lipgloss.NewStyle().Foreground(lipgloss.Color(colOK))
)

// fit pads or truncates to exactly w cells.
func fit(s string, w int) string {
	if n := ansi.StringWidth(s); n < w {
		return s + strings.Repeat(" ", w-n)
	} else if n == w {
		return s
	}
	s = ansi.Truncate(s, w, "…")
	return s + strings.Repeat(" ", max(0, w-ansi.StringWidth(s)))
}

func right(s string, w int) string { return strings.Repeat(" ", max(0, w-ansi.StringWidth(s))) + s }

func (m *model) View() string {
	if m.width == 0 {
		return ""
	}
	if m.help {
		return m.viewHelp()
	}
	if m.panel != nil {
		return m.viewRules()
	}
	var parts []string
	if !m.zoom {
		parts = append(parts, m.viewList())
	}
	w, h := m.paneSize()
	switch {
	case !m.zoom && !m.narrow():
		parts = append(parts, beside(m.viewPane(0, w, h), m.viewPane(1, m.width-w-1, h)))
	case m.focus == onResponse:
		parts = append(parts, m.viewPane(1, w, h))
	default:
		parts = append(parts, m.viewPane(0, w, h))
	}
	return strings.Join(append(parts, m.viewStatus()), "\n")
}

// beside joins two blocks of the same height, whose lines are already padded.
func beside(a, b string) string {
	left, right := strings.Split(a, "\n"), strings.Split(b, "\n")
	sep := stDim.Render("│")
	for i := range left {
		left[i] += sep + right[i]
	}
	return strings.Join(left, "\n")
}

func (m *model) viewStatus() string {
	if m.inputFor != "" {
		return ansi.Truncate(m.input.View(), m.width, "")
	}
	if m.note != "" {
		st := stOK
		if m.noteErr {
			st = stErr
		}
		return st.Render(fit(strings.ReplaceAll(clean(m.note), "\n", " "), m.width))
	}
	s := fmt.Sprintf("%d/%d  %s", len(m.visible), len(m.entries), m.source)
	if m.store != nil {
		s += "  " + m.store.Path
		if m.store.Dirty() {
			s += " (unsaved changes)"
		} else if !m.savedAt.IsZero() {
			s += " (saved " + m.savedAt.Format("15:04") + ")"
		}
	} else {
		s += "  [not saved]"
	}
	if m.filterText != "" {
		s += "  filter: " + m.filterText
	}
	if r := m.rules; r != (history.Rules{ShowNoise: r.ShowNoise}) {
		s += "  [scope rules]"
	}
	if m.hideStatic {
		s += "  [static hidden]"
	}
	if m.following() {
		s += "  [follow]"
	} else if m.follow {
		s += "  [follow paused]"
	}
	return fit(s, m.width)
}
