package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/0xMoonrise/http-history/internal/curl"
	"github.com/0xMoonrise/http-history/internal/history"
	"github.com/0xMoonrise/http-history/internal/session"
)

func (m *model) openEditor(e *history.Entry) {
	m.follow = false // keep the entry selected while editing
	ed := m.editors[e.ID]
	if ed == nil || strings.TrimSpace(ed.text()) != strings.TrimSpace(m.command(e)) {
		ed = newEditor(m.command(e))
		ed.undo = append(ed.undo, m.curls[e.ID].Undo...)
		m.editors[e.ID] = ed
	}
	m.editor, m.editID = ed, e.ID
}

// commitEdit stores the edited command. An empty one restores the original.
func (m *model) commitEdit() {
	if m.editor == nil {
		return
	}
	e := m.entries[m.index[m.editID]]
	text := strings.TrimSpace(m.editor.text())
	if text == strings.TrimSpace(curl.Command(e, m.curlArg)) {
		text = ""
	}
	if text == m.curls[e.ID].Text {
		return
	}
	undo := m.editor.undo
	undo = append([]session.Snapshot{}, undo[max(0, len(undo)-session.SavedUndo):]...)
	c := session.Curl{ID: e.ID, Text: text, Undo: undo}
	if text == "" {
		c.Undo = nil
		delete(m.curls, e.ID)
	} else {
		m.curls[e.ID] = c
	}
	m.save(session.Record{Curl: &c})
}

func (m *model) editorKey(msg tea.KeyMsg) tea.Cmd {
	m.note = ""
	e := m.entries[m.index[m.editID]]
	switch msg.String() {
	case "esc", "ctrl+g":
		m.commitEdit()
		m.editor = nil
		m.panes[0].off = 0
		return m.refresh()
	case "ctrl+s", "alt+w":
		m.commitEdit()
		return m.copyCommand(e)
	case "ctrl+x":
		m.commitEdit()
		return m.openExport(e)
	case "ctrl+r":
		m.editor.changing(false)
		m.editor.setText(curl.Command(e, m.curlArg))
		m.say("original command restored, ctrl+z undoes it")
		return nil
	}
	w, h := m.paneSize()
	m.editor.key(msg, w-1, h)
	return nil
}
