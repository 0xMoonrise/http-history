// Package proxy is an intercepting HTTP/HTTPS proxy that reports raw traffic.
package proxy

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/0xMoonrise/http-history/internal/history"
	"github.com/0xMoonrise/http-history/internal/httpmsg"
)

const (
	maxHead    = 1 << 20
	maxCapture = 10 << 20 // bytes of each message kept in the history
	OwnHost    = "http-history"
)

// Event is what the proxy reports to the UI.
type Event struct {
	Entry *history.Entry
	Err   string
}

// Queue is an unbounded event queue: the proxy must keep serving while the UI
// is suspended by an external editor.
type Queue struct {
	mu    sync.Mutex
	items []Event
	ready chan struct{}
}

// NewQueue returns an empty queue.
func NewQueue() *Queue { return &Queue{ready: make(chan struct{}, 1)} }

func (q *Queue) push(ev Event) {
	q.mu.Lock()
	q.items = append(q.items, ev)
	q.mu.Unlock()
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

// Take blocks until there are events.
func (q *Queue) Take() []Event {
	<-q.ready
	return q.Drain()
}

// Drain returns the queued events without blocking.
func (q *Queue) Drain() []Event {
	q.mu.Lock()
	defer q.mu.Unlock()
	items := q.items
	q.items = nil
	return items
}

// Proxy is an intercepting HTTP/1.1 proxy. It works on raw bytes instead of
// net/http so that the history shows header order, case and duplicates exactly
// as they were on the wire.
type Proxy struct {
	ca     *Authority
	events *Queue
	lastID atomic.Int64
}

// New returns a proxy that numbers its entries after lastID.
func New(ca *Authority, events *Queue, lastID int) *Proxy {
	p := &Proxy{ca: ca, events: events}
	p.lastID.Store(int64(lastID))
	return p
}

// Serve accepts connections until l is closed.
func (p *Proxy) Serve(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				p.events.push(Event{Err: "proxy stopped: " + err.Error()})
			}
			return
		}
		go func() {
			defer c.Close()
			p.handle(c, bufio.NewReader(c), nil)
		}()
	}
}

type target struct {
	host string
	port int
	tls  bool
}

func (t target) addr() string { return net.JoinHostPort(t.host, strconv.Itoa(t.port)) }

func splitTarget(authority string, tls bool) (target, error) {
	t := target{host: authority, port: 80, tls: tls}
	if tls {
		t.port = 443
	}
	if h, p, err := net.SplitHostPort(authority); err == nil {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil {
			return t, fmt.Errorf("bad port in %q", authority)
		}
		t.host, t.port = h, int(n)
	}
	t.host = strings.Trim(t.host, "[]")
	if t.host == "" {
		return t, errors.New("missing host")
	}
	return t, nil
}

type upstream struct {
	net.Conn
	br     *bufio.Reader
	to     target
	notice string // certificate problem
}

// alive reports whether an idle connection can carry another request.
func (u *upstream) alive() bool {
	u.SetReadDeadline(time.Now().Add(time.Millisecond))
	_, err := u.br.Peek(1)
	u.SetReadDeadline(time.Time{})
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func dial(t target) (*upstream, error) {
	c, err := net.DialTimeout("tcp", t.addr(), 15*time.Second)
	if err != nil {
		return nil, err
	}
	u := &upstream{Conn: c, to: t}
	if t.tls {
		// Test targets often have invalid certificates, so accept them, but say so.
		tc := tls.Client(c, &tls.Config{ServerName: t.host, InsecureSkipVerify: true,
			MinVersion: tls.VersionTLS10, NextProtos: []string{"http/1.1"}})
		tc.SetDeadline(time.Now().Add(15 * time.Second))
		if err := tc.Handshake(); err != nil {
			c.Close()
			return nil, err
		}
		tc.SetDeadline(time.Time{})
		certs := tc.ConnectionState().PeerCertificates
		opts := x509.VerifyOptions{DNSName: t.host, Intermediates: x509.NewCertPool()}
		for _, ic := range certs[1:] {
			opts.Intermediates.AddCert(ic)
		}
		if _, err := certs[0].Verify(opts); err != nil {
			u.notice = "invalid server certificate: " + err.Error()
		}
		u.Conn = tc
	}
	u.br = bufio.NewReader(u.Conn)
	return u, nil
}

// handle serves requests from one client connection. fixed is the destination
// inside a CONNECT tunnel, nil for plain proxy requests.
func (p *Proxy) handle(c net.Conn, br *bufio.Reader, fixed *target) {
	var up *upstream
	defer func() {
		if up != nil {
			up.Close()
		}
	}()
	for {
		head, err := readHead(br)
		if err != nil {
			return
		}
		m := httpmsg.Parse(head)
		method, uri, proto := httpmsg.ParseRequestLine(m.Start)
		if proto == "" {
			reply(c, "400 Bad Request", "text/plain", "malformed request line\n")
			return
		}

		var to target
		if fixed != nil {
			to = *fixed
		} else if method == "CONNECT" {
			p.connect(c, br, uri)
			return
		}
		if scheme, rest, ok := strings.Cut(uri, "://"); ok && (scheme == "http" || scheme == "https") {
			i := strings.IndexAny(rest, "/?")
			if i < 0 {
				i = len(rest)
			}
			auth, path := rest[:i], rest[i:]
			if !strings.HasPrefix(path, "/") {
				path = "/" + path
			}
			if fixed == nil {
				if to, err = splitTarget(auth, scheme == "https"); err != nil {
					reply(c, "400 Bad Request", "text/plain", err.Error()+"\n")
					return
				}
			}
			uri = path
		} else if fixed == nil { // opened directly, not as a proxy
			p.ownPage(c, uri)
			return
		}
		if to.host == OwnHost {
			p.ownPage(c, uri)
			return
		}

		if strings.EqualFold(m.Get("Expect"), "100-continue") {
			io.WriteString(c, "HTTP/1.1 100 Continue\r\n\r\n")
		}
		var body bytes.Buffer
		if err := copyBody(&body, br, m, bodyNone); err != nil {
			return
		}
		start := method + " " + uri + " " + proto
		shown := rewriteHead(head, start, "proxy-connection", "proxy-authorization")
		e := history.Entry{ID: int(p.lastID.Add(1)), Time: time.Now(), Host: to.host, Port: to.port, TLS: to.tls,
			Req: truncate(shown, body.Bytes())}
		p.record(e)

		wire := append(rewriteHead(head, start, "proxy-connection", "proxy-authorization", "expect"), body.Bytes()...)
		if up != nil && (up.to != to || !up.alive()) {
			up.Close()
			up = nil
		}
		reused := up != nil
		var rhead []byte
		for {
			if up == nil {
				if up, err = dial(to); err != nil {
					up = nil
					break
				}
			}
			if _, err = up.Write(wire); err == nil {
				rhead, err = readFinalHead(up.br)
			}
			if err == nil {
				break
			}
			up.Close()
			up = nil
			// The server may close an idle connection just as it is reused.
			if !reused || method != "GET" && method != "HEAD" && method != "OPTIONS" {
				break
			}
			reused = false
		}
		if err != nil {
			e.Note = "no response: " + err.Error()
			p.record(e)
			reply(c, "502 Bad Gateway", "text/plain", "http-history: "+err.Error()+"\n")
			return
		}
		e.Note = up.notice

		rm := httpmsg.Parse(rhead)
		status := httpmsg.StatusCode(rm.Start)
		capture := &capped{limit: maxCapture}
		capture.Write(rhead)
		if _, err := c.Write(rhead); err != nil {
			setResponse(&e, capture)
			p.record(e)
			return
		}
		if status == 101 {
			setResponse(&e, capture)
			p.record(e)
			tunnel(c, br, up, up.br)
			return
		}
		mode := bodyUntilClose
		if method == "HEAD" || status == 204 || status == 304 {
			mode = bodyForbidden
		}
		err = copyBody(io.MultiWriter(c, capture), up.br, rm, mode)
		setResponse(&e, capture)
		if err != nil {
			e.Note = strings.TrimPrefix(e.Note+"; response interrupted: "+err.Error(), "; ")
		}
		p.record(e)
		if err != nil || mode == bodyUntilClose && !framed(rm) || closes(m, proto) || closes(rm, rm.Start) {
			return
		}
	}
}

// record sends a copy, so the UI never shares an entry that is still changing.
func (p *Proxy) record(e history.Entry) { p.events.push(Event{Entry: e.Finish()}) }

func setResponse(e *history.Entry, c *capped) { e.Resp, e.Length = c.Bytes(), c.total }

func (p *Proxy) connect(c net.Conn, br *bufio.Reader, uri string) {
	to, err := splitTarget(uri, true)
	if err != nil {
		reply(c, "400 Bad Request", "text/plain", err.Error()+"\n")
		return
	}
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	first, err := br.Peek(1)
	if err != nil {
		return
	}
	switch {
	case first[0] == 0x16: // TLS handshake
		tc := tls.Server(&bufferedConn{c, br}, &tls.Config{
			NextProtos: []string{"http/1.1"},
			GetCertificate: func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
				if h.ServerName != "" {
					return p.ca.certFor(h.ServerName)
				}
				return p.ca.certFor(to.host)
			},
		})
		if err := tc.Handshake(); err != nil {
			if !errors.Is(err, io.EOF) {
				p.events.push(Event{Err: "TLS with client failed for " + to.host + ", is the CA trusted? " + err.Error()})
			}
			return
		}
		defer tc.Close()
		p.handle(tc, bufio.NewReader(tc), &to)
	case first[0] >= 'A' && first[0] <= 'Z': // plain HTTP, e.g. ws://
		to.tls = false
		p.handle(c, br, &to)
	default: // some other protocol
		u, err := net.DialTimeout("tcp", to.addr(), 15*time.Second)
		if err != nil {
			return
		}
		defer u.Close()
		tunnel(c, br, u, u)
	}
}

type bufferedConn struct {
	net.Conn
	r io.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) { return b.r.Read(p) }

func tunnel(a net.Conn, ar io.Reader, b net.Conn, br io.Reader) {
	done := make(chan struct{}, 2)
	go func() { io.Copy(b, ar); done <- struct{}{} }()
	go func() { io.Copy(a, br); done <- struct{}{} }()
	<-done
	a.Close()
	b.Close()
	<-done
}

func reply(w io.Writer, status, ctype, body string) {
	fmt.Fprintf(w, "HTTP/1.1 %s\r\nContent-Type: %s\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", status, ctype, len(body), body)
}

// ownPage serves the CA certificate to the browser that has to trust it.
func (p *Proxy) ownPage(w io.Writer, path string) {
	if path == "/ca.pem" {
		reply(w, "200 OK", "application/x-x509-ca-cert", string(p.ca.pem))
		return
	}
	reply(w, "200 OK", "text/html; charset=utf-8", "<!doctype html><title>http-history</title>"+
		"<body style=\"font:16px sans-serif;max-width:40em;margin:4em auto\"><h1>http-history</h1>"+
		"<p>The proxy is running. <a href=\"/ca.pem\">Download the CA certificate</a> and trust it for websites to intercept HTTPS.</p>")
}

// ---- HTTP/1.1 framing ----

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

// capped keeps the first limit bytes and counts the rest.
type capped struct {
	buf          []byte
	limit, total int
}

func (c *capped) Write(p []byte) (int, error) {
	c.total += len(p)
	c.buf = append(c.buf, p[:min(len(p), max(0, c.limit-len(c.buf)))]...)
	return len(p), nil
}

func (c *capped) Bytes() []byte { return c.buf }

func truncate(head, body []byte) []byte {
	return append(append([]byte{}, head...), body[:min(len(body), maxCapture)]...)
}
