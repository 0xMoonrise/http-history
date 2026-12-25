package tui

import (
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/0xMoonrise/http-history/internal/history"
	"github.com/0xMoonrise/http-history/internal/proxy"
	"github.com/0xMoonrise/http-history/internal/session"
)

type focus int

const (
	onList focus = iota
	onRequest
	onResponse
)

// pane is a scrollable rendered message.
type pane struct {
	rows  []row
	off   int
	query string
	hit   int // row of the current search match, -1 if none
}

type model struct {
	events    *proxy.Queue
	store     *session.Store // nil until the session has a file
	source    string
	proxyAddr string
	caPath    string

	entries []*history.Entry // by arrival
	index   map[int]int
	visible []*history.Entry

	filterText string
	filter     history.Filter
	hideStatic bool
	rules      history.Rules
	matcher    history.Matcher // compiled rules
	panel      *rulesPanel     // not nil while editing the rules
	newest     bool            // newest first
	follow     bool            // keep the latest entry selected, see following

	cursor, top int
	selected    int // entry ID, 0 if none

	focus    focus
	zoom     bool
	pretty   bool
	help     bool
	helpTop  int        // first line shown of the help
	panes    [2]pane    // request, response
	sel      *selection // not nil while selecting text in a message
	renderID int        // identifies the latest render

	input     textinput.Model
	inputFor  string // "", "filter", "search" or the question being asked
	prevInput string

	width, height int
	note          string
	noteErr       bool
	lastState     session.State // as last saved
	savedAt       time.Time
	exportID      int    // entry being exported
	exportDir     string // last directory used
	overwrite     string // existing file, once the user has been warned
	quitting      bool   // asked to confirm quitting without saving
}

type (
	eventsMsg   []proxy.Event
	renderTick  int
	renderedMsg struct {
		id    int
		panes [2][]row
	}
	viewedMsg struct {
		file string
		err  error
	}
	copiedMsg    string
	autosaveTick struct{}
	savedMsg     struct {
		err    error
		manual bool
	}
)

func newModel(events *proxy.Queue) *model {
	return &model{
		events: events, index: map[int]int{},
		hideStatic: true, newest: true, follow: true, pretty: true,
		panes: [2]pane{{hit: -1}, {hit: -1}},
		input: textinput.New(),
	}
}

func (m *model) Init() tea.Cmd { return tea.Batch(m.nextEvents(), autosave()) }

func autosave() tea.Cmd {
	return tea.Tick(session.AutosaveEvery, func(time.Time) tea.Msg { return autosaveTick{} })
}

func (m *model) nextEvents() tea.Cmd {
	return func() tea.Msg { return eventsMsg(m.events.Take()) }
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
// whether it matches the filter.
func (m *model) classify(e *history.Entry) {
	static := m.hideStatic && history.IsStatic(e) && !m.matcher.Wants(e)
	e.Allowed = !static && m.matcher.Allows(e)
	e.Match = e.Allowed && m.filter.Matches(e)
}

func (m *model) refilter() {
	for _, e := range m.entries {
		m.classify(e)
	}
	m.rebuild()
}

// rebuild recomputes the visible list. It selects the latest entry when
// following, and otherwise keeps the selected one. A list scrolled away from the
// top stays still when entries arrive above it.
//
// Entries are numbered by arrival, skipping the ones that the rules hide. The
// filter does not count, so that searching does not change the numbers.
func (m *model) rebuild() {
	n := 0
	for _, e := range m.entries {
		e.Number = 0
		if e.Allowed {
			n++
			e.Number = n
		}
	}
	m.visible = m.visible[:0]
	for i := range m.entries {
		e := m.entries[i]
		if m.newest {
			e = m.entries[len(m.entries)-1-i]
		}
		if e.Match {
			m.visible = append(m.visible, e)
		}
	}
	if m.following() {
		m.cursor = m.latest()
	} else {
		for i, e := range m.visible {
			if e.ID == m.selected {
				if m.top > 0 {
					m.top += i - m.cursor
				}
				m.cursor = i
				break
			}
		}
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

func (m *model) narrow() bool { return m.width < 110 }

// bodyHeight excludes the status line.
func (m *model) bodyHeight() int { return max(m.height-1, 4) }

func (m *model) listHeight() int { return max(m.bodyHeight()*2/5-1, 1) } // minus column titles

func (m *model) paneSize() (w, h int) {
	w, h = m.width, m.bodyHeight()-1
	if !m.zoom {
		h -= m.listHeight() + 1
		if !m.narrow() {
			w = (m.width - 1) / 2
		}
	}
	return max(w, 10), max(h, 1)
}

// refresh schedules a render of the current entry. The short delay avoids
// highlighting every entry while scrolling through the list.
func (m *model) refresh() tea.Cmd {
	m.renderID++
	id := m.renderID
	return tea.Tick(20*time.Millisecond, func(time.Time) tea.Msg { return renderTick(id) })
}

func (m *model) render() tea.Cmd {
	e := m.current()
	if e == nil || m.width == 0 {
		m.panes, m.sel = [2]pane{{hit: -1}, {hit: -1}}, nil
		return nil
	}
	id, pretty := m.renderID, m.pretty
	w, _ := m.paneSize()
	w-- // gutter for search matches
	return func() tea.Msg {
		out := renderedMsg{id: id}
		out.panes[0] = renderMessage(e.Req, true, pretty, w)
		if e.Note != "" {
			out.panes[1] = wrap(plainLines(clean(e.Note), colWarn), w)
		}
		if len(e.Resp) > 0 {
			out.panes[1] = append(out.panes[1], renderMessage(e.Resp, false, pretty, w)...)
		} else if e.Note == "" {
			out.panes[1] = wrap(plainLines("waiting for the response…", colDim), w)
		}
		return out
	}
}
