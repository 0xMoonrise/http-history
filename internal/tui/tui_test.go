package tui

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/0xMoonrise/http-history/internal/history"
	"github.com/0xMoonrise/http-history/internal/proxy"
	"github.com/0xMoonrise/http-history/internal/session"
)

func sampleEntry(id int, path string) *history.Entry {
	return (&history.Entry{ID: id, Time: time.Now().Round(0), Host: "example.com", Port: 443, TLS: true,
		Req:  []byte("GET " + path + " HTTP/1.1\r\nHost: example.com\r\n\r\n"),
		Resp: []byte("HTTP/1.1 200 OK\r\nContent-Type: text/html\r\n\r\n<b>\u2028 \xff\x00</b>")}).Finish()
}

func TestSessionRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Project1", "data.gzip")
	q := proxy.NewQueue()
	m := newModel(q, "")
	st, _, err := session.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	m.store = st
	if _, _, err := session.Open(path); err == nil {
		t.Error("the same file was opened twice")
	}
	m.absorb([]proxy.Event{{Entry: sampleEntry(1, "/one")}, {Entry: sampleEntry(2, "/two")}, {Entry: sampleEntry(3, "/three")}})
	m.rebuild()
	m.setFilter("path:/t")
	m.cursor = 1
	m.selectionChanged()
	m.openEditor(m.current())
	m.editor.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("time ")}, 80, 10)
	m.commitEdit()
	m.editor = nil
	m.commands = append(m.commands, session.Command{ID: 1, EntryID: 2, Time: time.Now(), Text: "curl x"})
	want := m.selected
	if cmd := m.saveNow(true); cmd().(savedMsg).err != nil || st.Dirty() {
		t.Error("ctrl+o did not save")
	}
	if s, err := readCopy(t, path); err != nil || len(s.Entries) != 3 || s.State.Selected != want || s.Curls[want].Text == "" {
		t.Errorf("after saving: %v %+v", err, s)
	}
	if err := st.Close(m.records()); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Error("mode", fi.Mode())
	}

	st2, s, err := session.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	m2 := newModel(q, "")
	defer func() { st2.Close(m2.records()) }()
	m2.restore(s)
	if len(m2.entries) != 3 || len(m2.visible) != 2 || m2.filterText != "path:/t" || m2.selected != want || m2.current().ID != want {
		t.Errorf("state: %d entries, %d visible, filter %q, selected %d", len(m2.entries), len(m2.visible), m2.filterText, m2.selected)
	}
	if !strings.HasPrefix(m2.command(m2.current()), "time curl") || len(m2.commands) != 1 {
		t.Errorf("curl %q, commands %v", m2.command(m2.current()), m2.commands)
	}
	m2.openEditor(m2.current()) // the edit can still be undone after reopening
	m2.editor.key(tea.KeyMsg{Type: tea.KeyCtrlZ}, 80, 10)
	if got := m2.editor.text(); !strings.HasPrefix(got, "curl") {
		t.Errorf("undo after reopening: %q", got)
	}
	m2.editor.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("z"), Alt: true}, 80, 10)
	if got := m2.editor.text(); !strings.HasPrefix(got, "time curl") {
		t.Errorf("redo: %q", got)
	}
	if !reflect.DeepEqual(m.entries[0].Resp, m2.entries[0].Resp) || !reflect.DeepEqual(m.entries[0].Req, m2.entries[0].Req) {
		t.Error("messages changed")
	}
}

func TestEditor(t *testing.T) {
	keys := func(e *editor, ks ...tea.KeyMsg) {
		for _, k := range ks {
			e.key(k, 20, 5)
		}
	}
	typ := func(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }
	alt := func(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s), Alt: true} }
	k := func(t tea.KeyType) tea.KeyMsg { return tea.KeyMsg{Type: t} }

	e := newEditor("curl -i \\\n  -H 'A: b'")
	keys(e, alt("f"), typ(" -k"))
	if got := e.text(); got != "curl -k -i \\\n  -H 'A: b'" {
		t.Errorf("insert %q", got)
	}
	keys(e, k(tea.KeyCtrlN), k(tea.KeyCtrlA), k(tea.KeyCtrlK), k(tea.KeyBackspace))
	if got := e.text(); got != "curl -k -i \\" {
		t.Errorf("kill %q", got)
	}
	keys(e, k(tea.KeyEnter), k(tea.KeyCtrlY))
	if got := e.text(); got != "curl -k -i \\\n  -H 'A: b'" {
		t.Errorf("yank %q", got)
	}
	for range 10 {
		keys(e, k(tea.KeyCtrlZ))
	}
	if got := e.text(); got != "curl -i \\\n  -H 'A: b'" {
		t.Errorf("undo %q", got)
	}
	keys(e, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x\r\ny"), Paste: true})
	if !strings.HasPrefix(e.text(), "curlx\ny -i") {
		t.Errorf("paste %q", e.text())
	}

	// Moving down and back up through wrapped lines returns to the start.
	e = newEditor(strings.Repeat("abc日 ", 20) + "\n\nend")
	for range 30 {
		keys(e, k(tea.KeyDown))
	}
	if e.row != 2 {
		t.Errorf("down stopped at row %d", e.row)
	}
	for range 30 {
		keys(e, k(tea.KeyUp))
	}
	if e.row != 0 || e.col != 0 {
		t.Errorf("up stopped at %d,%d", e.row, e.col)
	}
	// No sequence of keys may crash it.
	all := []tea.KeyMsg{typ("a'"), k(tea.KeyEnter), k(tea.KeyBackspace), k(tea.KeyDelete), alt("b"), alt("f"), alt("d"), alt("z"), k(tea.KeyCtrlW),
		k(tea.KeyCtrlU), k(tea.KeyCtrlK), k(tea.KeyCtrlY), k(tea.KeyCtrlZ), k(tea.KeyUp), k(tea.KeyDown), k(tea.KeyPgDown), k(tea.KeyLeft), k(tea.KeyRight), k(tea.KeyEnd)}
	seed := uint32(1)
	for range 20000 {
		seed = seed*1664525 + 1013904223
		keys(e, all[int(seed>>16)%len(all)])
		if seed%50 == 0 {
			e.view(20, 5)
		}
	}
}

func TestRenderIsSafeAndFits(t *testing.T) {
	raw := []byte("HTTP/1.1 200 OK\r\nX-Evil: \x1b]52;c;aGk=\x07\r\nContent-Type: text/html\r\n\r\n<p>\x1b[2J" + strings.Repeat("日本x", 50) + "</p>")
	for _, r := range renderMessage(raw, false, true, 40) {
		if strings.ContainsAny(r.plain, "\x1b\x07") {
			t.Errorf("control characters in %q", r.plain)
		}
		if w := len([]rune(r.plain)); w > 40 {
			t.Errorf("row too wide: %q", r.plain)
		}
	}
}

// readCopy opens a copy, since the original is locked.
func readCopy(t *testing.T, path string) (*session.Session, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	p := filepath.Join(t.TempDir(), "copy")
	os.WriteFile(p, b, 0o600)
	st, s, err := session.Open(p)
	if err == nil {
		st.Close(nil)
	}
	return s, err
}

func TestExportRequest(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	m := newModel(proxy.NewQueue(), "")
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	e := sampleEntry(1, "/api/v1/../login?x=1")
	e.Req = []byte("POST /api/login?x=1 HTTP/1.1\r\nHost: example.com\r\nContent-Length: 3\r\n\r\n\x00\xff\n")
	m.absorb([]proxy.Event{{Entry: e.Finish()}})
	m.rebuild()
	press := func(k tea.KeyMsg) { m.Update(k) }
	enter, clear := tea.KeyMsg{Type: tea.KeyEnter}, tea.KeyMsg{Type: tea.KeyCtrlU}
	export := func(path string) {
		press(tea.KeyMsg{Type: tea.KeyCtrlX})
		if path != "" {
			press(clear)
			press(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(path)})
		}
		press(enter)
	}
	check := func(name string) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(home, name))
		if err != nil || string(b) != string(e.Req) {
			t.Errorf("%s: %q %v (%s)", name, b, err, m.note)
		}
	}
	export("") // the default directory
	check("example.com-POST-api-login.req")
	export("~/new dir/login")
	check("new dir/login.req")
	if m.exportDir != "~/new dir/" {
		t.Errorf("last directory %q", m.exportDir)
	}
	export("~/new dir")
	check("new dir/example.com-POST-api-login.req")

	// Overwriting needs a second enter for the same path.
	kept := filepath.Join(home, "kept.req")
	os.WriteFile(kept, []byte("old"), 0o600)
	export("~/kept")
	if b, _ := os.ReadFile(kept); string(b) != "old" || m.inputFor == "" {
		t.Error("overwritten without asking")
	}
	press(enter)
	check("kept.req")

	if got := completePath("~/ne"); got != "~/new dir/" {
		t.Errorf("complete %q", got)
	}
}

func TestRulesPanel(t *testing.T) {
	m := newModel(proxy.NewQueue(), "")
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	for i, p := range []string{"/", "/a.php", "/b.js", "/c.css"} {
		m.absorb([]proxy.Event{{Entry: sampleEntry(i+1, p)}})
	}
	noise := sampleEntry(5, "/success.txt")
	noise.Host = "detectportal.firefox.com"
	m.absorb([]proxy.Event{{Entry: noise}})
	m.rebuild()
	send := func(keys ...string) {
		for _, k := range keys {
			msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
			switch k {
			case "tab":
				msg = tea.KeyMsg{Type: tea.KeyTab}
			case "esc":
				msg = tea.KeyMsg{Type: tea.KeyEsc}
			case " ":
				msg = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")}
			case "ctrl+r":
				msg = tea.KeyMsg{Type: tea.KeyCtrlR}
			}
			m.Update(msg)
			m.View()
		}
	}
	shown := func(want ...string) {
		t.Helper()
		var got []string
		for _, e := range m.visible {
			got = append(got, e.Path)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("shown %q, want %q", got, want)
		}
	}
	shown("/c.css", "/b.js", "/a.php", "/") // noise is hidden from the start
	send("l", "tab", "tab", ".php,.js", "esc")
	shown("/b.js", "/a.php")
	send("l", "tab", "tab", "tab", "tab", " ", "ctrl+r", "esc")
	shown("/b.js", "/a.php")

	// An invalid regex keeps the last valid rules and cannot be left behind.
	send("l", "tab", "b\\.js", "(", "esc")
	if m.panel == nil || !m.noteErr {
		t.Error("closed with an invalid regex")
	}
	shown("/a.php")
	send("ctrl+r", "esc")
	shown("/b.js", "/a.php")

	// The rules survive a save.
	file := filepath.Join(t.TempDir(), "s.gzip")
	st, _, err := session.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	st.Close(m.records())
	s, err := readCopy(t, file)
	if err != nil {
		t.Fatal(err)
	}
	m2 := newModel(proxy.NewQueue(), "")
	m2.restore(s)
	if m2.rules != m.rules || len(m2.visible) != 2 {
		t.Errorf("restored %+v, %d visible", m2.rules, len(m2.visible))
	}
	send("x")
	if len(m.visible) != 0 || !strings.Contains(m.rules.Blacklist, `example\.com`) {
		t.Errorf("blacklist %q", m.rules.Blacklist)
	}
}
