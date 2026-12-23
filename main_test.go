package main

import (
	"flag"
	"testing"
)

func TestParseArgs(t *testing.T) {
	for _, args := range [][]string{{"a.gzip", "-view"}, {"-view", "a.gzip"}} {
		fs := flag.NewFlagSet("", flag.ContinueOnError)
		view := fs.Bool("view", false, "")
		if p, err := parseArgs(fs, args); err != nil || p != "a.gzip" || !*view {
			t.Errorf("%v: %q %v", args, p, err)
		}
	}
	if _, err := parseArgs(flag.NewFlagSet("", flag.ContinueOnError), []string{"a", "b"}); err == nil {
		t.Error("two files accepted")
	}
}
