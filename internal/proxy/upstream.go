package proxy

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

const dialTimeout = 15 * time.Second

// target is the server a request goes to.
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

// upstream is a connection to a server, reused while the client keeps asking for it.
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
	c, err := net.DialTimeout("tcp", t.addr(), dialTimeout)
	if err != nil {
		return nil, err
	}
	u := &upstream{Conn: c, to: t}
	if t.tls {
		// Test targets often have invalid certificates, so accept them, but say so.
		tc := tls.Client(c, &tls.Config{ServerName: t.host, InsecureSkipVerify: true,
			MinVersion: tls.VersionTLS10, NextProtos: []string{"http/1.1"}})
		tc.SetDeadline(time.Now().Add(dialTimeout))
		if err := tc.Handshake(); err != nil {
			c.Close()
			return nil, err
		}
		tc.SetDeadline(time.Time{})
		if err := verify(tc.ConnectionState().PeerCertificates, t.host); err != nil {
			u.notice = "invalid server certificate: " + err.Error()
		}
		u.Conn = tc
	}
	u.br = bufio.NewReader(u.Conn)
	return u, nil
}

// verify returns what is wrong with the certificate of the server, if anything.
func verify(certs []*x509.Certificate, host string) error {
	opts := x509.VerifyOptions{DNSName: host, Intermediates: x509.NewCertPool()}
	for _, c := range certs[1:] {
		opts.Intermediates.AddCert(c)
	}
	_, err := certs[0].Verify(opts)
	return err
}
