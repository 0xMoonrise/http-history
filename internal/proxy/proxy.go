// Package proxy is an intercepting HTTP/HTTPS proxy that reports raw traffic.
package proxy

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"time"

	"github.com/0xMoonrise/http-history/internal/history"
	"github.com/0xMoonrise/http-history/internal/httpmsg"
)

const (
	maxCapture = 10 << 20 // bytes of each message kept in the history
	OwnHost    = "http-history"
)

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

// client is a connection from a browser or another tool.
type client struct {
	*Proxy
	conn   net.Conn
	br     *bufio.Reader
	tunnel *target   // destination inside a CONNECT tunnel, nil for plain proxy requests
	up     *upstream // last server used, nil if none is open
}

// handle serves requests from one client connection. tunnel is the destination
// inside a CONNECT tunnel, nil for plain proxy requests.
func (p *Proxy) handle(conn net.Conn, br *bufio.Reader, tunnel *target) {
	c := &client{Proxy: p, conn: conn, br: br, tunnel: tunnel}
	defer c.hangUp()
	for c.serve() {
	}
}

// hangUp closes the connection to the server.
func (c *client) hangUp() {
	if c.up != nil {
		c.up.Close()
		c.up = nil
	}
}

// serve handles one request, and reports whether the connection can carry more.
func (c *client) serve() (more bool) {
	head, err := readHead(c.br)
	if err != nil {
		return false
	}
	req := httpmsg.Parse(head)
	method, uri, proto := httpmsg.ParseRequestLine(req.Start)
	if proto == "" {
		c.badRequest("malformed request line")
		return false
	}
	if method == "CONNECT" && c.tunnel == nil {
		c.connect(c.conn, c.br, uri)
		return false
	}
	to, path, err := c.route(uri)
	if err != nil {
		c.badRequest(err.Error())
		return false
	}
	if to.host == OwnHost {
		c.ownPage(c.conn, path)
		return false
	}

	if strings.EqualFold(req.Get("Expect"), "100-continue") {
		io.WriteString(c.conn, "HTTP/1.1 100 Continue\r\n\r\n")
	}
	var body bytes.Buffer
	if err := copyBody(&body, c.br, req, bodyNone); err != nil {
		return false
	}
	start := method + " " + path + " " + proto
	shown := rewriteHead(head, start, "proxy-connection", "proxy-authorization")
	e := history.Entry{ID: int(c.lastID.Add(1)), Time: time.Now(), Host: to.host, Port: to.port, TLS: to.tls,
		Req: truncate(shown, body.Bytes())}
	c.record(e) // shown as pending until it is recorded again with the response

	wire := append(rewriteHead(shown, start, "expect"), body.Bytes()...)
	respHead, err := c.send(to, method, wire)
	if err != nil {
		e.Note = "no response: " + err.Error()
		c.record(e)
		reply(c.conn, "502 Bad Gateway", "text/plain", "http-history: "+err.Error()+"\n")
		return false
	}
	e.Note = c.up.notice
	return c.respond(e, method, respHead) && !closes(req, proto)
}

func (c *client) badRequest(reason string) {
	reply(c.conn, "400 Bad Request", "text/plain", reason+"\n")
}

// route finds the server for a request target and the path to ask it for. A
// request made to the proxy itself, as if it were a website, goes to OwnHost.
func (c *client) route(uri string) (to target, path string, err error) {
	scheme, rest, ok := strings.Cut(uri, "://")
	if !ok || scheme != "http" && scheme != "https" { // only a path
		if c.tunnel != nil {
			return *c.tunnel, uri, nil
		}
		return target{host: OwnHost}, uri, nil
	}
	i := strings.IndexAny(rest, "/?")
	if i < 0 {
		i = len(rest)
	}
	authority, path := rest[:i], rest[i:]
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	if c.tunnel != nil {
		return *c.tunnel, path, nil
	}
	to, err = splitTarget(authority, scheme == "https")
	return to, path, err
}

// send writes a request to the server and returns the head of its response. It
// leaves the connection in c.up, reusing the previous one if possible.
func (c *client) send(to target, method string, wire []byte) (head []byte, err error) {
	if c.up != nil && (c.up.to != to || !c.up.alive()) {
		c.hangUp()
	}
	// The server may close an idle connection just as it is reused. Then it is
	// safe to try again, if the request does not change anything.
	retry := c.up != nil && (method == "GET" || method == "HEAD" || method == "OPTIONS")
	for {
		if c.up == nil {
			if c.up, err = dial(to); err != nil {
				c.up = nil
				return nil, err
			}
		}
		if _, err = c.up.Write(wire); err == nil {
			head, err = readFinalHead(c.up.br)
		}
		if err == nil {
			return head, nil
		}
		c.hangUp()
		if !retry {
			return nil, err
		}
		retry = false
	}
}

// respond forwards the response to the client as it arrives and records it. It
// reports whether the server allows more requests on the connection.
func (c *client) respond(e history.Entry, method string, head []byte) (more bool) {
	resp := httpmsg.Parse(head)
	status := httpmsg.StatusCode(resp.Start)
	capture := &capped{limit: maxCapture}
	capture.Write(head)
	_, err := c.conn.Write(head)
	if err != nil || status == 101 {
		e.Resp, e.Length = capture.buf, capture.total
		c.record(e)
		if err == nil { // the protocol changed, for example to WebSocket
			tunnel(c.conn, c.br, c.up, c.up.br)
		}
		return false
	}

	mode := bodyUntilClose
	if method == "HEAD" || status == 204 || status == 304 {
		mode = bodyForbidden
	}
	err = copyBody(io.MultiWriter(c.conn, capture), c.up.br, resp, mode)
	e.Resp, e.Length = capture.buf, capture.total
	if err != nil {
		e.Note = strings.TrimPrefix(e.Note+"; response interrupted: "+err.Error(), "; ")
	}
	c.record(e)
	untilClose := mode == bodyUntilClose && !framed(resp)
	return err == nil && !untilClose && !closes(resp, resp.Start)
}

// record sends a copy, so the UI never shares an entry that is still changing.
func (p *Proxy) record(e history.Entry) { p.events.push(Event{Entry: e.Finish()}) }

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
		u, err := net.DialTimeout("tcp", to.addr(), dialTimeout)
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

// truncate joins a message, keeping as much of the body as is recorded.
func truncate(head, body []byte) []byte {
	return append(append([]byte{}, head...), body[:min(len(body), maxCapture)]...)
}
