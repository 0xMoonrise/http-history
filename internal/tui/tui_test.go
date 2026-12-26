package tui

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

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
	m := newModel(q)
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
	m.move(1)
	want := m.selected
	if cmd := m.saveNow(true); cmd().(savedMsg).err != nil || st.Dirty() {
		t.Error("ctrl+o did not save")
	}
	if s, err := readCopy(t, path); err != nil || len(s.Entries) != 3 || s.State.Selected != want {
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
	m2 := newModel(q)
	defer func() { st2.Close(m2.records()) }()
	m2.restore(s)
	if len(m2.entries) != 3 || len(m2.visible) != 2 || m2.filterText != "path:/t" || m2.selected != want || m2.current().ID != want {
		t.Errorf("state: %d entries, %d visible, filter %q, selected %d", len(m2.entries), len(m2.visible), m2.filterText, m2.selected)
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
			e.show(20, 5, true)
		}
	}
}

func TestRenderIsSafeAndFits(t *testing.T) {
	raw := []byte("HTTP/1.1 200 OK\r\nX-Evil: \x1b]52;c;aGk=\x07\r\nContent-Type: text/html\r\n\r\n<p>\x1b[2J" + strings.Repeat("日本x", 50) + "</p>")
	for _, r := range wrap(messageLines(context.Background(), raw, false, true), 40) {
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
	m := newModel(proxy.NewQueue())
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
	m := newModel(proxy.NewQueue())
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
	m2 := newModel(proxy.NewQueue())
	m2.restore(s)
	if m2.rules != m.rules || len(m2.visible) != 2 {
		t.Errorf("restored %+v, %d visible", m2.rules, len(m2.visible))
	}
	send("x")
	if len(m.visible) != 0 || !strings.Contains(m.rules.Blacklist, `example\.com`) {
		t.Errorf("blacklist %q", m.rules.Blacklist)
	}
}

func TestFollowAndPaging(t *testing.T) {
	m := newModel(proxy.NewQueue())
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	id := 0
	arrive := func(n int) {
		for range n {
			id++
			m.Update(eventsMsg{{Entry: sampleEntry(id, "/")}})
		}
	}
	press := func(k tea.KeyType) { m.Update(tea.KeyMsg{Type: k}) }
	check := func(what string, want int) {
		t.Helper()
		if m.selected != want || m.current().ID != want {
			t.Errorf("%s: selected %d, want %d", what, m.selected, want)
		}
		if m.cursor < m.top || m.cursor >= m.top+m.listHeight() {
			t.Errorf("%s: the selection is out of view", what)
		}
	}
	arrive(50)
	check("following", 50)
	if m.visible[0].ID != 50 || m.top != 0 {
		t.Errorf("the latest is not at the top: first %d, top %d", m.visible[0].ID, m.top)
	}

	page := m.listHeight()
	press(tea.KeyCtrlDown)
	check("page down", 50-page)
	first := m.visible[m.top].ID
	arrive(5)
	check("scrolled down", 50-page)
	if got := m.visible[m.top].ID; got != first {
		t.Errorf("the first line changed from %d to %d", first, got)
	}
	press(tea.KeyCtrlUp)
	check("page up", 50)
	press(tea.KeyCtrlUp)
	check("back at the top", 55)
	arrive(1)
	check("following again", 56)

	// Reading a message pauses, going back to the list catches up.
	press(tea.KeyTab)
	press(tea.KeyTab)
	arrive(3)
	check("reading", 56)
	m.panes[1].rows = make([]row, 200)
	_, h := m.paneSize()
	press(tea.KeyCtrlDown)
	if m.panes[1].off != h {
		t.Errorf("response at %d, want %d", m.panes[1].off, h)
	}
	press(tea.KeyCtrlUp)
	if m.panes[1].off != 0 {
		t.Errorf("response at %d, want 0", m.panes[1].off)
	}
	press(tea.KeyEsc)
	check("back to the list", 59)

	// Exactly one screen, with the status on the last line and no key help.
	lines := strings.Split(m.View(), "\n")
	if len(lines) != 30 || !strings.Contains(lines[29], "[follow]") {
		t.Errorf("%d lines, last %q", len(lines), lines[len(lines)-1])
	}
}

func TestMarkMatches(t *testing.T) {
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(old)
	line, match := sequence(bgMatchLine, true), sequence(bgMatch, true)

	// The match spans two colours, and the background survives the resets.
	in := "\x1b[31mñ Tok\x1b[0m\x1b[32mEN\x1b[0m end"
	want := "\x1b[31m" + line + "ñ " + match + "Tok\x1b[0m\x1b[32m" + match + "EN\x1b[0m" + line + " end\x1b[0m"
	if got := markMatches(in, "token"); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestSelection(t *testing.T) {
	m := newModel(proxy.NewQueue())
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	token := strings.Repeat("0123456789", 20)
	e := sampleEntry(1, "/")
	e.Resp = []byte("HTTP/1.1 200 OK\r\nX-Token: " + token + "; a\r\n\r\n")
	m.Update(eventsMsg{{Entry: e.Finish()}})
	render := func() { m.Update(m.render()()) }
	render()
	press := func(ks ...tea.KeyType) {
		for _, k := range ks {
			m.Update(tea.KeyMsg{Type: k})
			if n := len(strings.Split(m.View(), "\n")); n != 30 {
				t.Fatalf("%d lines", n)
			}
		}
	}
	c := func() { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")}) }
	want := func(text string) {
		t.Helper()
		if m.sel == nil {
			t.Fatal("not selecting")
		}
		if got := m.sel.text(); got != text {
			t.Errorf("selected %q, want %q", got, text)
		}
	}
	if c(); m.sel != nil {
		t.Error("c in the list opened the cursor")
	}
	press(tea.KeyTab, tea.KeyTab)
	c()
	want("")
	if c(); m.sel == nil {
		t.Error("closed without copying anything")
	}

	// Words, over a value wrapped in several rows.
	press(tea.KeyDown, tea.KeyCtrlRight, tea.KeyCtrlRight, tea.KeyRight, tea.KeyRight, tea.KeyCtrlShiftRight)
	want(token)
	press(tea.KeyShiftRight, tea.KeyShiftRight)
	want(token + "; ")
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 30})
	render() // wrapped differently
	want(token + "; ")
	press(tea.KeyShiftLeft, tea.KeyCtrlShiftLeft)
	want("")
	press(tea.KeyShiftHome)
	want("X-Token: ")
	press(tea.KeyLeft)
	want("")
	press(tea.KeyShiftUp)
	want("HTTP/1.1 200 OK\n")
	press(tea.KeyCtrlA)
	want("HTTP/1.1 200 OK\nX-Token: " + token + "; a\n")
	if c(); m.sel != nil {
		t.Error("still selecting after copying")
	}

	c()
	press(tea.KeyShiftDown)
	e2 := *e
	e2.Resp = []byte("HTTP/1.1 404 Not Found\r\n\r\n")
	m.Update(eventsMsg{{Entry: e2.Finish()}})
	render()
	if m.sel != nil {
		t.Error("the selection outlived its text")
	}
}

func TestHiddenLeavesNoGaps(t *testing.T) {
	m := newModel(proxy.NewQueue())
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	arrive := func(id int, host string) {
		e := sampleEntry(id, "/")
		e.Host = host
		m.Update(eventsMsg{{Entry: e}})
	}
	arrive(1, "example.com")
	arrive(2, "detectportal.firefox.com")
	arrive(3, "example.com")
	arrive(4, "update.googleapis.com")
	arrive(5, "example.com")
	arrive(3, "example.com") // its response
	css := sampleEntry(6, "/a.css")
	css.Resp, css.MIME = nil, ""
	m.Update(eventsMsg{{Entry: css.Finish()}})
	image := sampleEntry(7, "/logo") // known to be static once it is answered
	image.Resp, image.MIME = nil, ""
	m.Update(eventsMsg{{Entry: image}})
	arrive(8, "blocked.com")
	arrive(9, "example.com")
	answered := sampleEntry(7, "/logo")
	answered.Resp = []byte("HTTP/1.1 200 OK\r\nContent-Type: image/png\r\n\r\nx")
	m.Update(eventsMsg{{Entry: answered.Finish()}})
	check := func(m *model, want ...int) {
		t.Helper()
		var got []int
		for _, e := range m.visible {
			got = append(got, e.Number)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("numbers %v, want %v", got, want)
		}
	}
	check(m, 5, 4, 3, 2, 1)
	m.setFilter("host:blocked")
	check(m, 4) // the filter does not renumber
	m.setFilter("")
	r := m.rules
	r.Blacklist = "blocked"
	m.setRules(r)
	check(m, 4, 3, 2, 1)
	r.ShowNoise = true
	m.setRules(r)
	check(m, 6, 5, 4, 3, 2, 1)
	for _, l := range strings.Split(m.View(), "\n") {
		if n := lipgloss.Width(l); n > 120 {
			t.Errorf("line of %d cells: %q", n, l)
		}
	}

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
	m2 := newModel(proxy.NewQueue())
	m2.restore(s)
	check(m2, 6, 5, 4, 3, 2, 1)
	m2.upsert(sampleEntry(10, "/"))
	m2.rebuild()
	check(m2, 7, 6, 5, 4, 3, 2, 1)
}

func TestArrowsGoAround(t *testing.T) {
	m := newModel(proxy.NewQueue())
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.Update(eventsMsg{{Entry: sampleEntry(1, "/")}})
	for _, step := range []struct {
		key  tea.KeyType
		want focus
	}{
		{tea.KeyRight, onRequest}, {tea.KeyRight, onResponse}, {tea.KeyRight, onList},
		{tea.KeyLeft, onResponse}, {tea.KeyLeft, onRequest}, {tea.KeyLeft, onList},
	} {
		if m.Update(tea.KeyMsg{Type: step.key}); m.focus != step.want {
			t.Errorf("%v: focus %d, want %d", step.key, m.focus, step.want)
		}
	}
	// Going around from a zoomed response shows the list again.
	m.setFocus(onResponse)
	m.toggleZoom()
	if m.Update(tea.KeyMsg{Type: tea.KeyRight}); m.focus != onList || m.zoom {
		t.Errorf("focus %d, zoom %v", m.focus, m.zoom)
	}
}

func TestHelp(t *testing.T) {
	m := newModel(proxy.NewQueue())
	m.proxyAddr = "127.0.0.1:8080"
	press := func(k string) { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}) }
	view := func() string {
		t.Helper()
		v := m.View()
		if n := len(strings.Split(v, "\n")); n != m.height {
			t.Errorf("%d lines in a screen of %d", n, m.height)
		}
		return v
	}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	press("h")
	if v := view(); !strings.Contains(v, "Navigation") || strings.Contains(v, "through the proxy") {
		t.Errorf("not at the start:\n%s", v)
	}
	for range 10 {
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlDown})
	}
	if v := view(); !m.help || !strings.Contains(v, "through the proxy") {
		t.Errorf("not at the end:\n%s", v)
	}
	if press("h"); m.help {
		t.Error("h did not close it")
	}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 60}) // everything fits
	press("?")
	if v := view(); !strings.Contains(v, "Navigation") || !strings.Contains(v, "through the proxy") {
		t.Errorf("incomplete:\n%s", v)
	}
	if press("j"); m.help {
		t.Error("nothing to scroll, but it stayed open")
	}
}

// A request that turns out to be hidden must not appear while it is pending.
func TestHiddenNeverFlashes(t *testing.T) {
	m := newModel(proxy.NewQueue())
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	request := func(id int, path, headers string, age time.Duration) *history.Entry {
		return (&history.Entry{ID: id, Time: time.Now().Add(-age), Host: "example.com", Port: 80,
			Req: []byte("GET " + path + " HTTP/1.1\r\nHost: example.com\r\n" + headers + "\r\n")}).Finish()
	}
	answer := func(e *history.Entry, mime string) *history.Entry {
		done := *e
		done.Resp = []byte("HTTP/1.1 200 OK\r\nContent-Type: " + mime + "\r\n\r\nx")
		return done.Finish()
	}
	arrive := func(e *history.Entry) { m.Update(eventsMsg{{Entry: e}}) }
	shown := func(what string, want ...int) {
		t.Helper()
		var got []int
		for _, e := range m.visible {
			got = append(got, e.ID)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: shown %v, want %v", what, got, want)
		}
	}

	logo := request(1, "/logo", "", 0)
	arrive(logo)
	shown("image without an answer")
	arrive(answer(logo, "image/png"))
	shown("answered image")

	page := request(2, "/", "", 0)
	arrive(page)
	shown("page without an answer")
	arrive(answer(page, "text/html"))
	shown("answered page", 2)

	// A slow page appears after a moment, a slow image does not.
	slow, slowImage := request(3, "/slow", "", 0), request(4, "/photo", "Accept: image/avif,image/webp,*/*\r\n", 0)
	arrive(slow)
	arrive(slowImage)
	shown("just asked", 2)
	slow.Time, slowImage.Time = slow.Time.Add(-settleTime), slowImage.Time.Add(-settleTime)
	m.Update(settledMsg{3, 4})
	shown("after a while", 3, 2)
	if m.selected != 3 {
		t.Errorf("selected %d, want the latest", m.selected)
	}
	arrive(answer(slowImage, "text/html")) // not an image after all, such as an error page
	shown("answered with a page", 4, 3, 2)
}
