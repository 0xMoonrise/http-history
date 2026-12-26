package tui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/0xMoonrise/http-history/internal/history"
	"github.com/0xMoonrise/http-history/internal/proxy"
)

// settleTime is how long a request waits for its response before it is listed.
// Most static files are only known as such by the response, and without this
// they would show up for an instant and then vanish.
const settleTime = time.Second

func settling(e *history.Entry) bool {
	if !e.Pending() {
		return false
	}
	age := time.Since(e.Time)
	return age >= 0 && age < settleTime // negative if the clock was changed
}

// settledMsg has the IDs of requests that have waited for settleTime.
type settledMsg []int

// settleLater schedules another look at the requests that are not listed yet.
func settleLater(evs []proxy.Event) tea.Cmd {
	var ids settledMsg
	for _, ev := range evs {
		if ev.Entry != nil && settling(ev.Entry) {
			ids = append(ids, ev.Entry.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return tea.Tick(settleTime, func(time.Time) tea.Msg { return ids })
}

func (m *model) settle(ids settledMsg) tea.Cmd {
	changed := false
	for _, id := range ids {
		if e := m.entries[m.index[id]]; e.Pending() { // the others were listed when answered
			m.match(e)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return m.relist()
}

func (m *model) upsert(e *history.Entry) {
	m.classify(e)
	if i, ok := m.index[e.ID]; ok {
		m.entries[i] = e
		return
	}
	m.index[e.ID] = len(m.entries)
	m.entries = append(m.entries, e)
}

// classify decides whether e is hidden by the rules or as a static file, and
// whether it is listed.
func (m *model) classify(e *history.Entry) {
	static := m.hideStatic && history.IsStatic(e) && !m.matcher.Wants(e)
	e.Allowed = !static && m.matcher.Allows(e)
	m.match(e)
}

// match decides whether e, which may be allowed or not, is listed.
func (m *model) match(e *history.Entry) {
	e.Match = e.Allowed && !settling(e) && m.filter.Matches(e)
}

// reclassify must run when the rules change.
func (m *model) reclassify() {
	for _, e := range m.entries {
		m.classify(e)
	}
	m.rebuild()
}

func (m *model) setFilter(s string) {
	if s == m.filterText {
		return
	}
	m.filterText, m.filter = s, history.ParseFilter(s)
	for _, e := range m.entries {
		m.match(e)
	}
	m.rebuild()
}

// relist rebuilds the list and renders the messages if the selected entry is
// another one, or the same one with its response.
func (m *model) relist() tea.Cmd {
	before := m.current()
	m.rebuild()
	if m.current() == before {
		return nil
	}
	return m.selectionChanged()
}

// rebuild recomputes the visible list. It selects the latest entry when
// following, and otherwise keeps the selected one. A list scrolled away from the
// top stays still when entries arrive above it.
//
// Entries are numbered by arrival, skipping the ones that the rules hide. The
// filter does not count, so that searching does not change the numbers.
func (m *model) rebuild() {
	n := 0
	m.visible = m.visible[:0]
	for _, e := range m.entries {
		e.Number = 0
		if e.Allowed {
			n++
			e.Number = n
		}
		if e.Match {
			m.visible = append(m.visible, e)
		}
	}
	if m.newest {
		slices.Reverse(m.visible)
	}
	if m.following() {
		m.cursor = m.latest()
	} else if i := slices.IndexFunc(m.visible, func(e *history.Entry) bool { return e.ID == m.selected }); i >= 0 {
		if m.top > 0 {
			m.top += i - m.cursor
		}
		m.cursor = i
	}
	m.clampCursor()
}

// latest is the position of the most recent visible entry.
func (m *model) latest() int {
	if m.newest {
		return 0
	}
	return max(0, len(m.visible)-1)
}

// following reports whether new entries take the selection. It pauses while a
// message has the focus, so that it is not replaced while being read.
func (m *model) following() bool { return m.follow && m.focus == onList }

func (m *model) clampCursor() {
	m.cursor = max(0, min(m.cursor, len(m.visible)-1))
	h := m.listHeight()
	if m.cursor < m.top {
		m.top = m.cursor
	}
	if m.cursor >= m.top+h {
		m.top = m.cursor - h + 1
	}
	m.top = max(0, min(m.top, len(m.visible)-h))
}

func (m *model) current() *history.Entry {
	if m.cursor < len(m.visible) {
		return m.visible[m.cursor]
	}
	return nil
}

func (m *model) columns() (host, url int) {
	free := m.width - (6 + 8 + 2 + 5 + 9 + 7 + 8) - 2
	host = max(10, min(32, free/3))
	return host, max(free-host, 8)
}

// cells lays out one line of the list.
func (m *model) cells(id, method, host, url, params, status, length, mime, clock string) string {
	hostW, urlW := m.columns()
	return fit(right(id, 5)+" "+fit(method, 7)+" "+fit(host, hostW)+" "+fit(url, urlW)+" "+
		fit(params, 1)+" "+fit(status, 4)+" "+right(length, 8)+" "+fit(mime, 6)+" "+fit(clock, 8), m.width)
}

func (m *model) viewList() string {
	lines := []string{stHead.Render(m.cells("#", "Method", "Host", "URL", "P", "Code", "Length", "MIME", "Time"))}
	for i := m.top; i < m.top+m.listHeight(); i++ {
		switch {
		case i < len(m.visible):
			lines = append(lines, m.viewEntry(m.visible[i], i == m.cursor))
		case i == 0:
			lines = append(lines, stDim.Render(fit("  "+m.whyEmpty(), m.width)))
		default:
			lines = append(lines, strings.Repeat(" ", m.width))
		}
	}
	return strings.Join(lines, "\n")
}

// whyEmpty explains a list without entries.
func (m *model) whyEmpty() string {
	hidden := 0
	for _, e := range m.entries {
		if !settling(e) {
			hidden++
		}
	}
	switch {
	case hidden > 0:
		return fmt.Sprintf("no requests to show (%d hidden by filters)", hidden)
	case m.proxyAddr != "":
		return "waiting for traffic: set " + m.proxyAddr + " as the HTTP and HTTPS proxy, h for help"
	}
	return "no requests to show"
}

func (m *model) viewEntry(e *history.Entry, selected bool) string {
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
	number, method, host, url := strconv.Itoa(e.Number), clean(e.Method), clean(e.Origin()), clean(e.Path)
	if selected { // a single colour for the whole line
		st := stSelect
		if m.focus != onList {
			st = stSelDim
		}
		return st.Render(m.cells(number, method, host, url, params, status, length, e.MIME, clock))
	}
	return m.cells(number, colored(method, methodColor(e.Method)), colored(host, colDim), url,
		params, colored(status, statusColor(e.Status)), length, e.MIME, colored(clock, colDim))
}

func colored(s, color string) string { return sgr(color) + s + "\x1b[0m" }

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
