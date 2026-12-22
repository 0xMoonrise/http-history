package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/0xMoonrise/http-history/internal/history"
	"github.com/0xMoonrise/http-history/internal/session"
)

// script is the whole log as a shell script.
func (m *model) script() string {
	var sb strings.Builder
	for _, c := range m.commands {
		label := ""
		if i, ok := m.index[c.EntryID]; ok {
			label = " " + clean(m.entries[i].Method+" "+m.entries[i].URL())
		}
		fmt.Fprintf(&sb, "# %s  #%d%s\n%s\n\n", c.Time.Local().Format("2006-01-02 15:04:05"), c.EntryID, label, c.Text)
	}
	return sb.String()
}

// copyCommand copies a request's curl command and logs it.
func (m *model) copyCommand(e *history.Entry) tea.Cmd {
	text := m.command(e)
	logged := false
	for _, c := range m.commands {
		logged = logged || c.EntryID == e.ID && c.Text == text
	}
	if !logged {
		id := 1
		if n := len(m.commands); n > 0 {
			id = m.commands[n-1].ID + 1
		}
		c := session.Command{ID: id, EntryID: e.ID, Time: time.Now(), Text: text}
		m.commands = append(m.commands, c)
		m.save(session.Record{Command: &c})
	}
	return copyCmd("curl command", text)
}

func copyCmd(what, text string) tea.Cmd {
	return func() tea.Msg { return copiedMsg(what + " copied via " + copyText(text)) }
}

func (m *model) hasCommands(e *history.Entry) bool {
	for _, c := range m.commands {
		if c.EntryID == e.ID {
			return true
		}
	}
	return false
}

// ---- log view ----

func (m *model) logKey(k string) tea.Cmd {
	m.note = ""
	n := len(m.commands)
	switch k {
	case "esc", "q", "C":
		m.logOpen = false
		return m.refresh()
	case "j", "down":
		m.logCursor++
	case "k", "up":
		m.logCursor--
	case "g", "home":
		m.logCursor = 0
	case "G", "end":
		m.logCursor = n - 1
	case "pgdown", "ctrl+d", " ":
		m.logCursor += m.listHeight()
	case "pgup", "ctrl+u":
		m.logCursor -= m.listHeight()
	}
	m.logCursor = max(0, min(m.logCursor, n-1))
	if n == 0 {
		return nil
	}
	c := m.commands[m.logCursor]
	switch k {
	case "y":
		return copyCmd("curl command", c.Text)
	case "Y":
		return copyCmd(fmt.Sprintf("log of %d commands", n), m.script())
	case "d":
		m.commands = append(m.commands[:m.logCursor], m.commands[m.logCursor+1:]...)
		m.logCursor = max(0, min(m.logCursor, n-2))
		m.save(session.Record{Forget: c.ID})
		m.say("command deleted from the log")
	case "enter":
		i, ok := m.index[c.EntryID]
		if !ok {
			return nil
		}
		if !m.entries[i].Match { // hidden: drop the filters to show it
			m.hideStatic = false
			m.setFilter("")
			m.refilter()
		}
		m.logOpen, m.follow = false, false
		m.selected = 0
		for j, e := range m.visible {
			if e.ID == c.EntryID {
				m.cursor = j
			}
		}
		m.clampCursor()
		return m.selectionChanged()
	}
	return nil
}

func (m *model) viewLog() string {
	h := m.listHeight()
	top := max(0, m.logCursor-h+1)
	lines := []string{stHead.Render(fit(fmt.Sprintf("  %-19s  %5s  %s", "Copied", "#", "Command"), m.width))}
	for i := top; i < top+h; i++ {
		if i >= len(m.commands) {
			line := ""
			if len(m.commands) == 0 && i == 0 {
				line = "  no commands yet: y copies a request as curl and logs it here"
			}
			lines = append(lines, stDim.Render(fit(line, m.width)))
			continue
		}
		c := m.commands[i]
		one := strings.Join(strings.Fields(strings.ReplaceAll(clean(c.Text), "\\\n", " ")), " ")
		line := fit(fmt.Sprintf("  %s  %s  %s", c.Time.Local().Format("2006-01-02 15:04:05"), right(strconv.Itoa(c.EntryID), 5), one), m.width)
		if i == m.logCursor {
			line = stSelect.Render(line)
		}
		lines = append(lines, line)
	}
	lines = append(lines, stDim.Render("─ curl "+strings.Repeat("─", max(0, m.width-7))))
	var rows []row
	if m.logCursor < len(m.commands) {
		rows = wrap(highlight(clean(m.commands[m.logCursor].Text), "bash"), m.width-1)
	}
	for i := 0; i < m.bodyHeight()-h-2; i++ {
		s := ""
		if i < len(rows) {
			s = " " + rows[i].styled
		}
		lines = append(lines, fit(s, m.width))
	}
	keys := "j/k move  y copy  Y copy all as a script  enter go to request  d delete  esc close"
	return strings.Join(append(lines, m.viewStatus(), stDim.Render(fit(keys, m.width))), "\n")
}
