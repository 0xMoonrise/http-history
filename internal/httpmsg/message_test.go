package httpmsg

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"testing"
)

func TestDecoded(t *testing.T) {
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write([]byte("hello"))
	w.Close()
	head := "HTTP/1.1 200 OK\r\nContent-Encoding: gzip\r\nTransfer-Encoding: chunked\r\n\r\n"
	chunked := fmt.Sprintf("%x\r\n%s\r\n0\r\n\r\n", gz.Len(), gz.String())
	for name, body := range map[string]string{"chunked": chunked, "not chunked": gz.String(), "already plain": "hello"} {
		if got := Parse([]byte(head + body)).Decoded(); string(got) != "hello" {
			t.Errorf("%s: %q", name, got)
		}
	}
}
