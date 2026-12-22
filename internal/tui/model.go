package tui

import (
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/0xMoonrise/http-history/internal/curl"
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
	curlArg   string

	entries  []*history.Entry // by arrival
	index    map[int]int
	visible  []*history.Entry
	curls    map[int]session.Curl // edited commands by entry ID
	commands []session.Command    // log of copied commands

	editor    *editor         // not nil while editing a command
	editID    int             // entry whose command is being edited
	editors   map[int]*editor // closed editors keep their undo history
	logOpen   bool
	logCursor int

	filterText string
	filter     history.Filter
	hideStatic bool
	rules      history.Rules
	matcher    history.Matcher // compiled rules
	pinned     int             // entry shown despite the filters, 0 if none
	panel      *rulesPanel     // not nil while editing the rules
	newest     bool            // newest first
	follow     bool

	cursor, top int
	selected    int // entry ID, 0 if none

	focus    focus
	zoom     bool
	pretty   bool
	showCurl bool // request pane shows the curl command
	help     bool
	panes    [2]pane // request, response
	renderID int     // identifies the latest render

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

func newModel(events *proxy.Queue, curlArgs string) *model {
	return &model{
		events: events, curlArg: curlArgs,
		index: map[int]int{}, curls: map[int]session.Curl{}, editors: map[int]*editor{},
		hideStatic: true, newest: true, pretty: true,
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
	e.Match = m.accepts(e)
	if i, ok := m.index[e.ID]; ok {
		m.entries[i] = e
		return
	}
	m.index[e.ID] = len(m.entries)
	m.entries = append(m.entries, e)
}

func (m *model) accepts(e *history.Entry) bool {
	if e.ID == m.pinned {
		return true
	}
	static := m.hideStatic && history.IsStatic(e) && !m.matcher.Wants(e)
	return !static && m.matcher.Allows(e) && m.filter.Matches(e)
}

func (m *model) refilter() {
	for _, e := range m.entries {
		e.Match = m.accepts(e)
	}
	m.rebuild()
}

// rebuild recomputes the visible list, keeping the selected entry in place.
func (m *model) rebuild() {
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
	if m.follow {
		m.cursor = 0
		if !m.newest {
			m.cursor = len(m.visible) - 1
		}
	} else {
		for i, e := range m.visible {
			if e.ID == m.selected {
				m.cursor = i
				break
			}
		}
	}
	m.clampCursor()
}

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

// command is the curl command for e, including the user's edits.
func (m *model) command(e *history.Entry) string {
	if c, ok := m.curls[e.ID]; ok {
		return c.Text
	}
	return curl.Command(e, m.curlArg)
}

// curlOnly reports whether the curl command takes the place of both messages.
func (m *model) curlOnly() bool { return m.editor != nil || m.showCurl }

func (m *model) narrow() bool { return m.width < 110 }

// bodyHeight excludes the status and help lines.
func (m *model) bodyHeight() int { return max(m.height-2, 4) }

func (m *model) listHeight() int { return max(m.bodyHeight()*2/5-1, 1) } // minus column titles

func (m *model) paneSize() (w, h int) {
	w, h = m.width, m.bodyHeight()-1
	if m.curlOnly() && !m.zoom {
		return max(w, 10), max(h-m.listHeight()-1, 1)
	}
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
		m.panes = [2]pane{{hit: -1}, {hit: -1}}
		return nil
	}
	id, pretty, showCurl := m.renderID, m.pretty, m.showCurl
	w, _ := m.paneSize()
	w-- // gutter for search matches
	cmd := ""
	if showCurl {
		cmd = m.command(e)
	}
	return func() tea.Msg {
		out := renderedMsg{id: id}
		if showCurl {
			out.panes[0] = wrap(highlight(clean(cmd), "bash"), w)
		} else {
			out.panes[0] = renderMessage(e.Req, true, pretty, w)
		}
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
