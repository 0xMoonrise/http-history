package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// selection is the cursor mode of a message, to copy a part of it. It moves
// over whole lines, so text that is wrapped on the screen is copied unbroken.
type selection struct {
	pane     int
	ed       *editor // read only, holds the text and the cursor
	rows     []vrow  // one for each row of the pane
	marking  bool
	row, col int // where the selection started, if marking
}

func newSelection(i int, rows []row) *selection {
	s := &selection{pane: i, ed: &editor{goal: -1}}
	for _, r := range rows {
		text := []rune(r.plain)
		if !r.cont || len(s.ed.lines) == 0 {
			s.ed.lines = append(s.ed.lines, nil)
		}
		n := len(s.ed.lines) - 1
		from := len(s.ed.lines[n])
		s.ed.lines[n] = append(s.ed.lines[n], text...)
		s.rows = append(s.rows, vrow{n, from, from + len(text)})
	}
	return s
}

// openSelection starts at the current search match, or at the first row shown.
func (m *model) openSelection() {
	p := m.activePane()
	if len(p.rows) == 0 {
		return
	}
	s := newSelection(int(m.focus-onRequest), p.rows)
	_, h := m.paneSize()
	at, col := min(p.off, len(p.rows)-1), 0
	if p.hit >= p.off && p.hit < p.off+h {
		at = p.hit
		before, _, _ := strings.Cut(strings.ToLower(p.rows[at].plain), p.query)
		col = len([]rune(before))
	}
	s.ed.row, s.ed.col = s.rows[at].line, s.rows[at].from+col
	m.sel = s
}

// rewrap adapts the selection to a new render of the pane, for example after
// resizing. It ends if the text is not the same.
func (m *model) rewrap() {
	if m.sel == nil {
		return
	}
	s := newSelection(m.sel.pane, m.panes[m.sel.pane].rows)
	if len(s.rows) == 0 || s.ed.text() != m.sel.ed.text() {
		m.sel = nil
		return
	}
	m.sel.rows = s.rows
	m.showCursor()
}

// showCursor scrolls the pane as needed.
func (m *model) showCursor() {
	p := &m.panes[m.sel.pane]
	_, h := m.paneSize()
	cur := m.sel.ed.cursorRow(m.sel.rows)
	p.off = max(cur-h+1, min(p.off, cur))
	m.scroll(p, 0)
}

func (m *model) selectionKey(k string) tea.Cmd {
	s, e := m.sel, m.sel.ed
	switch k {
	case "?", "h":
		m.help, m.helpTop = true, 0
		return nil
	case "esc":
		m.sel = nil
		return nil
	case "c":
		text := s.text()
		if text == "" {
			m.say("nothing selected: hold shift while moving")
			return nil
		}
		m.sel = nil
		return copyCmd("selection", text)
	case "ctrl+a":
		s.marking, s.row, s.col = true, 0, 0
		e.row = len(e.lines) - 1
		e.col, e.goal = len(e.lines[e.row]), -1
		m.showCursor()
		return nil
	}

	move := strings.Replace(k, "shift+", "", 1)
	extend := move != k
	row, col := e.row, e.col
	_, page := m.paneSize()
	vertical := false
	switch move {
	case "left", "right":
		if s.marking && !extend { // like in any editor, go to that end of the selection
			r1, c1, r2, c2 := e.ordered(s.row, s.col)
			e.row, e.col = r1, c1
			if move == "right" {
				e.row, e.col = r2, c2
			}
		} else if move == "left" {
			e.row, e.col = e.before(e.row, e.col)
		} else {
			e.row, e.col = e.after(e.row, e.col)
		}
	case "ctrl+left":
		e.row, e.col = e.wordEdge(e.before, true)
	case "ctrl+right":
		e.row, e.col = e.wordEdge(e.after, false)
	case "home":
		e.col = 0
	case "end":
		e.col = len(e.lines[e.row])
	case "ctrl+home":
		e.row, e.col = 0, 0
	case "ctrl+end":
		e.row = len(e.lines) - 1
		e.col = len(e.lines[e.row])
	case "up", "down", "ctrl+up", "ctrl+down", "pgup", "pgdown":
		vertical = true
		delta := 1
		if strings.HasPrefix(move, "ctrl+") || strings.HasPrefix(move, "pg") {
			delta = page
		}
		if strings.HasSuffix(move, "up") {
			delta = -delta
		}
		e.moveIn(s.rows, delta)
	default:
		return nil
	}
	if !vertical {
		e.goal = -1
	}
	if extend && !s.marking {
		s.row, s.col = row, col
	}
	s.marking = extend
	m.showCursor()
	return nil
}

func (s *selection) text() string {
	if !s.marking {
		return ""
	}
	return string(s.ed.between(s.ed.ordered(s.row, s.col)))
}

// paint draws the selection and the cursor on row i of the pane.
func (s *selection) paint(line string, i int) string {
	v := s.rows[i]
	r1, c1, r2, c2 := s.ed.ordered(s.row, s.col)
	last := v.to == len(s.ed.lines[v.line])
	bg := sequence(bgSelect, true)
	cursor := -1
	if s.ed.cursorRow(s.rows) == i {
		cursor = s.ed.col - v.from
	}
	return paint(line, cursor, func(n int) string {
		col := v.from + n
		if !s.marking || col > v.to || col == v.to && !last { // one more cell stands for the line break
			return ""
		}
		if v.line < r1 || v.line == r1 && col < c1 || v.line > r2 || v.line == r2 && col >= c2 {
			return ""
		}
		return bg
	})
}
