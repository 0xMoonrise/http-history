package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/0xMoonrise/http-history/internal/history"
	"github.com/0xMoonrise/http-history/internal/httpmsg"
	"github.com/0xMoonrise/http-history/internal/session"
)

const exportPrompt = "export request to"

// openExport asks where to write the raw request of e.
func (m *model) openExport(e *history.Entry) tea.Cmd {
	m.exportID, m.overwrite = e.ID, ""
	dir := m.exportDir
	if dir == "" {
		dir = "~/"
	}
	return m.openInput(exportPrompt, dir)
}

// exportRequest writes the request exactly as it was sent, the format that
// tools such as sqlmap -r and ffuf -request read. It reports whether the prompt
// can be closed.
func (m *model) exportRequest(path string) (done bool) {
	path = strings.TrimSpace(path)
	i, ok := m.index[m.exportID]
	if path == "" || !ok {
		return true
	}
	e := m.entries[i]
	full, err := session.ExpandPath(path)
	if err != nil {
		m.fail(err)
		return true
	}
	info, err := os.Stat(full)
	switch {
	case strings.HasSuffix(path, "/") || path == "~" || err == nil && info.IsDir():
		full = filepath.Join(full, exportName(e))
	case filepath.Ext(full) == "":
		full += ".req"
	}
	if m.store != nil && full == m.store.Path {
		m.fail(errors.New("that is the session file, choose another name"))
		return true
	}
	if _, err := os.Stat(full); err == nil && m.overwrite != full {
		m.overwrite = full
		m.input.Prompt = filepath.Base(full) + " exists, enter again overwrites: "
		return false
	}
	// Requests carry cookies and credentials, like the session file.
	err = os.MkdirAll(filepath.Dir(full), 0o700)
	if err == nil {
		err = os.WriteFile(full, e.Req, 0o600)
	}
	if err != nil {
		m.fail(fmt.Errorf("export: %w", err))
		return true
	}
	m.exportDir = shortPath(filepath.Dir(full)) + "/"
	req := httpmsg.Parse(e.Req)
	if n, err := strconv.Atoi(req.Get("Content-Length")); err == nil && n > len(req.Body) {
		m.fail(fmt.Errorf("exported to %s, but the body is incomplete: only the first 10 MB were recorded", shortPath(full)))
		return true
	}
	m.say("request exported to " + shortPath(full))
	return true
}

// exportName is the file name used when only a directory is given, for example
// shop.example.com-POST-api-login.req.
func exportName(e *history.Entry) string {
	p, _, _ := strings.Cut(e.Path, "?")
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._-", r) {
			return r
		}
		return '-'
	}, e.Host+"-"+e.Method+"-"+strings.Trim(p, "/"))
	if len(name) > 100 {
		name = name[:100]
	}
	return strings.Trim(name, "-.") + ".req"
}

// shortPath replaces the home directory with ~.
func shortPath(p string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	if rel, err := filepath.Rel(home, p); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
		return strings.TrimSuffix("~/"+rel, "/.")
	}
	return p
}

// completePath extends a path as far as the names in its directory allow.
func completePath(p string) string {
	dir, prefix := filepath.Split(p)
	if p == "~" {
		return "~/"
	}
	full, err := session.ExpandPath(dir)
	if err != nil {
		return p
	}
	files, err := os.ReadDir(full)
	if err != nil {
		return p
	}
	common, matches := "", 0
	for _, f := range files {
		name := f.Name()
		if !strings.HasPrefix(name, prefix) || prefix == "" && name[0] == '.' {
			continue
		}
		if info, err := os.Stat(filepath.Join(full, name)); err == nil && info.IsDir() {
			name += "/"
		}
		if matches++; matches == 1 {
			common = name
			continue
		}
		n := 0
		for n < len(common) && n < len(name) && common[n] == name[n] {
			n++
		}
		common = strings.ToValidUTF8(common[:n], "")
	}
	if len(common) < len(prefix) {
		return p
	}
	return dir + common
}
