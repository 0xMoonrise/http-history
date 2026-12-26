package tui

import (
	"fmt"
	"os"
	"path/filepath"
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
		m.absorb(msg)
		return m, tea.Batch(m.nextEvents(), settleLater(msg), m.relist())

	case settledMsg:
		return m, m.settle(msg)

	case renderTick:
		if int(msg) == m.renderID {
			return m, m.render()
		}

	case renderedMsg:
		m.rendered(msg)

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
		return m, m.keyMsg(msg)
	}
	return m, nil
}

// keyMsg hands a key press to whatever is being shown.
func (m *model) keyMsg(msg tea.KeyMsg) tea.Cmd {
	switch k := msg.String(); {
	case k == "ctrl+c":
		return m.quit()
	case m.inputFor != "":
		return m.inputKey(msg)
	case k == "ctrl+o":
		if m.store == nil {
			return m.openInput(savePrompt, "")
		}
		return m.saveNow(true)
	case m.panel != nil:
		return m.rulesKey(msg)
	case msg.Paste:
		return nil
	case msg.Type == tea.KeyRunes && len(msg.Runes) > 1: // fast key repeat arrives as a single message
		var cmds []tea.Cmd
		for _, r := range msg.Runes {
			cmds = append(cmds, m.keyMsg(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}))
		}
		return tea.Batch(cmds...)
	default:
		return m.key(k)
	}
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

// moveEntry changes the entry while reading a message.
func (m *model) moveEntry(delta int) tea.Cmd {
	f := m.focus
	m.focus = onList
	defer func() { m.focus = f }()
	return m.move(delta)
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
		m.openHelp()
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
	case "J":
		return m.moveEntry(1)
	case "K":
		return m.moveEntry(-1)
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
			return m.openInput(filterPrompt, m.filterText)
		}
		return m.openInput(searchPrompt, "")
	case "\\":
		return m.openInput(filterPrompt, m.filterText)
	case "n":
		m.findNext(m.activePane(), 1)
	case "N":
		m.findNext(m.activePane(), -1)
	case "s":
		m.hideStatic = !m.hideStatic
		m.reclassify()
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

// cycle moves the focus by step places.
func (m *model) cycle(step focus) tea.Cmd {
	if m.zoom { // stay between request and response
		return m.setFocus(onRequest + onResponse - m.focus)
	}
	return m.setFocus((m.focus + step) % 3)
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
