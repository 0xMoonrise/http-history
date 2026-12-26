package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/0xMoonrise/http-history/internal/history"
)

// The questions asked on the last line, by their text.
const (
	filterPrompt = "filter"
	searchPrompt = "search"
	savePrompt   = "save as"
	exportPrompt = "export request to"
)

func (m *model) openInput(kind, value string) tea.Cmd {
	m.note = ""
	m.inputFor, m.prevInput = kind, value
	m.input.Prompt = kind + ": "
	m.input.SetValue(value)
	m.input.CursorEnd()
	return m.input.Focus()
}

func (m *model) closeInput() {
	m.inputFor = ""
	m.input.Blur()
}

func (m *model) asksPath() bool { return m.inputFor == exportPrompt || m.inputFor == savePrompt }

func (m *model) inputKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "esc":
		if m.inputFor == filterPrompt {
			m.setFilter(m.prevInput)
		}
		m.closeInput()
		return m.selectionChanged()
	case "enter":
		return m.answer(m.inputFor, m.input.Value())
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
	text := m.input.Value()
	if m.asksPath() && text != before {
		m.overwrite = ""
		m.input.Prompt = m.inputFor + ": "
	}
	if m.inputFor == filterPrompt && text != before && !history.ParseFilter(text).Slow() {
		m.setFilter(text)
		return tea.Batch(cmd, m.selectionChanged())
	}
	return cmd
}

// answer acts on the text entered at a prompt.
func (m *model) answer(prompt, text string) tea.Cmd {
	if prompt == exportPrompt && !m.exportRequest(text) {
		return nil // the file exists: keep asking
	}
	m.closeInput()
	switch prompt {
	case filterPrompt:
		m.setFilter(text)
		return m.selectionChanged()
	case savePrompt:
		return m.saveAs(text)
	case searchPrompt:
		p := m.activePane()
		p.query, p.hit = strings.ToLower(text), -1
		m.findNext(p, 1)
	}
	return nil
}
