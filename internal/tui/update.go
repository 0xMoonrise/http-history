package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/0xMoonrise/http-history/internal/history"
	"github.com/0xMoonrise/http-history/internal/httpmsg"
)

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.helpTop = 0
		m.input.Width = max(msg.Width-24, 10)
		m.clampCursor()
		return m, m.refresh()

	case eventsMsg:
		before := m.current()
		m.absorb(msg)
		m.rebuild()
		cmd := m.nextEvents()
		if m.current() != before {
			cmd = tea.Batch(cmd, m.selectionChanged())
		}
		return m, cmd

	case renderTick:
		if int(msg) == m.renderID {
			return m, m.render()
		}

	case renderedMsg:
		if msg.id == m.renderID {
			for i := range m.panes {
				p := &m.panes[i]
				p.rows = msg.panes[i]
				p.hit = -1
				m.scroll(p, 0)
			}
			m.rewrap()
		}

	case autosaveTick:
		return m, tea.Batch(m.saveNow(false), autosave())

	case savedMsg:
		if msg.err != nil {
			m.fail(fmt.Errorf("saving: %w", msg.err))
			return m, nil
		}
		m.savedAt = time.Now()
		if msg.manual {
			m.say("saved to " + m.store.Path)
		}

	case viewedMsg:
		os.RemoveAll(filepath.Dir(msg.file))
		if msg.err != nil {
			m.fail(fmt.Errorf("editor: %w", msg.err))
		}

	case copiedMsg:
		m.say(string(msg))

	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			return m, m.quit()
		}
		if msg.String() == "ctrl+o" && m.inputFor == "" {
			if m.store == nil {
				return m, m.openInput("save as", "")
			}
			return m, m.saveNow(true)
		}
		if m.inputFor != "" {
			return m, m.inputKey(msg)
		}
		if m.panel != nil {
			return m, m.rulesKey(msg)
		}
		if msg.Type == tea.KeyRunes && len(msg.Runes) > 1 && !msg.Paste {
			// Fast key repeat arrives as a single message.
			var cmds []tea.Cmd
			for _, r := range msg.Runes {
				one := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}
				switch {
				case m.panel != nil:
					cmds = append(cmds, m.rulesKey(one))
				case m.inputFor != "":
					cmds = append(cmds, m.inputKey(one))
				default:
					cmds = append(cmds, m.key(string(r)))
				}
			}
			return m, tea.Batch(cmds...)
		}
		if msg.Paste {
			return m, nil
		}
		return m, m.key(msg.String())
	}
	return m, nil
}

// quit asks once if there is something that would be lost.
func (m *model) quit() tea.Cmd {
	if m.store == nil && len(m.entries) > 0 && !m.quitting {
		m.fail(fmt.Errorf("%d requests are not saved: ctrl+o saves them to a file, q again quits", len(m.entries)))
		m.quitting = true
		return nil
	}
	return tea.Quit
}

func (m *model) say(s string) { m.note, m.noteErr = s, false }

func (m *model) fail(err error) { m.note, m.noteErr = err.Error(), true }

// selectionChanged must run whenever the entry under the cursor changes.
func (m *model) selectionChanged() tea.Cmd {
	id := 0
	if e := m.current(); e != nil {
		id = e.ID
	}
	if id != m.selected {
		m.panes[0].off, m.panes[1].off = 0, 0
	}
	m.selected = id
	return m.refresh()
}

func (m *model) inputKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "esc":
		if m.inputFor == "filter" {
			m.setFilter(m.prevInput)
		}
		m.closeInput()
		return m.selectionChanged()
	case "enter":
		text := m.input.Value()
		if m.inputFor == "filter" {
			m.setFilter(text)
			m.closeInput()
			return m.selectionChanged()
		}
		if m.inputFor == exportPrompt {
			if m.exportRequest(text) {
				m.closeInput()
			}
			return nil
		}
		kind := m.inputFor
		m.closeInput()
		if kind == "save as" {
			return m.saveAs(text)
		}
		p := m.activePane()
		p.query, p.hit = strings.ToLower(text), -1
		m.findNext(p, 1)
		return nil
	case "tab":
		if m.asksPath() {
			m.input.SetValue(completePath(m.input.Value()))
			m.input.CursorEnd()
		}
		return nil
	}
	before := m.input.Value()
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	if m.asksPath() && m.input.Value() != before {
		m.overwrite = ""
		m.input.Prompt = m.inputFor + ": "
	}
	if m.inputFor == "filter" && !history.ParseFilter(m.input.Value()).Slow() {
		m.setFilter(m.input.Value())
		return tea.Batch(cmd, m.selectionChanged())
	}
	return cmd
}

func (m *model) setFilter(s string) {
	if s != m.filterText {
		m.filterText, m.filter = s, history.ParseFilter(s)
		m.refilter()
	}
}

func (m *model) openInput(kind, value string) tea.Cmd {
	m.note = ""
	m.inputFor, m.prevInput = kind, value
	m.input.Prompt = kind + ": "
	m.input.SetValue(value)
	m.input.CursorEnd()
	return m.input.Focus()
}

func (m *model) asksPath() bool { return m.inputFor == exportPrompt || m.inputFor == "save as" }

func (m *model) closeInput() {
	m.inputFor = ""
	m.input.Blur()
}

func (m *model) activePane() *pane {
	if m.focus == onResponse {
		return &m.panes[1]
	}
	return &m.panes[0]
}

func (m *model) scroll(p *pane, delta int) {
	_, h := m.paneSize()
	p.off = max(0, min(p.off+delta, len(p.rows)-h))
}

func (m *model) findNext(p *pane, dir int) {
	if p.query == "" || len(p.rows) == 0 {
		return
	}
	n := len(p.rows)
	start := p.hit
	if start < 0 {
		start = p.off - dir
	}
	for i := 1; i <= n; i++ {
		j := ((start+dir*i)%n + n) % n
		if strings.Contains(strings.ToLower(p.rows[j].plain), p.query) {
			_, h := m.paneSize()
			p.hit, p.off = j, j-h/3
			m.scroll(p, 0)
			m.say("match on line " + strconv.Itoa(j+1))
			return
		}
	}
	m.fail(fmt.Errorf("not found: %s", p.query))
}

func (m *model) move(delta int) tea.Cmd {
	if m.focus != onList {
		m.scroll(m.activePane(), delta)
		return nil
	}
	m.cursor += delta
	m.clampCursor()
	m.follow = m.cursor == m.latest() // leaving the latest entry stops following, returning resumes
	return m.selectionChanged()
}

func (m *model) setFocus(f focus) tea.Cmd {
	var cmd tea.Cmd
	m.focus = f
	if f == onList && m.zoom {
		m.zoom = false
		m.clampCursor()
		cmd = m.refresh()
	}
	if m.following() && m.cursor != m.latest() { // catch up with what arrived meanwhile
		m.cursor = m.latest()
		m.clampCursor()
		cmd = m.selectionChanged()
	}
	return cmd
}

func (m *model) key(k string) tea.Cmd {
	if m.help {
		m.helpKey(k)
		return nil
	}
	m.note = ""
	if m.sel != nil {
		return m.selectionKey(k)
	}
	if k != "q" {
		m.quitting = false
	}
	page := m.listHeight()
	if m.focus != onList {
		_, page = m.paneSize()
	}
	switch k {
	case "q":
		return m.quit()
	case "?", "h":
		m.help, m.helpTop = true, 0
	case "j", "down":
		return m.move(1)
	case "k", "up":
		return m.move(-1)
	case "ctrl+d":
		return m.move(page / 2)
	case "ctrl+u":
		return m.move(-page / 2)
	case "pgdown", "ctrl+down", " ", "ctrl+v":
		return m.move(page)
	case "pgup", "ctrl+up", "alt+v":
		return m.move(-page)
	case "g", "home", "alt+<":
		return m.move(-1 << 30)
	case "G", "end", "alt+>":
		return m.move(1 << 30)
	case "J": // change entry while reading a message
		f := m.focus
		m.focus = onList
		cmd := m.move(1)
		m.focus = f
		return cmd
	case "K":
		f := m.focus
		m.focus = onList
		cmd := m.move(-1)
		m.focus = f
		return cmd
	case "tab":
		return m.cycle(1)
	case "shift+tab":
		return m.cycle(2)
	case "l":
		m.openRules()
	case "left": // both arrows go around: list, request, response
		return m.setFocus((m.focus + 2) % 3)
	case "right":
		return m.setFocus((m.focus + 1) % 3)
	case "enter":
		if m.focus == onList {
			return m.setFocus(onRequest)
		}
		return m.toggleZoom()
	case "z":
		return m.toggleZoom()
	case "esc":
		if m.focus != onList {
			return m.setFocus(onList)
		}
		if m.filterText != "" {
			m.setFilter("")
			return m.selectionChanged()
		}
	case "/":
		if m.focus == onList {
			return m.openInput("filter", m.filterText)
		}
		return m.openInput("search", "")
	case "\\":
		return m.openInput("filter", m.filterText)
	case "n":
		m.findNext(m.activePane(), 1)
	case "N":
		m.findNext(m.activePane(), -1)
	case "s":
		m.hideStatic = !m.hideStatic
		m.refilter()
		return m.selectionChanged()
	case "o":
		m.newest = !m.newest
		m.rebuild()
		return m.selectionChanged()
	case "f":
		m.follow = !m.follow
		m.rebuild()
		return m.selectionChanged()
	case "p":
		m.pretty = !m.pretty
		return m.refresh()
	}

	e := m.current()
	if e == nil {
		return nil
	}
	switch k {
	case "a", "x":
		if m.focus == onList {
			return m.ruleForHost(e, k == "x")
		}
	case "c":
		if m.focus == onList {
			return copyCmd("URL", e.URL())
		}
		m.openSelection()
	case "Y":
		if m.focus == onResponse {
			return copyCmd("raw response", string(e.Resp))
		}
		return copyCmd("raw request", string(e.Req))
	case "u":
		return copyCmd("URL", e.URL())
	case "ctrl+x":
		return m.openExport(e)
	case "v":
		return m.view(e)
	}
	return nil
}

func (m *model) cycle(step int) tea.Cmd {
	n := focus(3)
	if m.zoom { // stay between request and response
		return m.setFocus(onRequest + onResponse - m.focus)
	}
	return m.setFocus((m.focus + focus(step)) % n)
}

func (m *model) toggleZoom() tea.Cmd {
	m.zoom = !m.zoom
	if m.focus == onList {
		m.focus = onRequest
	}
	m.clampCursor()
	return m.refresh()
}

// view opens the focused message, unmodified except for body decoding, in the editor.
func (m *model) view(e *history.Entry) tea.Cmd {
	raw := e.Req
	if m.focus == onResponse {
		raw = e.Resp
	}
	msg := httpmsg.Parse(raw)
	data := append(append([]byte{}, raw[:len(raw)-len(msg.Body)]...), msg.Decoded()...)
	file, err := tempFile(fmt.Sprintf("message-%d.http", e.Number), data)
	if err != nil {
		m.fail(err)
		return nil
	}
	return tea.ExecProcess(editorCommand(file), func(err error) tea.Msg { return viewedMsg{file, err} })
}
