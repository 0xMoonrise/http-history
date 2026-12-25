// Package httpmsg splits raw HTTP/1 messages without normalising anything.
package httpmsg

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"io"
	"net/http/httputil"
	"strconv"
	"strings"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
)

const maxDecoded = 10 << 20

// Header is a header line, with the name as it was sent.
type Header struct{ Name, Value string }

// Message is a raw HTTP message split in place, without normalising anything.
type Message struct {
	Start   string // request line or status line
	Headers []Header
	Body    []byte
}

// Parse splits a raw message.
func Parse(raw []byte) Message {
	var m Message
	first := true
	for len(raw) > 0 {
		line := raw
		if i := bytes.IndexByte(raw, '\n'); i >= 0 {
			line, raw = raw[:i], raw[i+1:]
		} else {
			raw = nil
		}
		s := strings.TrimSuffix(string(line), "\r")
		if first {
			m.Start, first = s, false
			continue
		}
		if s == "" {
			m.Body = raw
			break
		}
		name, value, _ := strings.Cut(s, ":")
		m.Headers = append(m.Headers, Header{name, strings.TrimPrefix(value, " ")})
	}
	return m
}

// Get returns the first header with that name, ignoring case.
func (m Message) Get(name string) string {
	for _, h := range m.Headers {
		if strings.EqualFold(h.Name, name) {
			return strings.TrimSpace(h.Value)
		}
	}
	return ""
}

// ContentType is the media type in lower case, without parameters.
func (m Message) ContentType() string {
	t, _, _ := strings.Cut(m.Get("Content-Type"), ";")
	return strings.ToLower(strings.TrimSpace(t))
}

// Dechunked undoes chunked framing. If the framing is
// invalid the body is returned as is.
func (m Message) Dechunked() []byte {
	if !strings.Contains(strings.ToLower(m.Get("Transfer-Encoding")), "chunked") {
		return m.Body
	}
	b, err := io.ReadAll(httputil.NewChunkedReader(bytes.NewReader(m.Body)))
	if err != nil {
		return m.Body
	}
	return b
}

// Decoded returns the body without transfer and content encodings. If the body
// does not match its declared encoding the bytes are returned unchanged.
func (m Message) Decoded() []byte {
	b := m.Dechunked()
	encs := strings.Split(strings.ToLower(m.Get("Content-Encoding")), ",")
	for i := len(encs) - 1; i >= 0; i-- {
		var r io.Reader
		var err error
		switch strings.TrimSpace(encs[i]) {
		case "gzip", "x-gzip":
			r, err = gzip.NewReader(bytes.NewReader(b))
		case "deflate":
			r, err = zlib.NewReader(bytes.NewReader(b))
		case "br":
			r = brotli.NewReader(bytes.NewReader(b))
		case "zstd":
			var zr *zstd.Decoder
			if zr, err = zstd.NewReader(bytes.NewReader(b), zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true)); err == nil {
				defer zr.Close()
				r = zr
			}
		default:
			continue
		}
		if err != nil {
			return b
		}
		out, err := io.ReadAll(io.LimitReader(r, maxDecoded))
		if err != nil && len(out) == 0 {
			return b
		}
		b = out
	}
	return b
}

// ParseRequestLine splits "GET / HTTP/1.1".
func ParseRequestLine(s string) (method, target, proto string) {
	method, rest, _ := strings.Cut(s, " ")
	if i := strings.LastIndex(rest, " "); i >= 0 && strings.HasPrefix(rest[i+1:], "HTTP/") {
		return method, rest[:i], rest[i+1:]
	}
	return method, rest, ""
}

// StatusCode reads the code from a status line, 0 if there is none.
func StatusCode(line string) int {
	if f := strings.Fields(line); len(f) > 1 {
		n, _ := strconv.Atoi(f[1])
		return n
	}
	return 0
}

// ShortMIME is a one word description of a content type.
func ShortMIME(ct string) string {
	switch {
	case ct == "":
		return ""
	case strings.Contains(ct, "json"):
		return "JSON"
	case strings.Contains(ct, "html"):
		return "HTML"
	case strings.Contains(ct, "javascript"), strings.Contains(ct, "ecmascript"):
		return "script"
	case ct == "text/css":
		return "CSS"
	case strings.HasPrefix(ct, "image/"):
		return "image"
	case strings.HasPrefix(ct, "font/"), strings.Contains(ct, "font"):
		return "font"
	case strings.HasPrefix(ct, "video/"), strings.HasPrefix(ct, "audio/"):
		return "media"
	case strings.Contains(ct, "xml"):
		return "XML"
	case strings.HasPrefix(ct, "text/"):
		return "text"
	}
	return "binary"
}
