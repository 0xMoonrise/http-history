package tui

import (
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"

	"github.com/0xMoonrise/http-history/internal/session"
)

const maxEditorHighlight = 32 << 10

// editor is a small multi-line text editor with Emacs keys, soft wrapping and
// shell highlighting.
type editor struct {
	lines    [][]rune
	row, col int
	top      int // first visual row shown
	goal     int // column kept while moving vertically, -1 if unset
	killed   []rune
	undo     []session.Snapshot
	redo     []session.Snapshot
	typing   bool // consecutive typing is a single undo step

	lang   string     // for highlighting
	colors [][]string // per rune, nil when stale
}

func (e *editor) snapshot() session.Snapshot {
	return session.Snapshot{Text: e.text(), Row: e.row, Col: e.col}
}

// travel moves one step between the undo and redo histories.
func (e *editor) travel(from, to *[]session.Snapshot) {
	n := len(*from)
	if n == 0 {
		return
	}
	s := (*from)[n-1]
	*from = (*from)[:n-1]
	*to = append(*to, e.snapshot())
	e.setText(s.Text)
	e.row = max(0, min(s.Row, len(e.lines)-1))
	e.col = max(0, min(s.Col, len(e.lines[e.row])))
}

func newEditor(text string) *editor {
	e := &editor{goal: -1, lang: "bash"}
	e.setText(text)
	return e
}

func (e *editor) setText(s string) {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\r\n", "\n")
	e.lines = nil
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r", "\n"), "\n") {
		e.lines = append(e.lines, []rune(l))
	}
	e.row, e.col = min(e.row, len(e.lines)-1), 0
	e.colors = nil
}

func (e *editor) text() string {
	parts := make([]string, len(e.lines))
	for i, l := range e.lines {
		parts[i] = string(l)
	}
	return strings.Join(parts, "\n")
}

// changing must be called before every modification.
func (e *editor) changing(typing bool) {
	if !(typing && e.typing) {
		e.undo = append(e.undo, e.snapshot())
		if len(e.undo) > 200 {
			e.undo = e.undo[1:]
		}
	}
	e.redo = nil
	e.typing = typing
	e.colors = nil
}

func (e *editor) insert(s string) {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	line := e.lines[e.row]
	tail := append([]rune{}, line[e.col:]...)
	parts := strings.Split(s, "\n")
	e.lines[e.row] = append(append([]rune{}, line[:e.col]...), []rune(parts[0])...)
	for _, p := range parts[1:] {
		e.row++
		e.lines = append(e.lines[:e.row], append([][]rune{[]rune(p)}, e.lines[e.row:]...)...)
	}
	e.col = len(e.lines[e.row])
	e.lines[e.row] = append(e.lines[e.row], tail...)
}

// cut removes the text between the cursor and another position.
func (e *editor) cut(row, col int) []rune {
	r1, c1, r2, c2 := e.row, e.col, row, col
	if r2 < r1 || r2 == r1 && c2 < c1 {
		r1, c1, r2, c2 = r2, c2, r1, c1
	}
	var out []rune
	for r := r1; r <= r2; r++ {
		from, to := 0, len(e.lines[r])
		if r == r1 {
			from = c1
		}
		if r == r2 {
			to = c2
		}
		out = append(out, e.lines[r][from:to]...)
		if r < r2 {
			out = append(out, '\n')
		}
	}
	joined := append(append([]rune{}, e.lines[r1][:c1]...), e.lines[r2][c2:]...)
	e.lines = append(e.lines[:r1], append([][]rune{joined}, e.lines[r2+1:]...)...)
	e.row, e.col = r1, c1
	return out
}

func (e *editor) before(row, col int) (int, int) {
	if col > 0 {
		return row, col - 1
	}
	if row > 0 {
		return row - 1, len(e.lines[row-1])
	}
	return row, col
}

func (e *editor) after(row, col int) (int, int) {
	if col < len(e.lines[row]) {
		return row, col + 1
	}
	if row < len(e.lines)-1 {
		return row + 1, 0
	}
	return row, col
}

// wordEdge finds the next word boundary in the direction of step.
func (e *editor) wordEdge(step func(int, int) (int, int), back bool) (int, int) {
	isWord := func(r, c int) bool {
		if back {
			c--
		}
		return c >= 0 && c < len(e.lines[r]) && (unicode.IsLetter(e.lines[r][c]) || unicode.IsDigit(e.lines[r][c]))
	}
	row, col := e.row, e.col
	for _, want := range []bool{false, true} { // skip separators, then the word
		for isWord(row, col) == want {
			r, c := step(row, col)
			if r == row && c == col {
				return row, col
			}
			row, col = r, c
		}
	}
	return row, col
}

// key handles a key press. width and height are the size of the text area.
func (e *editor) key(msg tea.KeyMsg, width, height int) {
	if (msg.Type == tea.KeyRunes && !msg.Alt) || msg.Type == tea.KeySpace {
		if string(msg.Runes) == " " {
			e.typing = false // undo word by word
		}
		e.changing(!msg.Paste)
		e.insert(string(msg.Runes))
		e.goal = -1
		return
	}
	k := msg.String()
	vertical := false
	switch k {
	case "enter", "ctrl+j":
		e.changing(false)
		e.insert("\n")
	case "tab":
		e.changing(false)
		e.insert("  ")
	case "left", "ctrl+b":
		e.row, e.col = e.before(e.row, e.col)
	case "right", "ctrl+f":
		e.row, e.col = e.after(e.row, e.col)
	case "alt+b", "ctrl+left", "alt+left":
		e.row, e.col = e.wordEdge(e.before, true)
	case "alt+f", "ctrl+right", "alt+right":
		e.row, e.col = e.wordEdge(e.after, false)
	case "home", "ctrl+a":
		e.col = 0
	case "end", "ctrl+e":
		e.col = len(e.lines[e.row])
	case "alt+<", "ctrl+home":
		e.row, e.col = 0, 0
	case "alt+>", "ctrl+end":
		e.row = len(e.lines) - 1
		e.col = len(e.lines[e.row])
	case "up", "ctrl+p":
		vertical = true
		e.moveRows(-1, width)
	case "down", "ctrl+n":
		vertical = true
		e.moveRows(1, width)
	case "pgup", "alt+v":
		vertical = true
		e.moveRows(-height, width)
	case "pgdown", "ctrl+v":
		vertical = true
		e.moveRows(height, width)
	case "backspace", "ctrl+h":
		e.changing(false)
		e.cut(e.before(e.row, e.col))
	case "delete", "ctrl+d":
		e.changing(false)
		e.cut(e.after(e.row, e.col))
	case "alt+backspace", "ctrl+w":
		e.changing(false)
		e.killed = e.cut(e.wordEdge(e.before, true))
	case "alt+d":
		e.changing(false)
		e.killed = e.cut(e.wordEdge(e.after, false))
	case "ctrl+k":
		e.changing(false)
		if e.col == len(e.lines[e.row]) {
			e.killed = e.cut(e.after(e.row, e.col))
		} else {
			e.killed = e.cut(e.row, len(e.lines[e.row]))
		}
	case "ctrl+u":
		e.changing(false)
		e.killed = e.cut(e.row, 0)
	case "ctrl+y":
		e.changing(false)
		e.insert(string(e.killed))
	case "ctrl+z", "ctrl+_":
		e.travel(&e.undo, &e.redo)
	case "alt+z":
		e.travel(&e.redo, &e.undo)
	default:
		return
	}
	if !vertical {
		e.goal = -1
	}
	e.typing = false
}

// vrow is a visual row: a piece of a logical line.
type vrow struct{ line, from, to int }

func cellWidth(r rune) int {
	if r == '\t' {
		return 4
	}
	return max(runewidth.RuneWidth(r), 0)
}

// layout wraps lines, leaving a free cell on each row for the cursor.
func (e *editor) layout(width int) []vrow {
	width = max(width-1, 4)
	var out []vrow
	for i, l := range e.lines {
		from, w := 0, 0
		for j, r := range l {
			if w+cellWidth(r) > width {
				out = append(out, vrow{i, from, j})
				from, w = j, 0
			}
			w += cellWidth(r)
		}
		out = append(out, vrow{i, from, len(l)})
	}
	return out
}

func (e *editor) cursorRow(rows []vrow) int {
	for i, r := range rows {
		last := i+1 == len(rows) || rows[i+1].line != r.line
		if r.line == e.row && e.col >= r.from && (e.col < r.to || last) {
			return i
		}
	}
	return 0
}

func (e *editor) moveRows(delta, width int) {
	rows := e.layout(width)
	cur := e.cursorRow(rows)
	if e.goal < 0 {
		e.goal = e.col - rows[cur].from
	}
	to := rows[max(0, min(cur+delta, len(rows)-1))]
	end := to.to
	if to.to < len(e.lines[to.line]) {
		end-- // the position after a wrapped row belongs to the next one
	}
	e.row, e.col = to.line, max(to.from, min(to.from+e.goal, end))
}

func (e *editor) colorize() {
	e.colors = make([][]string, len(e.lines))
	text := e.text()
	if len(text) > maxEditorHighlight {
		return
	}
	for i, line := range highlight(clean(text), e.lang) {
		if i == len(e.colors) {
			break
		}
		for _, sp := range line {
			open := sgr(sp.color)
			for range []rune(sp.text) {
				e.colors[i] = append(e.colors[i], open)
			}
		}
	}
}

func (e *editor) view(width, height int) []string { return e.show(width, height, true) }

// show draws the text, with the cursor only if focused.
func (e *editor) show(width, height int, focused bool) []string {
	if e.colors == nil {
		e.colorize()
	}
	rows := e.layout(width)
	cur := e.cursorRow(rows)
	if cur < e.top {
		e.top = cur
	}
	if cur >= e.top+height {
		e.top = cur - height + 1
	}
	e.top = max(0, min(e.top, len(rows)-height))
	out := make([]string, height)
	for i := range out {
		if e.top+i >= len(rows) {
			break
		}
		r := rows[e.top+i]
		var sb strings.Builder
		for j := r.from; j < r.to; j++ {
			s := clean(string(e.lines[r.line][j]))
			if s == "\t" {
				s = "    "
			}
			switch {
			case focused && e.top+i == cur && j == e.col:
				s = "\x1b[7m" + s + "\x1b[0m"
			case j < len(e.colors[r.line]) && e.colors[r.line][j] != "":
				s = e.colors[r.line][j] + s + "\x1b[0m"
			}
			sb.WriteString(s)
		}
		if focused && e.top+i == cur && e.col == r.to {
			sb.WriteString("\x1b[7m \x1b[0m")
		}
		out[i] = sb.String()
	}
	return out
}
