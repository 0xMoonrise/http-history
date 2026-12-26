package history

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/0xMoonrise/http-history/internal/httpmsg"
)

type term struct {
	key, val string
	neg      bool
}

// Filter is a list of terms that must all match.
type Filter []term

var filterKeys = map[string]bool{
	"host": true, "path": true, "method": true, "status": true, "mime": true,
	"ext": true, "req": true, "resp": true, "params": true,
}

// ParseFilter reads space separated terms, all of which must match:
//
//	login host:indeed status:4xx,500 method:post -mime:script resp:"csrf token"
func ParseFilter(s string) Filter {
	var f Filter
	for _, w := range splitQuoted(strings.ToLower(s)) {
		t := term{val: w}
		if len(w) > 1 && (w[0] == '-' || w[0] == '!') {
			t.neg, t.val = true, w[1:]
		}
		if k, v, ok := strings.Cut(t.val, ":"); ok && filterKeys[k] {
			if v == "" {
				continue // still typing
			}
			t.key, t.val = k, v
		}
		f = append(f, t)
	}
	return f
}

func splitQuoted(s string) []string {
	var out []string
	var cur strings.Builder
	quoted := false
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, r := range s {
		switch {
		case r == '"':
			quoted = !quoted
		case r == ' ' && !quoted:
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return out
}

// Slow reports whether the filter reads message contents, which is too
// expensive to redo on every key press.
func (f Filter) Slow() bool {
	for _, t := range f {
		if t.key == "req" || t.key == "resp" {
			return true
		}
	}
	return false
}

// Matches reports whether e satisfies every term.
func (f Filter) Matches(e *Entry) bool {
	for _, t := range f {
		if t.matches(e) == t.neg {
			return false
		}
	}
	return true
}

func (t term) matches(e *Entry) bool {
	switch t.key {
	case "":
		return strings.Contains(strings.ToLower(e.URL()), t.val)
	case "host":
		return strings.Contains(strings.ToLower(e.Host), t.val)
	case "path":
		return strings.Contains(strings.ToLower(e.Path), t.val)
	case "req":
		return bytes.Contains(bytes.ToLower(e.Req), []byte(t.val))
	case "resp":
		if e.bodyText == nil {
			m := httpmsg.Parse(e.Resp)
			head := e.Resp[:len(e.Resp)-len(m.Body)]
			e.bodyText = bytes.ToLower(append(append([]byte{}, head...), m.Decoded()...))
		}
		return bytes.Contains(e.bodyText, []byte(t.val))
	case "params":
		return e.Params == truthy(t.val)
	}
	for _, v := range strings.Split(t.val, ",") {
		if v == "" {
			continue
		}
		switch t.key {
		case "method":
			if strings.EqualFold(e.Method, v) {
				return true
			}
		case "mime":
			if strings.Contains(strings.ToLower(e.MIME), v) {
				return true
			}
		case "ext":
			if e.Ext == v {
				return true
			}
		case "status": // 404, 4xx, 40x, or a prefix while typing
			if strings.HasPrefix(strconv.Itoa(e.Status), strings.TrimRight(v, "x")) {
				return true
			}
		}
	}
	return false
}

func truthy(s string) bool { return s == "yes" || s == "true" || s == "1" || s == "y" }

var staticExt = map[string]bool{
	"css": true, "png": true, "jpg": true, "jpeg": true, "gif": true, "svg": true, "ico": true,
	"webp": true, "avif": true, "woff": true, "woff2": true, "ttf": true, "otf": true, "mp4": true, "webm": true,
}

// IsStatic reports content that is rarely interesting: CSS, images, fonts, media and binaries.
// Before the response, and in a 304 without a type, it goes by what the browser
// asked for, so that the entry does not show up just to be hidden later.
func IsStatic(e *Entry) bool {
	switch e.MIME {
	case "CSS", "image", "font", "media", "binary":
		return true
	case "":
		return staticExt[e.Ext] || e.asset && (e.Pending() || e.Status == 304)
	}
	return false
}
