package tui

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/mattn/go-runewidth"
	"github.com/muesli/termenv"

	"github.com/0xMoonrise/http-history/internal/httpmsg"
)

const (
	maxHighlight = 128 << 10 // the rest of the body is shown without colours
	maxShown     = 1 << 20
	maxHex       = 8 << 10
)

// Message colours. Names are blue and values red, for dark backgrounds.
const (
	colName   = "#7aa2f7"
	colValue  = "#e0787e"
	colMethod = "#ffb86c"
	colDim    = "#7f849c"
	colOK     = "#8bd49c"
	colRedir  = "#7dcfff"
	colWarn   = "#ffb86c"
	colErr    = "#ff6b81"

	bgMatchLine = "#2f3146" // lines with a search match
	bgMatch     = "#565a7a" // the matching text itself
	bgSelect    = "#3d59a1" // selected to be copied
)

type span struct{ text, color string }

// row is one screen line; plain is kept for searching.
type row struct {
	styled, plain string
	cont          bool // continues the line of the previous row
}

var chromaStyle = styles.Get("catppuccin-mocha")

func statusColor(code int) string {
	switch code / 100 {
	case 2:
		return colOK
	case 3:
		return colRedir
	case 4:
		return colWarn
	case 5:
		return colErr
	}
	return colDim
}

// clean makes untrusted text safe to print: responses may contain escape
// sequences meant to manipulate the terminal.
func clean(s string) string {
	if !utf8.ValidString(s) { // assume latin-1
		var sb strings.Builder
		for i := 0; i < len(s); i++ {
			sb.WriteRune(rune(s[i]))
		}
		s = sb.String()
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n', r == '\t':
			return r
		case r < 0x20, r >= 0x7f && r < 0xa0, r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
			return '·'
		}
		return r
	}, s)
}

func isBinary(ct string, b []byte) bool {
	switch httpmsg.ShortMIME(ct) {
	case "image", "font", "media":
		return !strings.Contains(ct, "svg")
	}
	return bytes.IndexByte(b[:min(len(b), 4096)], 0) >= 0
}

// messageLines formats a raw HTTP message. It may stop early if ctx is cancelled.
func messageLines(ctx context.Context, raw []byte, isRequest, pretty bool) [][]span {
	if len(raw) == 0 {
		return plainLines("(empty)", colDim)
	}
	m := httpmsg.Parse(raw)
	lines := [][]span{startLine(m.Start, isRequest)}
	for _, h := range m.Headers {
		lines = append(lines, headerLine(h))
	}
	lines = append(lines, nil)

	body, ct := m.Dechunked(), m.ContentType()
	if pretty {
		body = m.Decoded()
	}
	if len(body) > 0 {
		lines = append(lines, bodyLines(ctx, body, ct, pretty)...)
	}
	return lines
}

func startLine(s string, isRequest bool) []span {
	s = clean(s)
	if isRequest {
		method, target, proto := httpmsg.ParseRequestLine(s)
		p, q, hasQuery := strings.Cut(target, "?")
		out := []span{{method, colMethod}, {" " + p, ""}}
		if hasQuery {
			out = append(out, span{"?", colDim})
			out = append(out, pairs(q, "&")...)
		}
		return append(out, span{" " + proto, colDim})
	}
	proto, rest, _ := strings.Cut(s, " ")
	return []span{{proto + " ", colDim}, {rest, statusColor(httpmsg.StatusCode(s))}}
}

func headerLine(h httpmsg.Header) []span {
	name, value := clean(h.Name), clean(h.Value)
	out := []span{{name, colName}, {": ", colDim}}
	switch strings.ToLower(name) {
	case "cookie", "set-cookie":
		return append(out, pairs(value, ";")...)
	}
	return append(out, span{value, ""})
}

// pairs colours a=b lists such as cookies, query strings and form bodies.
func pairs(s, sep string) []span {
	var out []span
	for i, p := range strings.Split(s, sep) {
		if i > 0 {
			out = append(out, span{sep, colDim})
		}
		k, v, ok := strings.Cut(p, "=")
		out = append(out, span{k, colName})
		if ok {
			out = append(out, span{"=", colDim}, span{v, colValue})
		}
	}
	return out
}

func bodyLines(ctx context.Context, body []byte, ct string, pretty bool) [][]span {
	if isBinary(ct, body) {
		dump := hex.Dump(body[:min(len(body), maxHex)])
		if len(body) > maxHex {
			dump += "… truncated, press v to open the full message"
		}
		return plainLines(dump, colDim)
	}
	truncated := len(body) > maxShown
	if truncated {
		body = body[:maxShown]
	}
	lang := language(ct, body)
	if pretty && lang == "json" {
		var buf bytes.Buffer
		if json.Indent(&buf, body, "", "  ") == nil {
			body = buf.Bytes()
		}
	}
	text := clean(string(body))
	var out [][]span
	if ct == "application/x-www-form-urlencoded" {
		out = [][]span{pairs(strings.ReplaceAll(text, "\n", "·"), "&")}
	} else {
		out = highlight(ctx, text, lang)
	}
	if truncated {
		out = append(out, []span{{"… truncated, press v to open the full message", colWarn}})
	}
	return out
}

func language(ct string, body []byte) string {
	switch httpmsg.ShortMIME(ct) {
	case "JSON":
		return "json"
	case "HTML":
		return "html"
	case "script":
		return "javascript"
	case "CSS":
		return "css"
	case "XML", "image":
		return "xml"
	}
	// Many APIs label JSON and HTML as text/plain or not at all.
	t := bytes.TrimSpace(body)
	if len(t) > 0 && (t[0] == '{' || t[0] == '[') && json.Valid(t) {
		return "json"
	}
	if bytes.HasPrefix(bytes.ToLower(t[:min(len(t), 16)]), []byte("<!doctype html")) {
		return "html"
	}
	return ""
}

func plainLines(s, color string) [][]span {
	var out [][]span
	for _, l := range strings.Split(s, "\n") {
		out = append(out, []span{{l, color}})
	}
	return out
}

func highlight(ctx context.Context, text, lang string) [][]span {
	lexer := lexers.Get(lang)
	if lang == "" || lexer == nil {
		return plainLines(text, "")
	}
	rest := ""
	if len(text) > maxHighlight {
		cut := maxHighlight
		for !utf8.RuneStart(text[cut]) {
			cut--
		}
		text, rest = text[:cut], text[cut:]
	}
	it, err := chroma.Coalesce(lexer).Tokenise(&chroma.TokeniseOptions{State: "root", EnsureLF: false}, text)
	if err != nil {
		return plainLines(text+rest, "")
	}
	lines := [][]span{nil}
	add := func(s, color string) {
		for i, part := range strings.Split(s, "\n") {
			if i > 0 {
				lines = append(lines, nil)
			}
			if part != "" {
				lines[len(lines)-1] = append(lines[len(lines)-1], span{part, color})
			}
		}
	}
	colors := map[chroma.TokenType]string{} // looking one up in the style is slow
	for tok := it(); tok != chroma.EOF && ctx.Err() == nil; tok = it() {
		color, ok := colors[tok.Type]
		if !ok {
			if c := chromaStyle.Get(tok.Type).Colour; c.IsSet() {
				color = c.String()
			}
			colors[tok.Type] = color
		}
		add(tok.Value, color)
	}
	add(rest, "")
	return lines
}

// wrap breaks lines at width cells. Every row carries its own colour codes, so
// any slice of rows can be printed on its own.
func wrap(lines [][]span, width int) []row {
	width = max(width, 4)
	var out []row
	var styled, plain, chunk strings.Builder
	for _, line := range lines {
		col, cont := 0, false
		flushRow := func() {
			out = append(out, row{styled.String(), plain.String(), cont})
			cont = true
			styled.Reset()
			plain.Reset()
			col = 0
		}
		for _, sp := range line {
			open := sgr(sp.color)
			flushChunk := func() {
				if chunk.Len() == 0 {
					return
				}
				plain.WriteString(chunk.String())
				if open != "" {
					styled.WriteString(open + chunk.String() + "\x1b[0m")
				} else {
					styled.WriteString(chunk.String())
				}
				chunk.Reset()
			}
			for _, r := range strings.ReplaceAll(sp.text, "\t", "    ") {
				w := runewidth.RuneWidth(r)
				if col+w > width {
					flushChunk()
					flushRow()
				}
				chunk.WriteRune(r)
				col += w
			}
			flushChunk()
		}
		flushRow()
	}
	return out
}

// markMatches gives a styled line a light background, and a lighter one to the
// text matching query, which must be in lower case.
func markMatches(styled, query string) string {
	lineBg, matchBg := sequence(bgMatchLine, true), sequence(bgMatch, true)
	if lineBg == "" || query == "" {
		return styled
	}
	text := []rune(strings.ToLower(ansi.Strip(styled)))
	q := []rune(query)
	matched := make([]bool, len(text))
	for i := 0; i+len(q) <= len(text); i++ {
		if slices.Equal(text[i:i+len(q)], q) {
			for j := range q {
				matched[i+j] = true
			}
		}
	}
	return paint(styled, -1, func(i int) string {
		if i < len(matched) && matched[i] {
			return matchBg
		}
		return lineBg
	})
}

// paint sets the background of each character of a styled line, "" for none,
// and shows a cursor on one of them unless it is negative.
func paint(styled string, cursor int, background func(i int) string) string {
	cursor = min(cursor, utf8.RuneCountInString(ansi.Strip(styled))-1)
	var sb strings.Builder
	bg, n := "", 0
	for len(styled) > 0 {
		if styled[0] == '\x1b' { // copy colours; a reset also clears the background
			end := strings.IndexByte(styled, 'm') + 1
			if end == 0 {
				break
			}
			sb.WriteString(styled[:end])
			styled, bg = styled[end:], ""
			continue
		}
		if want := background(n); want != bg {
			if want == "" {
				sb.WriteString("\x1b[49m")
			}
			sb.WriteString(want)
			bg = want
		}
		_, size := utf8.DecodeRuneInString(styled)
		if n == cursor {
			sb.WriteString("\x1b[7m" + styled[:size] + "\x1b[27m")
		} else {
			sb.WriteString(styled[:size])
		}
		styled = styled[size:]
		n++
	}
	return sb.String() + "\x1b[0m"
}

// sgr returns the escape sequence for a hex colour in the terminal's profile.
func sgr(hex string) string { return sequence(hex, false) }

// sequences caches the result of sequence, which runs for every piece of text.
var sequences sync.Map // sequenceKey to string

type sequenceKey struct {
	profile    termenv.Profile
	hex        string
	background bool
}

func sequence(hex string, background bool) string {
	if hex == "" {
		return ""
	}
	key := sequenceKey{lipgloss.ColorProfile(), hex, background}
	if seq, ok := sequences.Load(key); ok {
		return seq.(string)
	}
	seq := ""
	if c := key.profile.Color(hex); c != nil {
		if s := c.Sequence(background); s != "" {
			seq = "\x1b[" + s + "m"
		}
	}
	sequences.Store(key, seq)
	return seq
}
