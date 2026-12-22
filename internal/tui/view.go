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

func right(s string, w int) string { return strings.Repeat(" ", max(0, w-len(s))) + s }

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
	if m.logOpen {
		return m.viewLog()
	}
	var parts []string
	if !m.zoom {
		parts = append(parts, m.viewList())
	}
	w, h := m.paneSize()
	if m.zoom || m.narrow() || m.curlOnly() {
		i := 0
		if m.focus == onResponse && !m.curlOnly() {
			i = 1
		}
		parts = append(parts, m.viewPane(i, w, h))
	} else {
		sep := strings.TrimSuffix(strings.Repeat(stDim.Render("│")+"\n", h+1), "\n")
		parts = append(parts, lipgloss.JoinHorizontal(lipgloss.Top, m.viewPane(0, w, h), sep, m.viewPane(1, m.width-w-1, h)))
	}
	return strings.Join(append(parts, m.viewStatus(), m.viewKeys()), "\n")
}

func (m *model) columns() (host, url int) {
	free := m.width - (6 + 8 + 2 + 2 + 5 + 9 + 7 + 8) - 2
	host = max(10, min(32, free/3))
	return host, max(free-host, 8)
}

func (m *model) viewList() string {
	hostW, urlW := m.columns()
	cells := func(id, method, host, url, params, curl, status, length, mime, clock string) string {
		return fit(right(id, 5)+" "+fit(method, 7)+" "+fit(host, hostW)+" "+fit(url, urlW)+" "+
			fit(params, 1)+" "+fit(curl, 1)+" "+fit(status, 4)+" "+right(length, 8)+" "+fit(mime, 6)+" "+fit(clock, 8), m.width)
	}
	lines := []string{stHead.Render(cells("#", "Method", "Host", "URL", "P", "C", "Code", "Length", "MIME", "Time"))}
	for i := m.top; i < m.top+m.listHeight(); i++ {
		if i >= len(m.visible) {
			line := ""
			if i == 0 {
				line = "  no requests to show"
				if len(m.entries) == 0 && m.proxyAddr != "" {
					line = "  waiting for traffic: set " + m.proxyAddr + " as the HTTP and HTTPS proxy, ? for help"
				}
				if len(m.entries) > 0 {
					line += fmt.Sprintf(" (%d hidden by filters)", len(m.entries))
				}
			}
			lines = append(lines, stDim.Render(fit(line, m.width)))
			continue
		}
		e := m.visible[i]
		status, length, clock, params, curl := "", "", "", "", ""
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
		if m.curls[e.ID].Text != "" || m.hasCommands(e) {
			curl = "●"
		}
		method, host, url := clean(e.Method), clean(e.Origin()), clean(e.Path)
		if i == m.cursor {
			st := stSelect
			if m.focus != onList {
				st = stSelDim
			}
			lines = append(lines, st.Render(cells(strconv.Itoa(e.ID), method, host, url, params, curl, status, length, e.MIME, clock)))
			continue
		}
		color := func(s, c string) string { return sgr(c) + s + "\x1b[0m" }
		lines = append(lines, cells(strconv.Itoa(e.ID), color(fit(method, 7), methodColor(e.Method)), color(fit(host, hostW), colDim), url,
			params, color(curl, colMethod), color(status, statusColor(e.Status)), length, e.MIME, color(clock, colDim)))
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

func (m *model) paneTitle(i int) string {
	e := m.current()
	if i == 1 {
		return "Response"
	}
	edited := ""
	if e != nil && m.curls[e.ID].Text != "" {
		edited = " (edited)"
	}
	switch {
	case m.editor != nil:
		return "curl editor"
	case m.showCurl:
		return "curl" + edited
	}
	return "Request"
}

func (m *model) viewPane(i, w, h int) string {
	p := &m.panes[i]
	title := " " + m.paneTitle(i) + " "
	editing := i == 0 && m.editor != nil
	if len(p.rows) > h && !editing {
		title += fmt.Sprintf("%d%% ", 100*(p.off+h)/len(p.rows))
	}
	st := stDim
	if editing || m.editor == nil && m.focus == focus(i+1) {
		st = stActive
	}
	title = ansi.Truncate("─"+title, w, "…")
	lines := []string{st.Render(title + strings.Repeat("─", max(0, w-ansi.StringWidth(title))))}
	if editing {
		for _, l := range m.editor.view(w-1, h) {
			lines = append(lines, fit(" "+l, w))
		}
		return strings.Join(lines, "\n")
	}
	for j := p.off; j < p.off+h; j++ {
		if j >= len(p.rows) {
			lines = append(lines, strings.Repeat(" ", w))
			continue
		}
		gutter := " "
		if p.query != "" && strings.Contains(strings.ToLower(p.rows[j].plain), p.query) {
			gutter = stDim.Render("▌")
			if j == p.hit {
				gutter = stActive.Render("▌")
			}
		}
		lines = append(lines, fit(gutter+p.rows[j].styled, w))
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
	if n := len(m.commands); n > 0 {
		s += fmt.Sprintf("  %d curl", n)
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
	if m.follow {
		s += "  [follow]"
	}
	return fit(s, m.width)
}

func (m *model) viewKeys() string {
	keys := "/ filter  l scope  x blacklist host  tab pane  c curl view  y copy curl  e edit curl  C curl log  ctrl+x export  ctrl+o save  ? help  q quit"
	if m.focus != onList {
		keys = "/ search  n/N next/prev  J/K entry  z zoom  p pretty/raw  c curl view  y copy curl  e edit curl  ctrl+x export  esc list"
	}
	if m.editor != nil {
		keys = "ctrl+z undo  alt+z redo  ctrl+s copy and log  ctrl+r original  ctrl+o save  esc done  Emacs keys: ctrl+a/e/k/y, alt+f/b/d"
	}
	return stDim.Render(fit(keys, m.width))
}

func (m *model) viewHelp() string {
	s := helpText
	if m.proxyAddr != "" {
		s += "\n\n  Proxy  " + m.proxyAddr + "\n  CA     " + m.caPath + "\n         or open http://" + proxy.OwnHost + "/ through the proxy"
	}
	return s
}

const helpText = `http-history

  Navigation
    j k, arrows        move / scroll           ctrl+d ctrl+u, pgup pgdn, g G
    tab, left right    list / request / response
    J K                previous / next entry without leaving the message
    enter              open message, then zoom z   zoom     esc  back

  Filter (/ in the list, \ anywhere). All terms must match, - negates:
    login host:indeed status:4xx,500 method:post -mime:script
    path: ext: params:yes req:token resp:"csrf token"
    l  scope, blacklist, extensions and browser noise
    x  blacklist the host of the selected request    a  add it to the scope
    s  show/hide static files    o  reverse order    f  follow newest

  Messages
    /  search   n N  next / previous match   p  pretty / raw
    v  open in $EDITOR   Y  copy raw message   u  copy URL
    ctrl+x  export the raw request to a .req file (tab completes the path)

  curl
    c  show the request as curl    e  edit it (ctrl+s copy, esc done)
                                   ctrl+z undo, alt+z redo, ctrl+r original
    y  copy it and add it to the log
    C  log of copied commands: y copy, Y copy all, enter go to request, d delete

  Session
    ctrl+o  save now. It is also saved every minute and on exit.

  Press any key to close.`
