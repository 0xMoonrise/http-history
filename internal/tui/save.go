package tui

import (
	"errors"
	"fmt"
	"os"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/0xMoonrise/http-history/internal/history"
	"github.com/0xMoonrise/http-history/internal/proxy"
	"github.com/0xMoonrise/http-history/internal/session"
)

func (m *model) restore(s *session.Session) {
	m.entries, m.index, m.curls, m.commands = s.Entries, s.Index, s.Curls, s.Commands
	if st := s.State; st != nil {
		m.filterText, m.filter = st.Filter, history.ParseFilter(st.Filter)
		m.hideStatic, m.newest, m.follow = st.HideStatic, st.Newest, st.Follow
		m.pretty, m.showCurl = st.Pretty, st.ShowCurl
		m.selected, m.focus = st.Selected, focus(st.Focus)
		m.panes[0].off, m.panes[1].off = st.Offsets[0], st.Offsets[1]
		m.lastState = *st
		if err := m.setRules(st.Rules); err != nil {
			m.fail(err)
		}
	}
	m.refilter()
}

func (m *model) state() session.State {
	return session.State{
		Filter: m.filterText, HideStatic: m.hideStatic, Newest: m.newest, Follow: m.follow,
		Pretty: m.pretty, ShowCurl: m.showCurl, Selected: m.selected, Focus: int(m.focus),
		Offsets: [2]int{m.panes[0].off, m.panes[1].off}, Rules: m.rules,
	}
}

// records is the whole session, for writing a new file.
func (m *model) records() []session.Record {
	m.commitEdit()
	var out []session.Record
	for _, e := range m.entries {
		out = append(out, session.EntryRecord(e))
		if c, ok := m.curls[e.ID]; ok {
			out = append(out, session.Record{Curl: &c})
		}
	}
	for i := range m.commands {
		out = append(out, session.Record{Command: &m.commands[i]})
	}
	st := m.state()
	return append(out, session.Record{State: &st})
}

// saveNow writes everything that changed since the last save.
func (m *model) saveNow(manual bool) tea.Cmd {
	if m.store == nil {
		return nil
	}
	m.commitEdit()
	if st := m.state(); st != m.lastState {
		m.lastState = st
		m.store.Put(session.Record{State: &st})
	}
	store := m.store
	return func() tea.Msg { return savedMsg{store.Flush(), manual} }
}

func (m *model) save(r session.Record) {
	if m.store != nil {
		m.store.Put(r)
	}
}

func (m *model) saveAs(path string) tea.Cmd {
	if path = strings.TrimSpace(path); path == "" {
		return nil
	}
	full, err := session.ExpandPath(path)
	if err != nil {
		m.fail(err)
		return nil
	}
	if _, err := os.Stat(full); err == nil {
		m.fail(fmt.Errorf("%s already exists, choose another name", full))
		return nil
	}
	st, _, err := session.Open(full)
	if err != nil {
		m.fail(err)
		return nil
	}
	m.store = st
	st.Put(m.records()...)
	return m.saveNow(true)
}

// absorb adds events to the model and to the file.
func (m *model) absorb(evs []proxy.Event) {
	for _, ev := range evs {
		if ev.Entry != nil {
			m.upsert(ev.Entry)
			m.save(session.EntryRecord(ev.Entry))
		}
		if ev.Err != "" {
			m.fail(errors.New(ev.Err))
		}
	}
}
