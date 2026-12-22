// Package curl turns captured requests into equivalent shell commands.
package curl

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/0xMoonrise/http-history/internal/history"
	"github.com/0xMoonrise/http-history/internal/httpmsg"
)

// Linux limits a single argument to 128 KiB; larger bodies go through stdin.
const maxArg = 100_000

func shellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:@%+,=", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// printfQuote encodes arbitrary bytes as a POSIX printf format. Newlines stay
// literal so that multipart bodies remain easy to edit.
func printfQuote(b []byte) string {
	var sb strings.Builder
	sb.WriteByte('\'')
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		switch {
		case r == '\'':
			sb.WriteString(`'\''`)
		case r == '\\':
			sb.WriteString(`\\`)
		case r == '%':
			sb.WriteString(`%%`)
		case r == '\r':
			sb.WriteString(`\r`)
		case r == '\n', r == '\t':
			sb.WriteRune(r)
		case r < 0x20, r >= 0x7f && r < 0xa0, r == utf8.RuneError && n == 1:
			for _, c := range b[:n] {
				fmt.Fprintf(&sb, `\%03o`, c)
			}
		default:
			sb.Write(b[:n])
		}
		b = b[n:]
	}
	sb.WriteByte('\'')
	return sb.String()
}

func needsPrintf(b []byte) bool {
	if len(b) > maxArg || !utf8.Valid(b) {
		return true
	}
	for _, r := range string(b) {
		if r < 0x20 && r != '\n' && r != '\t' || r >= 0x7f && r < 0xa0 {
			return true
		}
	}
	return false
}

// Command turns the request into an equivalent POSIX shell command. extra is
// inserted verbatim after "curl" (from the -curl-args flag).
func Command(e *history.Entry, extra string) string {
	req := httpmsg.Parse(e.Req)
	body := req.Dechunked()
	http2 := strings.HasPrefix(e.Proto, "HTTP/2")

	head := "curl -i -sS --compressed"
	if extra != "" {
		head += " " + extra
	}
	switch {
	case http2:
		head += " --http2"
	case e.Proto == "HTTP/1.0":
		head += " --http1.0"
	case e.TLS:
		head += " --http1.1"
	}

	url := e.URL()
	if !strings.HasPrefix(e.Path, "/") || strings.ContainsAny(e.Path, " #\\\"<>^`|") {
		// curl would reject or rewrite this target, so send it untouched.
		url = e.Origin() + "/"
		head += " --request-target " + shellQuote(e.Path)
	} else {
		p, _, _ := strings.Cut(e.Path, "?")
		if strings.Contains(p, "/.") {
			head += " --path-as-is"
		}
		if strings.ContainsAny(e.Path, "[]{}") {
			head += " --globoff"
		}
	}
	args := []string{head + " " + shellQuote(url)}

	switch {
	case e.Method == "HEAD":
		args = append(args, "--head")
	case e.Method == "GET" && len(body) == 0, e.Method == "POST" && len(body) > 0:
	default:
		args = append(args, "-X "+shellQuote(e.Method))
	}

	seen := map[string]bool{}
	for _, h := range req.Headers {
		name := strings.ToLower(h.Name)
		seen[name] = true
		switch name {
		case "content-length", "accept-encoding": // computed by curl
			continue
		case "host":
			if strings.EqualFold(h.Value, e.Authority()) {
				continue
			}
		case "connection", "keep-alive", "transfer-encoding", "upgrade":
			if http2 {
				continue
			}
		}
		if h.Name == "" || h.Name[0] == '@' { // -H @x would read a file
			continue
		}
		if strings.TrimSpace(h.Value) == "" {
			args = append(args, "-H "+shellQuote(h.Name+";"))
		} else {
			args = append(args, "-H "+shellQuote(h.Name+": "+h.Value))
		}
	}
	// Stop curl from adding headers the original request did not have.
	for _, name := range []string{"User-Agent", "Accept"} {
		if !seen[strings.ToLower(name)] {
			args = append(args, "-H "+shellQuote(name+":"))
		}
	}

	prefix := ""
	if len(body) > 0 {
		if !seen["content-type"] {
			args = append(args, "-H "+shellQuote("Content-Type:"))
		}
		if needsPrintf(body) {
			prefix = "printf -- " + printfQuote(body) + " |\n"
			args = append(args, "--data-binary @-")
		} else {
			args = append(args, "--data-raw "+shellQuote(string(body)))
		}
	}
	return prefix + strings.Join(args, " \\\n  ")
}
