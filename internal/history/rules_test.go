package history

import (
	"strings"
	"testing"
)

func at(host, path string) *Entry {
	return (&Entry{Host: host, Port: 443, TLS: true, Req: []byte("GET " + path + " HTTP/1.1\r\n\r\n")}).Finish()
}

func TestRules(t *testing.T) {
	for _, tc := range []struct {
		rules      Rules
		host, path string
		want       bool
	}{
		{Rules{}, "target.htb", "/", true},
		{Rules{}, "detectportal.firefox.com", "/success.txt?ipv4", false},
		{Rules{}, "DetectPortal.Firefox.com", "/", false},
		{Rules{ShowNoise: true}, "detectportal.firefox.com", "/", true},
		{Rules{}, "e5.o.lencr.org", "/", false},
		{Rules{}, "www.google.com", "/search?q=/generate_204", true},
		{Rules{}, "www.google.com", "/generate_204?x", false},
		{Rules{}, "detectportal.firefox.com.evil.htb", "/", true},

		{Rules{Scope: "# mine\n\ntarget\\.htb/"}, "target.htb", "/a", true},
		{Rules{Scope: "target\\.htb/"}, "other.htb", "/a", false},
		{Rules{Scope: "one|two\nthree"}, "THREE.htb", "/", true},
		{Rules{Scope: "target", Blacklist: "/logout"}, "target.htb", "/logout", false},
		{Rules{Blacklist: HostRule("a.b")}, "a.b", "/x", false},
		{Rules{Blacklist: HostRule("a.b")}, "aXb", "/x", true},
		{Rules{Blacklist: HostRule("a.b")}, "x.htb", "/?u=https://a.b/", true},

		{Rules{OnlyExt: ".php,.js,.jsx"}, "h", "/a.PHP?x=1.css", true},
		{Rules{OnlyExt: ".php,.js,.jsx"}, "h", "/a.json", false},
		{Rules{OnlyExt: ".php,.js,.jsx"}, "h", "/", false},
		{Rules{OnlyExt: "php, none"}, "h", "/api/users", true},
		{Rules{OnlyExt: `php\d?`}, "h", "/a.php5", true},
		{Rules{OnlyExt: "*.jsx?"}, "h", "/a.js", true},
		{Rules{OnlyExt: ".php,."}, "h", "/a.php", true},
		{Rules{HideExt: ".map"}, "h", "/a.js.map", false},
		{Rules{HideExt: ".map"}, "h", "/a.js", true},
	} {
		m, err := tc.rules.Compile()
		if err != nil {
			t.Errorf("%+v: %v", tc.rules, err)
			continue
		}
		if got := m.Allows(at(tc.host, tc.path)); got != tc.want {
			t.Errorf("%+v on %s%s: %v", tc.rules, tc.host, tc.path, got)
		}
	}
}

func TestRulesErrors(t *testing.T) {
	if _, err := (Rules{Blacklist: "ok\n(bad"}).Compile(); err == nil || !strings.Contains(err.Error(), "blacklist, line 2") {
		t.Error(err)
	}
	if _, err := (Rules{OnlyExt: "p(hp"}).Compile(); err == nil {
		t.Error("bad extension accepted")
	}
}

func TestAddRule(t *testing.T) {
	l := AddRule(AddRule(AddRule("", "a"), "b"), "a")
	if l != "a\nb" {
		t.Errorf("%q", l)
	}
}
