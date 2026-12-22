package curl

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/0xMoonrise/http-history/internal/history"
	"github.com/0xMoonrise/http-history/internal/httpmsg"
	"github.com/0xMoonrise/http-history/internal/wiretest"
)

func runCurl(t *testing.T, script string) (string, error) {
	f := filepath.Join(t.TempDir(), "x.sh")
	os.WriteFile(f, []byte(script+"\n"), 0o600)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "sh", f).CombinedOutput()
	return string(out), err
}

// Running the generated command must put the original request back on the wire.
func TestCurlRoundTrip(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}
	all := make([]byte, 256)
	for i := range all {
		all[i] = byte(i)
	}
	multipart := "--b1\r\nContent-Disposition: form-data; name=\"f\"; filename=\"100%'x.bin\"\r\n\r\n\\n" + string(all) + "\r\n--b1--\r\n"
	const h = "Host: HOST\r\nUser-Agent: ua's $(id) `id`\r\nAccept: */*\r\n"
	for name, tc := range map[string]struct{ line, headers, body string }{
		"get":           {"GET /a?q=1&x='y' HTTP/1.1", h, ""},
		"cookies":       {"GET / HTTP/1.1", h + "Cookie: a=1; b=\"$x\"; flag\r\nX-Empty: \r\nX-Dup: 1\r\nX-Dup: 2\r\n", ""},
		"no ua":         {"GET / HTTP/1.1", "Host: HOST\r\n", ""},
		"other host":    {"GET / HTTP/1.1", "Host: internal.example\r\nAccept: x\r\n", ""},
		"dot segments":  {"GET /a/../../etc/./passwd HTTP/1.1", h, ""},
		"globs":         {"GET /x?a[]=1&b={1,2} HTTP/1.1", h, ""},
		"odd target":    {"GET /x\"<script>#frag HTTP/1.1", h, ""},
		"options star":  {"OPTIONS * HTTP/1.1", h, ""},
		"form":          {"POST /login HTTP/1.1", h + "Content-Type: application/x-www-form-urlencoded\r\n", "u=a'b&p=%20$HOME"},
		"at body":       {"POST / HTTP/1.1", h + "Content-Type: text/plain\r\n", "@/etc/passwd"},
		"json newline":  {"PUT / HTTP/1.1", h + "Content-Type: application/json\r\n", "{\n\t\"a\": \"\\n%s\"\n}\n"},
		"no type":       {"POST / HTTP/1.1", h, "abc"},
		"get with body": {"GET / HTTP/1.1", h + "Content-Type: text/plain\r\n", "abc"},
		"multipart":     {"POST /up HTTP/1.1", h + "Content-Type: multipart/form-data; boundary=b1\r\n", multipart},
		"large":         {"POST / HTTP/1.1", h + "Content-Type: text/plain\r\n", strings.Repeat("0123456789", 20000)},
		"empty post":    {"POST / HTTP/1.1", h, ""},
		"custom method": {"PROPFIND /dav HTTP/1.1", h + "Depth: 1\r\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			port, got := wiretest.Capture(t)
			headers := strings.ReplaceAll(tc.headers, "HOST", "127.0.0.1:"+strconv.Itoa(port))
			raw := tc.line + "\r\n" + headers
			if tc.body != "" {
				raw += fmt.Sprintf("Content-Length: %d\r\n", len(tc.body))
			}
			raw += "\r\n" + tc.body
			e := (&history.Entry{Host: "127.0.0.1", Port: port, Req: []byte(raw)}).Finish()
			cmd := Command(e, "")
			resp, err := runCurl(t, cmd)
			if err != nil {
				t.Fatalf("%v\n%.2000s", err, cmd)
			}
			if !strings.HasSuffix(resp, "\r\n\r\nok") {
				t.Fatalf("response %q", resp)
			}
			want, have := httpmsg.Parse([]byte(raw)), httpmsg.Parse(<-got)
			if want.Start != have.Start {
				t.Errorf("request line %q, want %q", have.Start, want.Start)
			}
			if !bytes.Equal(want.Body, have.Body) {
				t.Errorf("body %.300q\nwant %.300q", have.Body, want.Body)
			}
			norm := func(m httpmsg.Message) string {
				var l []string
				for _, h := range m.Headers {
					switch strings.ToLower(h.Name) {
					case "accept-encoding", "expect", "content-length", "host":
						continue
					}
					l = append(l, h.Name+": "+strings.TrimSpace(h.Value))
				}
				return strings.Join(l, "\n") + "\nhost=" + m.Get("Host")
			}
			if norm(want) != norm(have) {
				t.Errorf("headers\n%s\nwant\n%s", norm(have), norm(want))
			}
		})
	}
}
