// Package tui is the terminal interface: list, messages, curl editor and log.
package tui

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/0xMoonrise/http-history/internal/proxy"
	"github.com/0xMoonrise/http-history/internal/session"
)

// Config is what the UI needs to run.
type Config struct {
	Events    *proxy.Queue
	Store     *session.Store   // nil if the session has no file
	Session   *session.Session // content of Store
	ProxyAddr string           // empty if the proxy is off
	CAPath    string
	CurlArgs  string // options added to every new curl command
}

// Run shows the UI until the user quits, and then saves the session.
func Run(cfg Config) error {
	m := newModel(cfg.Events, cfg.CurlArgs)
	m.store, m.proxyAddr, m.caPath = cfg.Store, cfg.ProxyAddr, cfg.CAPath
	m.source = "proxy off"
	if cfg.ProxyAddr != "" {
		m.source = "proxy " + cfg.ProxyAddr
	}
	if cfg.Store != nil {
		m.restore(cfg.Session)
		if w := cfg.Store.Warning; w != "" {
			m.fail(errors.New(w))
		}
	}

	p := tea.NewProgram(m, tea.WithAltScreen())
	// Closing the terminal must save the session as well.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go func() {
		<-hup
		p.Quit()
	}()
	_, err := p.Run()
	if m.store != nil {
		m.absorb(cfg.Events.Drain())
		if serr := m.store.Close(m.records()); serr != nil {
			return fmt.Errorf("saving %s: %w", m.store.Path, serr)
		}
		fmt.Printf("saved %d requests and %d commands to %s\n", len(m.entries), len(m.commands), m.store.Path)
	}
	if errors.Is(err, tea.ErrInterrupted) {
		return nil
	}
	return err
}
