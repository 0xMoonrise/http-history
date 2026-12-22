package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/0xMoonrise/http-history/internal/history"
)

// rulesPanel edits the scope, the blacklist and the extensions. Changes apply
// while typing, so the count of shown requests works as a preview.
type rulesPanel struct {
	fields [4]*editor // in the order of rulesTitles
	noise  bool       // hide background traffic
	focus  int        // a field, or noiseField
	before history.Rules
	err    error // the text shown is not valid, the last valid rules are in use
}

const noiseField = 4

var rulesTitles = [4]string{
	"Scope: show only URLs matching one of these regexes, one per line. Empty shows everything",
	"Blacklist: hide URLs matching one of these regexes, one per line",
	"Show only extensions, e.g. .php,.js,.jsx  Regexes work too: php\\d?  \"none\" is a path without extension",
	"Hide extensions, e.g. .map,.txt",
}

func (m *model) openRules() {
	r := m.rules
	p := &rulesPanel{before: r, noise: !r.ShowNoise}
	for i, text := range []string{r.Scope, r.Blacklist, r.OnlyExt, r.HideExt} {
		p.fields[i] = newEditor(text)
		p.fields[i].lang = ""
		p.fields[i].row = len(p.fields[i].lines) - 1
		p.fields[i].col = len(p.fields[i].lines[p.fields[i].row])
	}
	m.panel = p
}

func (p *rulesPanel) rules() history.Rules {
	return history.Rules{Scope: p.fields[0].text(), Blacklist: p.fields[1].text(),
		OnlyExt: p.fields[2].text(), HideExt: p.fields[3].text(), ShowNoise: !p.noise}
}

// setRules applies valid rules and keeps the current ones otherwise.
func (m *model) setRules(r history.Rules) error {
	matcher, err := r.Compile()
	if err != nil {
		return err
	}
	if r != m.rules {
		m.rules, m.matcher, m.pinned = r, matcher, 0
		m.refilter()
	}
	return nil
}

func (m *model) rulesKey(msg tea.KeyMsg) tea.Cmd {
	m.note = ""
	p := m.panel
	k := msg.String()
	switch k {
	case "esc", "ctrl+g":
		if p.err != nil {
			m.fail(fmt.Errorf("fix the error or press ctrl+r to go back to the previous rules: %w", p.err))
			return nil
		}
		m.panel = nil
		return m.selectionChanged()
	case "tab":
		p.focus = (p.focus + 1) % (noiseField + 1)
		return nil
	case "shift+tab":
		p.focus = (p.focus + noiseField) % (noiseField + 1)
		return nil
	case "ctrl+r":
		m.setRules(p.before)
		f := p.focus
		m.openRules()
		m.panel.focus = f
		m.say("previous rules restored")
		return nil
	}
	switch {
	case p.focus == noiseField:
		if k != " " && k != "enter" {
			return nil
		}
		p.noise = !p.noise
	case p.focus >= 2 && k == "enter": // single line fields
		p.focus++
		return nil
	default:
		p.fields[p.focus].key(msg, m.width-2, 5)
	}
	p.err = m.setRules(p.rules())
	return nil
}

// ruleForHost adds the host of e to the scope or to the blacklist.
func (m *model) ruleForHost(e *history.Entry, blacklist bool) tea.Cmd {
	r, rule, what := m.rules, history.HostRule(e.Host), "added to the scope"
	if blacklist {
		r.Blacklist, what = history.AddRule(r.Blacklist, rule), "blacklisted"
	} else {
		r.Scope = history.AddRule(r.Scope, rule)
	}
	if err := m.setRules(r); err != nil {
		m.fail(err)
		return nil
	}
	m.say(clean(e.Host) + " " + what + ", l edits the rules")
	return m.selectionChanged()
}

func (m *model) viewRules() string {
	p, h := m.panel, m.bodyHeight()
	free := max(h-8, 0) // 1 heading, 4 titles, 2 single line fields and the checkbox
	big := max(2, free*3/10)

	lines := []string{stHead.Render(fit(fmt.Sprintf("  Scope and filters    showing %d of %d", len(m.visible), len(m.entries)), m.width))}
	title := func(i int, s string) {
		st := stDim
		if p.focus == i {
			st = stActive
		}
		s = fit("─ "+s+" ", min(len([]rune(s))+3, m.width))
		lines = append(lines, st.Render(s+strings.Repeat("─", max(0, m.width-len([]rune(s))))))
	}
	for i, f := range p.fields {
		title(i, rulesTitles[i])
		height := 1
		if i < 2 {
			height = big
		}
		for _, l := range f.show(m.width-2, height, p.focus == i) {
			lines = append(lines, fit("  "+l, m.width))
		}
	}
	box := "[ ]"
	if p.noise {
		box = "[x]"
	}
	title(noiseField, box+" Hide background traffic of browsers and systems (space toggles)")
	for _, g := range history.Noise {
		text := [][]span{{{g.Name + ": ", colName}, {strings.Join(g.Patterns, "  "), colDim}}}
		for _, r := range wrap(text, m.width-3) {
			lines = append(lines, fit("  "+r.styled, m.width))
		}
	}
	for len(lines) < h {
		lines = append(lines, strings.Repeat(" ", m.width))
	}
	status := m.viewStatus()
	if p.err != nil && m.note == "" {
		status = stErr.Render(fit(clean(p.err.Error()), m.width))
	}
	keys := "tab next field  esc done  ctrl+r previous rules  ctrl+z undo  ctrl+o save   Hidden requests are still recorded"
	return strings.Join(append(lines[:h], status, stDim.Render(fit(keys, m.width))), "\n")
}
