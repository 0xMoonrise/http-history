package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/aymanbagabas/go-osc52/v2"
	tea "github.com/charmbracelet/bubbletea"
)

// tempFile writes a private file for the editor.
func tempFile(name string, data []byte) (string, error) {
	dir, err := os.MkdirTemp("", "http-history-")
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, name)
	return p, os.WriteFile(p, data, 0o600)
}

func editorCommand(file string) *exec.Cmd {
	ed := os.Getenv("VISUAL")
	if ed == "" {
		ed = os.Getenv("EDITOR")
	}
	if ed == "" {
		ed = "vi"
	}
	return exec.Command("sh", "-c", ed+` "$1"`, "sh", file) // EDITOR may contain arguments
}

func copyCmd(what, text string) tea.Cmd {
	return func() tea.Msg { return copiedMsg(what + " copied via " + copyText(text)) }
}

// copyText uses the desktop clipboard if there is one, and otherwise asks the
// terminal itself through OSC 52, which also works over ssh.
func copyText(s string) string {
	var tools [][]string
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		tools = append(tools, []string{"wl-copy"})
	}
	if os.Getenv("DISPLAY") != "" {
		tools = append(tools, []string{"xclip", "-selection", "clipboard"}, []string{"xsel", "-ib"})
	}
	tools = append(tools, []string{"pbcopy"})
	for _, t := range tools {
		if _, err := exec.LookPath(t[0]); err != nil {
			continue
		}
		cmd := exec.Command(t[0], t[1:]...)
		cmd.Stdin = strings.NewReader(s)
		if cmd.Run() == nil {
			return t[0]
		}
	}
	seq := osc52.New(s)
	if os.Getenv("TMUX") != "" {
		seq = seq.Tmux()
	}
	seq.WriteTo(os.Stderr)
	return "OSC 52"
}
