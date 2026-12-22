// http-history is an intercepting proxy with a terminal UI to browse the
// captured traffic and turn requests into curl commands.
package main

import (
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"

	"github.com/0xMoonrise/http-history/internal/proxy"
	"github.com/0xMoonrise/http-history/internal/session"
	"github.com/0xMoonrise/http-history/internal/tui"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "http-history:", err)
		os.Exit(1)
	}
}

func run() error {
	listen := flag.String("l", "127.0.0.1:8080", "proxy listen `address`")
	view := flag.Bool("view", false, "only browse the session, do not start the proxy")
	curlArgs := flag.String("curl-args", "", "options added to every new curl command, e.g. \"-k -L\"")
	flag.Usage = func() {
		fmt.Fprint(flag.CommandLine.Output(), "usage: http-history [flags] [session.gzip]\n\n"+
			"The session file is created if it does not exist, and continued if it does.\n\n")
		flag.PrintDefaults()
	}
	path, err := parseArgs(flag.CommandLine, os.Args[1:])
	if err != nil {
		return err
	}

	cfg := tui.Config{Events: proxy.NewQueue(), CurlArgs: *curlArgs}
	if path != "" {
		if cfg.Store, cfg.Session, err = session.Open(path); err != nil {
			return err
		}
	}
	if !*view {
		if err := startProxy(&cfg, *listen); err != nil {
			return err
		}
	}
	return tui.Run(cfg)
}

// parseArgs accepts flags on either side of the session file.
func parseArgs(fs *flag.FlagSet, args []string) (path string, err error) {
	for {
		if err := fs.Parse(args); err != nil {
			return "", err
		}
		if fs.NArg() == 0 {
			return path, nil
		}
		if path != "" {
			return "", fmt.Errorf("only one session file is allowed, got %q and %q", path, fs.Arg(0))
		}
		path, args = fs.Arg(0), fs.Args()[1:]
	}
}

func startProxy(cfg *tui.Config, addr string) error {
	dir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	ca, err := proxy.LoadAuthority(filepath.Join(dir, "http-history"))
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("%w (use -l for another address, or -view to only browse)", err)
	}
	lastID := 0
	if cfg.Session != nil {
		lastID = cfg.Session.LastID()
	}
	cfg.ProxyAddr, cfg.CAPath = l.Addr().String(), ca.Path
	go proxy.New(ca, cfg.Events, lastID).Serve(l)
	return nil
}
