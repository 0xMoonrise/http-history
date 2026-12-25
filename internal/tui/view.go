package tui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/0xMoonrise/http-history/internal/history"
	"github.com/0xMoonrise/http-history/internal/proxy"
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
	if m.zoom || m.narrow() {
		i := 0
		if m.focus == onResponse {
			i = 1
		}
		parts = append(parts, m.viewPane(i, w, h))
	} else {
		sep := strings.TrimSuffix(strings.Repeat(stDim.Render("│")+"\n", h+1), "\n")
		parts = append(parts, lipgloss.JoinHorizontal(lipgloss.Top, m.viewPane(0, w, h), sep, m.viewPane(1, m.width-w-1, h)))
	}
	return strings.Join(append(parts, m.viewStatus()), "\n")
}

func (m *model) columns() (host, url int) {
	free := m.width - (6 + 8 + 2 + 5 + 9 + 7 + 8) - 2
	host = max(10, min(32, free/3))
	return host, max(free-host, 8)
}

func (m *model) viewList() string {
	hostW, urlW := m.columns()
	cells := func(id, method, host, url, params, status, length, mime, clock string) string {
		return fit(right(id, 5)+" "+fit(method, 7)+" "+fit(host, hostW)+" "+fit(url, urlW)+" "+
			fit(params, 1)+" "+fit(status, 4)+" "+right(length, 8)+" "+fit(mime, 6)+" "+fit(clock, 8), m.width)
	}
	lines := []string{stHead.Render(cells("#", "Method", "Host", "URL", "P", "Code", "Length", "MIME", "Time"))}
	for i := m.top; i < m.top+m.listHeight(); i++ {
		if i >= len(m.visible) {
			line := ""
			if i == 0 {
				line = "  no requests to show"
				if len(m.entries) == 0 && m.proxyAddr != "" {
					line = "  waiting for traffic: set " + m.proxyAddr + " as the HTTP and HTTPS proxy, h for help"
				}
				if len(m.entries) > 0 {
					line += fmt.Sprintf(" (%d hidden by filters)", len(m.entries))
				}
			}
			lines = append(lines, stDim.Render(fit(line, m.width)))
			continue
		}
		e := m.visible[i]
		status, length, clock, params := "", "", "", ""
		if e.Status > 0 {
			status = strconv.Itoa(e.Status)
			length = strconv.Itoa(e.Length)
		}
		if !e.Time.IsZero() {
			clock = e.Time.Local().Format("15:04:05")
		}
		if e.Params {
			params = "✓"
		}
		method, host, url := clean(e.Method), clean(e.Origin()), clean(e.Path)
		if i == m.cursor {
			st := stSelect
			if m.focus != onList {
				st = stSelDim
			}
			lines = append(lines, st.Render(cells(strconv.Itoa(e.Number), method, host, url, params, status, length, e.MIME, clock)))
			continue
		}
		color := func(s, c string) string { return sgr(c) + s + "\x1b[0m" }
		lines = append(lines, cells(strconv.Itoa(e.Number), color(fit(method, 7), methodColor(e.Method)), color(fit(host, hostW), colDim), url,
			params, color(status, statusColor(e.Status)), length, e.MIME, color(clock, colDim)))
	}
	return strings.Join(lines, "\n")
}

func methodColor(s string) string {
	switch s {
	case "GET":
		return colOK
	case "POST":
		return colMethod
	case "PUT", "PATCH":
		return colName
	case "DELETE":
		return colErr
	}
	return colRedir
}

func (m *model) viewPane(i, w, h int) string {
	p := &m.panes[i]
	title := " " + [2]string{"Request", "Response"}[i] + " "
	selecting := m.sel != nil && m.sel.pane == i
	if selecting {
		title += "(cursor) "
	}
	if len(p.rows) > h {
		title += fmt.Sprintf("%d%% ", 100*(p.off+h)/len(p.rows))
	}
	st := stDim
	if m.focus == focus(i+1) {
		st = stActive
	}
	title = ansi.Truncate("─"+title, w, "…")
	lines := []string{st.Render(title + strings.Repeat("─", max(0, w-ansi.StringWidth(title))))}
	for j := p.off; j < p.off+h; j++ {
		if j >= len(p.rows) {
			lines = append(lines, strings.Repeat(" ", w))
			continue
		}
		gutter, line := " ", fit(p.rows[j].styled, w-1)
		if p.query != "" && strings.Contains(strings.ToLower(p.rows[j].plain), p.query) {
			line = markMatches(line, p.query)
			gutter = stDim.Render("▌")
			if j == p.hit {
				gutter = stActive.Render("▌")
			}
		}
		if selecting {
			line = m.sel.paint(fit(p.rows[j].styled, w-1), j)
		}
		lines = append(lines, gutter+line)
	}
	return strings.Join(lines, "\n")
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

func (m *model) helpLines() []string {
	s := helpText
	if m.proxyAddr != "" {
		s += "\n\n  Proxy  " + m.proxyAddr + "\n  CA     " + m.caPath + "\n         or open http://" + proxy.OwnHost + "/ through the proxy"
	}
	return strings.Split(s, "\n")
}

// viewHelp leaves the last line for how to close it.
func (m *model) viewHelp() string {
	lines, h := m.helpLines(), max(m.height-1, 1)
	keys := "  any key closes"
	if len(lines) > h {
		lines = lines[m.helpTop:min(m.helpTop+h, len(lines))]
		keys = "  arrows and page keys scroll, any other key closes"
	}
	out := make([]string, h)
	copy(out, lines)
	for i := range out {
		out[i] = fit(out[i], m.width)
	}
	return strings.Join(append(out, stDim.Render(fit(keys, m.width))), "\n")
}

// helpKey scrolls the help if it does not fit, and otherwise closes it.
func (m *model) helpKey(k string) {
	h := max(m.height-1, 1)
	last := max(0, len(m.helpLines())-h)
	delta := 0
	switch k {
	case "down", "j":
		delta = 1
	case "up", "k":
		delta = -1
	case "pgdown", "ctrl+down", " ", "ctrl+d":
		delta = h
	case "pgup", "ctrl+up", "ctrl+u":
		delta = -h
	}
	if delta == 0 || last == 0 {
		m.help = false
		return
	}
	m.helpTop = max(0, min(m.helpTop+delta, last))
}

const helpText = `http-history

  Navigation
    j k, arrows        move / scroll           ctrl+d ctrl+u, g G
    ctrl+up ctrl+down  page up / down (also pgup pgdn)
    tab, left right    list / request / response
    J K                previous / next entry without leaving the message
    enter              open message, then zoom z   zoom     esc  back

  Filter (/ in the list, \ anywhere). All terms must match, - negates:
    login host:indeed status:4xx,500 method:post -mime:script
    path: ext: params:yes req:token resp:"csrf token"
    l  scope, blacklist, extensions and browser noise
    x  blacklist the host of the selected request    a  add it to the scope
    s  show/hide static files    o  reverse order    f  follow newest
    Following stops when you move away from the latest request, and resumes
    when you go back to it (g). It pauses while a message has the focus.

  Scope panel (l)
    tab  next field   ctrl+r  previous rules   ctrl+z  undo   esc  done

  Messages
    /  search   n N  next / previous match   p  pretty / raw
    v  open in $EDITOR   Y  copy raw message   u  copy URL
    ctrl+x  export the raw request to a .req file (tab completes the path)

  Copy
    c  in the list: copy the URL
       in a message: show a cursor to select a part of it
         arrows, home end         move, with ctrl by words / pages
         shift, ctrl+shift        select while moving    ctrl+a  select all
         c  copy the selection    esc  leave

  Session
    ctrl+o  save now. It is also saved every minute and on exit.
    h or ?  this help             q  quit`
