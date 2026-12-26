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

	focus      focus
	zoom       bool
	pretty     bool
	help       bool
	helpTop    int          // first line shown of the help
	panes      [2]pane      // request, response
	sel        *selection   // not nil while selecting text in a message
	renderID   int          // identifies the latest render
	stopRender func()       // abandons the render in progress
	formatted  []*formatted // latest ones, oldest first

	input     textinput.Model
	inputFor  string // the prompt being shown, "" if none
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
	eventsMsg []proxy.Event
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
		events: events, index: map[int]int{}, stopRender: func() {},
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
