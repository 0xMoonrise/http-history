// Package wiretest has test helpers that look at the bytes on the wire.
package wiretest

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

// Capture accepts one HTTP/1.1 request and returns its raw bytes.
func Capture(t *testing.T) (port int, got <-chan []byte) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	ch := make(chan []byte, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(5 * time.Second))
		var raw bytes.Buffer
		r := bufio.NewReader(io.TeeReader(c, &raw))
		req, err := http.ReadRequest(r)
		if err == nil {
			io.Copy(io.Discard, req.Body)
		}
		io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok")
		ch <- raw.Bytes()
	}()
	return l.Addr().(*net.TCPAddr).Port, ch
}
