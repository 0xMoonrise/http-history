package tui

import (
	"strings"

	"github.com/0xMoonrise/http-history/internal/proxy"
)

func (m *model) openHelp() { m.help, m.helpTop = true, 0 }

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
