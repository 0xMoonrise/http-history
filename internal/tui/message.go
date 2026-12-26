package tui

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/0xMoonrise/http-history/internal/history"
)

// pane is a scrollable rendered message.
type pane struct {
	rows  []row
	off   int
	query string
	hit   int // row of the current search match, -1 if none
}

// formatted is the request and the response of an entry as coloured lines, not
// yet wrapped. Colouring is by far the slowest step, so the last ones are kept:
// zooming, resizing and going back to an entry only have to wrap them again.
type formatted struct {
	entry  *history.Entry // replaced, not modified, when the response arrives
	pretty bool
	lines  [2][][]span
}

const keepFormatted = 8

type (
	renderTick  int
	renderedMsg struct {
		id    int
		from  *formatted
		panes [2][]row
	}
)

// refresh schedules a render of the current entry and abandons the previous one.
// The short delay avoids highlighting every entry while scrolling through the list.
func (m *model) refresh() tea.Cmd {
	m.stopRender()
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
	var known *formatted
	for _, f := range m.formatted {
		if f.entry == e && f.pretty == m.pretty {
			known = f
		}
	}
	m.stopRender()
	var ctx context.Context
	ctx, m.stopRender = context.WithCancel(context.Background())
	id, pretty := m.renderID, m.pretty
	w, _ := m.paneSize()
	w-- // gutter for search matches
	return func() tea.Msg {
		f := known
		if f == nil {
			f = format(ctx, e, pretty)
		}
		if ctx.Err() != nil { // f may be incomplete
			return nil
		}
		return renderedMsg{id, f, [2][]row{wrap(f.lines[0], w), wrap(f.lines[1], w)}}
	}
}

func format(ctx context.Context, e *history.Entry, pretty bool) *formatted {
	f := &formatted{entry: e, pretty: pretty}
	f.lines[0] = messageLines(ctx, e.Req, true, pretty)
	if e.Note != "" {
		f.lines[1] = plainLines(clean(e.Note), colWarn)
	}
	if len(e.Resp) > 0 {
		f.lines[1] = append(f.lines[1], messageLines(ctx, e.Resp, false, pretty)...)
	} else if e.Pending() {
		f.lines[1] = plainLines("waiting for the response…", colDim)
	}
	return f
}

// rendered shows a finished render, unless something changed meanwhile.
func (m *model) rendered(msg renderedMsg) {
	if !slices.Contains(m.formatted, msg.from) {
		m.formatted = append(m.formatted, msg.from)
		if len(m.formatted) > keepFormatted {
			m.formatted = slices.Delete(m.formatted, 0, 1)
		}
	}
	if msg.id != m.renderID {
		return
	}
	for i := range m.panes {
		p := &m.panes[i]
		p.rows, p.hit = msg.panes[i], -1
		m.scroll(p, 0)
	}
	m.rewrap()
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

func (m *model) viewPane(i, w, h int) string {
	p := &m.panes[i]
	title := " " + [2]string{"Request", "Response"}[i] + " "
	selecting := m.sel != nil && m.sel.pane == i
	if selecting {
		title += "(cursor) "
	}
	if len(p.rows) > h {
		title += fmt.Sprintf("%d%% ", 100*(p.off+h)/len(p.rows))
	}
	st := stDim
	if m.focus == focus(i+1) {
		st = stActive
	}
	title = ansi.Truncate("─"+title, w, "…")
	lines := []string{st.Render(title + strings.Repeat("─", max(0, w-ansi.StringWidth(title))))}
	for j := p.off; j < p.off+h; j++ {
		if j >= len(p.rows) {
			lines = append(lines, strings.Repeat(" ", w))
			continue
		}
		gutter, line := " ", fit(p.rows[j].styled, w-1)
		if p.query != "" && strings.Contains(strings.ToLower(p.rows[j].plain), p.query) {
			line = markMatches(line, p.query)
			gutter = stDim.Render("▌")
			if j == p.hit {
				gutter = stActive.Render("▌")
			}
		}
		if selecting {
			line = m.sel.paint(fit(p.rows[j].styled, w-1), j)
		}
		lines = append(lines, gutter+line)
	}
	return strings.Join(lines, "\n")
}
