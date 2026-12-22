// Package session stores the history in a file.
//
// A session file is gzip compressed JSON lines, readable with zcat and jq. While
// running, every save appends the new records as an extra gzip member, which is
// still a valid gzip file. On exit the file is rewritten as a single member.
// Later records replace earlier ones.
package session

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/0xMoonrise/http-history/internal/history"
)

const (
	formatName    = "http-history"
	formatVersion = 1
	AutosaveEvery = time.Minute
	SavedUndo     = 50 // undo steps kept in the file for each command
)

// Record is one line of the file, with a single field set.
type Record struct {
	Format  string      `json:"format,omitempty"`
	Version int         `json:"version,omitempty"`
	Entry   *savedEntry `json:"entry,omitempty"`
	Curl    *Curl       `json:"curl,omitempty"` // an edited command
	Command *Command    `json:"command,omitempty"`
	Forget  int         `json:"forget,omitempty"` // ID of a deleted command
	State   *State      `json:"state,omitempty"`
}

type savedEntry struct {
	ID     int       `json:"id"`
	Time   time.Time `json:"time"`
	Host   string    `json:"host"`
	Port   int       `json:"port"`
	TLS    bool      `json:"tls"`
	Note   string    `json:"note,omitempty"`
	Length int       `json:"length,omitempty"`
	Req    rawBytes  `json:"req"`
	Resp   rawBytes  `json:"resp,omitempty"`
}

// Curl is an edited curl command and its undo history.
type Curl struct {
	ID   int        `json:"id"`
	Text string     `json:"text"` // empty: back to the original
	Undo []Snapshot `json:"undo,omitempty"`
}

// Snapshot is a step in the undo history of an edited command.
type Snapshot struct {
	Text string `json:"text"`
	Row  int    `json:"row"`
	Col  int    `json:"col"`
}

// Command is a curl command that was copied, kept as a log.
type Command struct {
	ID      int       `json:"id"`
	EntryID int       `json:"entry"`
	Time    time.Time `json:"time"`
	Text    string    `json:"text"`
}

// State is the state of the UI.
type State struct {
	Filter     string        `json:"filter"`
	HideStatic bool          `json:"hideStatic"`
	Newest     bool          `json:"newest"`
	Follow     bool          `json:"follow"`
	Pretty     bool          `json:"pretty"`
	ShowCurl   bool          `json:"showCurl"`
	Selected   int           `json:"selected"`
	Focus      int           `json:"focus"`
	Offsets    [2]int        `json:"offsets"`
	Rules      history.Rules `json:"rules"`
}

// rawBytes is a JSON string when it is text, which compresses much better and
// stays readable, and {"b64": "..."} otherwise.
type rawBytes []byte

type b64 struct {
	Data []byte `json:"b64"`
}

func (b rawBytes) MarshalJSON() ([]byte, error) {
	if utf8.Valid(b) {
		return json.Marshal(string(b))
	}
	return json.Marshal(b64{b})
}

func (b *rawBytes) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '{' {
		var v b64
		err := json.Unmarshal(data, &v)
		*b = v.Data
		return err
	}
	var s string
	err := json.Unmarshal(data, &s)
	*b = rawBytes(s)
	return err
}

// EntryRecord wraps an entry for Put.
func EntryRecord(e *history.Entry) Record {
	return Record{Entry: &savedEntry{ID: e.ID, Time: e.Time, Host: e.Host, Port: e.Port, TLS: e.TLS,
		Note: e.Note, Length: e.Length, Req: e.Req, Resp: e.Resp}}
}

// Session is the content of a file.
type Session struct {
	Entries  []*history.Entry
	Index    map[int]int
	Curls    map[int]Curl
	Commands []Command
	State    *State
}

func newSession() *Session { return &Session{Index: map[int]int{}, Curls: map[int]Curl{}} }

// LastID returns the highest entry ID.
func (s *Session) LastID() int {
	id := 0
	for _, e := range s.Entries {
		id = max(id, e.ID)
	}
	return id
}

// apply adds one record. Later records replace earlier ones.
func (s *Session) apply(r Record) {
	switch {
	case r.Entry != nil:
		v := r.Entry
		e := (&history.Entry{ID: v.ID, Time: v.Time, Host: v.Host, Port: v.Port, TLS: v.TLS, Note: v.Note,
			Length: v.Length, Req: v.Req, Resp: v.Resp}).Finish()
		if i, ok := s.Index[e.ID]; ok {
			s.Entries[i] = e
			return
		}
		s.Index[e.ID] = len(s.Entries)
		s.Entries = append(s.Entries, e)
	case r.Curl != nil:
		if r.Curl.Text == "" {
			delete(s.Curls, r.Curl.ID)
		} else {
			s.Curls[r.Curl.ID] = *r.Curl
		}
	case r.Command != nil:
		s.Commands = append(s.Commands, *r.Command)
	case r.Forget != 0:
		for i, c := range s.Commands {
			if c.ID == r.Forget {
				s.Commands = append(s.Commands[:i], s.Commands[i+1:]...)
				break
			}
		}
	case r.State != nil:
		s.State = r.State
	}
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// readSession returns the session, the length of the undamaged part of the file
// and the records recovered after it (from a write cut short by a crash).
func readSession(r io.Reader) (s *Session, good int64, tail []Record, err error) {
	s = newSession()
	cr := &countingReader{r: r}
	br := bufio.NewReader(cr)
	first := true
	for {
		if _, err := br.Peek(1); err == io.EOF {
			return s, good, nil, nil
		}
		var recs []Record
		zr, err := gzip.NewReader(br)
		if err == nil {
			zr.Multistream(false)
			lines := bufio.NewReader(zr)
			for err == nil {
				var line []byte
				if line, err = lines.ReadBytes('\n'); err != nil {
					break
				}
				var rec Record
				if err = json.Unmarshal(line, &rec); err == nil {
					if first && rec.Format != formatName {
						return nil, 0, nil, errors.New("not an http-history file")
					}
					if first && rec.Version > formatVersion {
						return nil, 0, nil, fmt.Errorf("made by a newer http-history (format %d)", rec.Version)
					}
					first = false
					recs = append(recs, rec)
				}
			}
		}
		if first {
			return nil, 0, nil, errors.New("not an http-history file")
		}
		for _, rec := range recs {
			s.apply(rec)
		}
		if err != io.EOF {
			return s, good, recs, nil
		}
		good = cr.n - int64(br.Buffered())
	}
}

// Store appends records to a session file. put only queues them, flush writes.
type Store struct {
	Path    string
	f       *os.File
	Warning string     // damage found while opening
	writing sync.Mutex // held while using f

	mu      sync.Mutex
	pending []Record
}

// ExpandPath makes a path absolute, expanding a leading ~.
func ExpandPath(p string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		p = filepath.Join(home, p[1:])
	}
	return filepath.Abs(p)
}

// Open opens or creates a session file. The file holds cookies and
// credentials, so only its owner may read it.
func Open(path string) (*Store, *Session, error) {
	path, err := ExpandPath(path)
	if err != nil {
		return nil, nil, err
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real // the final rename must not replace the link itself
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, nil, err
	}
	fail := func(err error) (*Store, *Session, error) {
		f.Close()
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := lockFile(f); err != nil {
		return fail(errors.New("already open in another http-history"))
	}
	st := &Store{Path: path, f: f}
	s, good, tail, err := readSession(f)
	if err != nil {
		return fail(err)
	}
	info, err := f.Stat()
	if err != nil {
		return fail(err)
	}
	if good < info.Size() { // interrupted write: keep a copy, then drop the broken tail
		if err := copyFile(f, path+".damaged"); err != nil {
			return fail(err)
		}
		if err := f.Truncate(good); err != nil {
			return fail(err)
		}
		st.pending = tail
		st.Warning = "the file was damaged, recovered what was readable; the original is in " + path + ".damaged"
	}
	if _, err := f.Seek(good, io.SeekStart); err != nil {
		return fail(err)
	}
	if good == 0 {
		if err := writeMember(f, []Record{fileHeader()}); err != nil {
			return fail(err)
		}
	}
	return st, s, nil
}

func fileHeader() Record { return Record{Format: formatName, Version: formatVersion} }

func copyFile(src *os.File, name string) error {
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return err
	}
	dst, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	return errors.Join(err, dst.Close())
}

func writeMember(w io.Writer, recs []Record) error {
	bw := bufio.NewWriterSize(w, 1<<16)
	zw := gzip.NewWriter(bw)
	enc := json.NewEncoder(zw)
	enc.SetEscapeHTML(false)
	for _, r := range recs {
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	return errors.Join(zw.Close(), bw.Flush())
}

// Put queues records for the next Flush.
func (s *Store) Put(recs ...Record) {
	s.mu.Lock()
	s.pending = append(s.pending, recs...)
	s.mu.Unlock()
}

// Dirty reports whether there are queued records.
func (s *Store) Dirty() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pending) > 0
}

// Flush appends the queued records to the file.
func (s *Store) Flush() error {
	s.writing.Lock()
	defer s.writing.Unlock()
	s.mu.Lock()
	recs := s.pending
	s.pending = nil
	s.mu.Unlock()
	if len(recs) == 0 {
		return nil
	}
	pos, err := s.f.Seek(0, io.SeekCurrent)
	if err == nil {
		err = writeMember(s.f, recs)
	}
	if err != nil { // e.g. disk full: undo the partial write and retry later
		s.f.Truncate(pos)
		s.f.Seek(pos, io.SeekStart)
		s.mu.Lock()
		s.pending = append(recs, s.pending...)
		s.mu.Unlock()
	}
	return err
}

// Close replaces the file with a compact version holding exactly recs.
func (s *Store) Close(recs []Record) error {
	flushErr := s.Flush() // safe even if the rewrite below fails
	s.writing.Lock()
	defer s.writing.Unlock()
	tmp, err := os.CreateTemp(filepath.Dir(s.Path), ".http-history-*") // mode 0600
	if err != nil {
		s.f.Close()
		return errors.Join(flushErr, err)
	}
	err = writeMember(tmp, append([]Record{fileHeader()}, recs...))
	if err == nil {
		err = tmp.Sync()
	}
	err = errors.Join(err, tmp.Close())
	s.f.Close()
	if err == nil {
		err = os.Rename(tmp.Name(), s.Path)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return errors.Join(flushErr, err)
	}
	return nil
}
