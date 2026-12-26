package proxy

// HTTP/1.1 framing: where a message starts and ends on the wire.

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/0xMoonrise/http-history/internal/httpmsg"
)

const maxHead = 1 << 20

// readHead returns everything up to and including the blank line.
func readHead(br *bufio.Reader) ([]byte, error) {
	var head []byte
	lineStart := 0
	for {
		part, err := br.ReadSlice('\n')
		head = append(head, part...)
		if len(head) > maxHead {
			return nil, errors.New("headers too large")
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			if err == io.EOF && len(head) > 0 {
				err = io.ErrUnexpectedEOF
			}
			return nil, err
		}
		if len(bytes.TrimRight(head[lineStart:], "\r\n")) == 0 {
			if lineStart > 0 {
				return head, nil
			}
			head = head[:0] // stray blank line before the message
		}
		lineStart = len(head)
	}
}

// readFinalHead skips interim responses such as 100 Continue.
func readFinalHead(br *bufio.Reader) ([]byte, error) {
	for {
		head, err := readHead(br)
		if err != nil {
			return nil, err
		}
		start := httpmsg.Parse(head).Start
		if !strings.HasPrefix(start, "HTTP/1.") {
			return nil, fmt.Errorf("not an HTTP/1 response: %.40q", start)
		}
		if s := httpmsg.StatusCode(start); s == 101 || s >= 200 {
			return head, nil
		}
	}
}

// rewriteHead replaces the first line and removes headers, leaving the rest
// byte for byte.
func rewriteHead(head []byte, start string, drop ...string) []byte {
	lines := bytes.SplitAfter(head, []byte("\n"))
	out := []byte(start + "\r\n")
next:
	for _, l := range lines[1:] {
		name, _, _ := bytes.Cut(l, []byte(":"))
		for _, d := range drop {
			if strings.EqualFold(string(name), d) {
				continue next
			}
		}
		out = append(out, l...)
	}
	return out
}

type bodyMode int

const (
	bodyNone       bodyMode = iota // no framing headers means no body (requests)
	bodyUntilClose                 // no framing headers means read to EOF (responses)
	bodyForbidden                  // never a body, whatever the headers say
)

func isChunked(m httpmsg.Message) bool {
	return strings.Contains(strings.ToLower(m.Get("Transfer-Encoding")), "chunked")
}

func framed(m httpmsg.Message) bool { return isChunked(m) || m.Get("Content-Length") != "" }

func closes(m httpmsg.Message, startLine string) bool {
	conn := strings.ToLower(m.Get("Connection"))
	return strings.Contains(conn, "close") ||
		strings.Contains(startLine, "HTTP/1.0") && !strings.Contains(conn, "keep-alive")
}

// copyBody forwards a body as it arrives, keeping its original framing.
func copyBody(dst io.Writer, br *bufio.Reader, m httpmsg.Message, mode bodyMode) error {
	switch {
	case mode == bodyForbidden:
		return nil
	case isChunked(m):
		return copyChunked(dst, br)
	case m.Get("Content-Length") != "":
		n, err := strconv.ParseInt(m.Get("Content-Length"), 10, 64)
		if err != nil || n < 0 {
			return fmt.Errorf("bad Content-Length %q", m.Get("Content-Length"))
		}
		return copyN(dst, br, n)
	case mode == bodyUntilClose:
		_, err := io.Copy(dst, br)
		return err
	}
	return nil
}

func copyN(dst io.Writer, r io.Reader, n int64) error {
	_, err := io.CopyN(dst, r, n)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return err
}

func copyChunked(dst io.Writer, br *bufio.Reader) error {
	line := func() (string, error) {
		b, err := br.ReadSlice('\n')
		if err != nil {
			return "", fmt.Errorf("bad chunk: %w", err)
		}
		_, err = dst.Write(b)
		return strings.TrimSpace(string(b)), err
	}
	for {
		s, err := line()
		if err != nil {
			return err
		}
		size, _, _ := strings.Cut(s, ";")
		n, err := strconv.ParseInt(strings.TrimSpace(size), 16, 62)
		if err != nil || n < 0 {
			return fmt.Errorf("bad chunk size %.20q", size)
		}
		if n == 0 {
			break
		}
		if err := copyN(dst, br, n); err != nil {
			return err
		}
		if _, err := line(); err != nil { // CRLF after the data
			return err
		}
	}
	for { // trailers
		if s, err := line(); err != nil || s == "" {
			return err
		}
	}
}
