package proxy

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/0xMoonrise/http-history/internal/history"
	"github.com/0xMoonrise/http-history/internal/httpmsg"
	"github.com/0xMoonrise/http-history/internal/wiretest"
)

// startTestProxy returns the proxy and a client that trusts its CA.
func startTestProxy(t *testing.T) (*Proxy, string, *http.Client) {
	t.Helper()
	ca, err := LoadAuthority(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	p := New(ca, NewQueue(), 0)
	go p.Serve(l)
	pool := x509.NewCertPool()
	pool.AddCert(ca.cert)
	u, _ := url.Parse("http://" + l.Addr().String())
	tr := &http.Transport{Proxy: http.ProxyURL(u), TLSClientConfig: &tls.Config{RootCAs: pool}}
	t.Cleanup(tr.CloseIdleConnections)
	return p, l.Addr().String(), &http.Client{Transport: tr, Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// collect waits until n entries are complete.
func collect(t *testing.T, p *Proxy, n int) []*history.Entry {
	t.Helper()
	var entries []*history.Entry
	index := map[int]int{}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, ev := range p.events.Drain() {
			if ev.Err != "" {
				t.Logf("event: %s", ev.Err)
			}
			if ev.Entry != nil {
				if i, ok := index[ev.Entry.ID]; ok {
					entries[i] = ev.Entry
				} else {
					index[ev.Entry.ID] = len(entries)
					entries = append(entries, ev.Entry)
				}
			}
		}
		done := 0
		for _, e := range entries {
			if len(e.Resp) > 0 || e.Note != "" {
				done++
			}
		}
		if done >= n {
			return entries
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("only %d entries", len(entries))
	return nil
}

func TestProxy(t *testing.T) {
	big := strings.Repeat("x", 300_000)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/chunked":
			for range 3 {
				io.WriteString(w, "part ")
				w.(http.Flusher).Flush()
			}
		case "/empty":
			w.WriteHeader(204)
		case "/cached":
			w.Header().Set("Content-Length", "99")
			w.WriteHeader(304)
		case "/big":
			io.WriteString(w, big)
		case "/close":
			w.Header().Set("Connection", "close")
			io.WriteString(w, "bye")
		default:
			fmt.Fprintf(w, "%s %s %s", r.Method, r.RequestURI, b)
		}
	})
	plain, secure := httptest.NewServer(h), httptest.NewTLSServer(h)
	defer plain.Close()
	defer secure.Close()
	for _, srv := range []*httptest.Server{plain, secure} {
		p, _, client := startTestProxy(t)
		do := func(method, path, body, want string) {
			t.Helper()
			req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("%s %s: %v", method, path, err)
			}
			got, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil || string(got) != want {
				t.Errorf("%s %s: %.80q %v", method, path, got, err)
			}
		}
		do("GET", "/a?b=1", "", "GET /a?b=1 ")
		do("POST", "/p", "k=v", "POST /p k=v")
		do("HEAD", "/a", "", "")
		do("GET", "/chunked", "", "part part part ")
		do("GET", "/empty", "", "")
		do("GET", "/cached", "", "")
		do("GET", "/big", "", big)
		do("GET", "/close", "", "bye")
		do("PUT", "/after-close", big, "PUT /after-close "+big)
		entries := collect(t, p, 9)
		e := entries[0]
		if e.Method != "GET" || e.Path != "/a?b=1" || e.Status != 200 || e.TLS != (srv == secure) || e.Origin() != srv.URL {
			t.Errorf("entry %+v", e)
		}
		if srv == secure && !strings.Contains(e.Note, "invalid server certificate") {
			t.Errorf("no certificate warning: %q", e.Note)
		}
		if got := httpmsg.Parse(entries[3].Resp).Decoded(); string(got) != "part part part " {
			t.Errorf("chunked body %q", got)
		}
	}
}

// Header order, case and duplicates must survive, except for proxy headers.
func TestProxyKeepsBytes(t *testing.T) {
	port, got := wiretest.Capture(t)
	p, addr, _ := startTestProxy(t)
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	host := "127.0.0.1:" + strconv.Itoa(port)
	rest := "host: " + host + "\r\nX-b: 2\r\nx-A:1\r\nX-b: 3\r\nContent-Length: 2\r\n\r\nhi"
	fmt.Fprintf(c, "POST http://%s/x?y HTTP/1.1\r\nProxy-Connection: keep-alive\r\n%s", host, rest)
	want := "POST /x?y HTTP/1.1\r\n" + rest
	if raw := string(<-got); raw != want {
		t.Errorf("server got %q", raw)
	}
	if e := collect(t, p, 1)[0]; string(e.Req) != want {
		t.Errorf("recorded %q", e.Req)
	}
}

func TestProxyStreamsAndUpgrades(t *testing.T) {
	release := make(chan bool)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ws" {
			c, rw, _ := w.(http.Hijacker).Hijack()
			defer c.Close()
			io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: echo\r\nConnection: Upgrade\r\n\r\n")
			line, _ := rw.ReadString('\n')
			io.WriteString(c, "echo "+line)
			return
		}
		io.WriteString(w, "data: 1\n\n")
		w.(http.Flusher).Flush()
		<-release
	}))
	defer srv.Close()
	p, addr, client := startTestProxy(t)
	resp, err := client.Get(srv.URL + "/sse")
	if err != nil {
		t.Fatal(err)
	}
	if line, _ := bufio.NewReader(resp.Body).ReadString('\n'); line != "data: 1\n" { // before the response ends
		t.Errorf("sse %q", line)
	}
	close(release)
	resp.Body.Close()

	c, _ := net.Dial("tcp", addr)
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintf(c, "GET %s/ws HTTP/1.1\r\nHost: x\r\nUpgrade: echo\r\nConnection: Upgrade\r\n\r\nping\n", srv.URL)
	all, _ := io.ReadAll(c)
	if !strings.HasSuffix(string(all), "\r\n\r\necho ping\n") {
		t.Errorf("upgrade %q", all)
	}
	collect(t, p, 2)
}

func TestProxyErrorsAndOwnPage(t *testing.T) {
	p, addr, client := startTestProxy(t)
	resp, err := client.Get("http://127.0.0.1:1/")
	if err != nil || resp.StatusCode != 502 {
		t.Fatalf("%v %v", resp, err)
	}
	if e := collect(t, p, 1)[0]; !strings.Contains(e.Note, "no response") {
		t.Errorf("note %q", e.Note)
	}
	for _, u := range []string{"http://http-history/ca.pem", "http://" + addr + "/ca.pem"} {
		c := client
		if strings.Contains(u, addr) {
			c = &http.Client{Transport: &http.Transport{}}
		}
		resp, err := c.Get(u)
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := io.ReadAll(resp.Body); !bytes.Equal(b, p.ca.pem) {
			t.Errorf("%s: %q", u, b)
		}
	}
}

func TestCAKeyIsPrivateAndReused(t *testing.T) {
	dir := t.TempDir()
	a, err := LoadAuthority(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := LoadAuthority(dir)
	if err != nil || !a.cert.Equal(b.cert) {
		t.Fatal("CA not reused", err)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "ca.key")); fi.Mode().Perm() != 0o600 {
		t.Error("key mode", fi.Mode())
	}
}
