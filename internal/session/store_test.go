package session

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/0xMoonrise/http-history/internal/history"
)

func testEntry(id int, path string) *history.Entry {
	return (&history.Entry{ID: id, Time: time.Now().Round(0), Host: "example.com", Port: 443, TLS: true,
		Req:  []byte("GET " + path + " HTTP/1.1\r\nHost: example.com\r\n\r\n"),
		Resp: []byte("HTTP/1.1 200 OK\r\nContent-Type: text/html\r\n\r\n<b>\u2028 \xff\x00</b>")}).Finish()
}

// A crash leaves a file with appended members, the last one possibly incomplete.
func TestSessionCrashRecovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.gz")
	st, _, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	st.Put(EntryRecord(testEntry(1, "/one")))
	st.Flush()
	good, _ := os.ReadFile(path)
	st.Put(EntryRecord(testEntry(2, "/two")))
	st.Flush()
	full, _ := os.ReadFile(path)
	st.f.Close() // the process dies
	for cut := len(good); cut <= len(full); cut++ {
		p := filepath.Join(t.TempDir(), "x")
		os.WriteFile(p, full[:cut], 0o600)
		st, s, err := Open(p)
		if err != nil {
			t.Fatalf("cut %d: %v", cut, err)
		}
		if len(s.Entries) < 1 || cut == len(full) && len(s.Entries) != 2 {
			t.Fatalf("cut %d: %d entries", cut, len(s.Entries))
		}
		n := len(s.Entries)
		st.Put(EntryRecord(testEntry(3, "/three")))
		st.Flush()
		st.f.Close()
		if s, err := loadSession(p); err != nil || len(s.Entries) != n+1 {
			t.Fatalf("cut %d: after append: %v", cut, err)
		}
	}
}

func TestSessionRefusesOtherFiles(t *testing.T) {
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write([]byte("{\"other\":1}\n"))
	w.Close()
	for _, data := range []string{"important notes", gz.String()} {
		p := filepath.Join(t.TempDir(), "f")
		os.WriteFile(p, []byte(data), 0o600)
		if _, _, err := Open(p); err == nil {
			t.Error("accepted a foreign file")
		}
		if b, _ := os.ReadFile(p); string(b) != data {
			t.Error("modified a foreign file")
		}
	}
}

func loadSession(path string) (*Session, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	s, _, _, err := readSession(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// Files of older versions have curl commands and did not follow by default.
func TestSessionFromOlderVersion(t *testing.T) {
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write([]byte(`{"format":"http-history","version":1}
{"entry":{"id":1,"host":"example.com","port":80,"req":"GET / HTTP/1.1\r\n\r\n"}}
{"curl":{"id":1,"text":"curl x","undo":[{"text":"curl","row":0,"col":0}]}}
{"command":{"id":1,"entry":1,"time":"2025-01-01T00:00:00Z","text":"curl x"}}
{"forget":1}
{"state":{"filter":"a","newest":true,"follow":false,"showCurl":true,"selected":1}}
`))
	w.Close()
	p := filepath.Join(t.TempDir(), "f")
	os.WriteFile(p, gz.Bytes(), 0o600)
	s, err := loadSession(p)
	if err != nil || len(s.Entries) != 1 || s.State == nil || s.State.Filter != "a" {
		t.Fatalf("%v %+v", err, s)
	}
	if s.State.OldestFirst || s.State.FollowOff {
		t.Error("the latest request is not first and followed")
	}
}
