package history

import (
	"fmt"
	"regexp"
	"strings"
)

// Rules decide which entries belong in the list. They only hide: everything is
// still recorded. Rules are kept as the user typed them.
type Rules struct {
	Scope     string `json:"scope,omitempty"`     // regexes, one per line; empty means everything
	Blacklist string `json:"blacklist,omitempty"` // regexes, one per line
	OnlyExt   string `json:"onlyExt,omitempty"`   // such as .php,.jsx?
	HideExt   string `json:"hideExt,omitempty"`
	ShowNoise bool   `json:"showNoise,omitempty"` // show background traffic, see Noise
}

// Matcher is the compiled form of Rules. The zero value hides only noise.
type Matcher struct {
	scope, blacklist []*regexp.Regexp
	onlyExt, hideExt []*regexp.Regexp
	showNoise        bool
}

// Compile reports the first invalid regex, if any.
func (r Rules) Compile() (Matcher, error) {
	m := Matcher{showNoise: r.ShowNoise}
	var err error
	if m.scope, err = compileLines("scope", r.Scope); err != nil {
		return m, err
	}
	if m.blacklist, err = compileLines("blacklist", r.Blacklist); err != nil {
		return m, err
	}
	if m.onlyExt, err = compileExts(r.OnlyExt); err != nil {
		return m, err
	}
	m.hideExt, err = compileExts(r.HideExt)
	return m, err
}

func compileLines(name, s string) ([]*regexp.Regexp, error) {
	var out []*regexp.Regexp
	for i, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		re, err := regexp.Compile("(?i)" + line)
		if err != nil {
			return nil, fmt.Errorf("%s, line %d: %w", name, i+1, err)
		}
		out = append(out, re)
	}
	return out, nil
}

// noExt stands for paths without an extension, such as / or /api/users.
const noExt = "none"

// compileExts reads a list such as ".php, js, jsx?". Each item is a regex that
// has to match the whole extension.
func compileExts(s string) ([]*regexp.Regexp, error) {
	var out []*regexp.Regexp
	for _, item := range strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(", \t\n", r) }) {
		item = strings.TrimPrefix(strings.TrimPrefix(item, "*"), ".")
		if item == "" {
			continue // still typing
		}
		if strings.EqualFold(item, noExt) {
			item = ""
		}
		re, err := regexp.Compile("(?i)^(?:" + item + ")$")
		if err != nil {
			return nil, fmt.Errorf("extension %q: %w", item, err)
		}
		out = append(out, re)
	}
	return out, nil
}

func anyMatch(res []*regexp.Regexp, s string) bool {
	for _, re := range res {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

// Allows reports whether the rules let e be shown.
func (m Matcher) Allows(e *Entry) bool {
	url := e.URL()
	switch {
	case !m.showNoise && IsNoise(e),
		len(m.scope) > 0 && !anyMatch(m.scope, url),
		anyMatch(m.blacklist, url),
		len(m.onlyExt) > 0 && !anyMatch(m.onlyExt, e.Ext),
		anyMatch(m.hideExt, e.Ext):
		return false
	}
	return true
}

// Wants reports whether the extension of e was explicitly asked for, which
// overrides the hiding of static files.
func (m Matcher) Wants(e *Entry) bool { return anyMatch(m.onlyExt, e.Ext) }

// HostRule is a regex for every URL of a host, on any port.
func HostRule(host string) string {
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return `^https?://` + regexp.QuoteMeta(host) + `(:\d+)?/`
}

// AddRule appends a line to a list unless it is already there.
func AddRule(list, rule string) string {
	for _, l := range strings.Split(list, "\n") {
		if strings.TrimSpace(l) == rule {
			return list
		}
	}
	if list = strings.TrimRight(list, "\n"); list == "" {
		return rule
	}
	return list + "\n" + rule
}
