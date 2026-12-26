// Package history defines the captured entries and the filters over them.
package history

import (
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/0xMoonrise/http-history/internal/httpmsg"
)

// Entry is one row of the history. Req and Resp are never modified after load,
// so they can be read from any goroutine.
type Entry struct {
	ID        int
	Time      time.Time
	Host      string
	Port      int
	TLS       bool
	Note      string // connection problem, shown above the response
	Req, Resp []byte
	Length    int // full response size, even if Resp was truncated

	Method, Path, Proto string
	Status              int
	MIME, Ext           string
	Params              bool

	asset bool // the browser asked for an image, a style sheet, a font or media

	Allowed  bool   // not hidden by the rules or as a static file
	Number   int    // position among the allowed entries, 0 for the others
	Match    bool   // result of the active filter
	bodyText []byte // lowercased decoded response, cached by the filter
}

// Finish fills the fields derived from the raw messages.
func (e *Entry) Finish() *Entry {
	req := httpmsg.Parse(e.Req)
	e.Method, e.Path, e.Proto = httpmsg.ParseRequestLine(req.Start)
	p, query, _ := strings.Cut(e.Path, "?")
	e.Params = query != "" || len(req.Body) > 0
	e.Ext = strings.ToLower(strings.TrimPrefix(path.Ext(p), "."))
	e.asset = wantsAsset(req)
	if len(e.Resp) > 0 {
		resp := httpmsg.Parse(e.Resp)
		e.Status = httpmsg.StatusCode(resp.Start)
		e.MIME = httpmsg.ShortMIME(resp.ContentType())
	}
	if e.Length == 0 {
		e.Length = len(e.Resp)
	}
	return e
}

// Pending reports whether e is still waiting for its response.
func (e *Entry) Pending() bool { return len(e.Resp) == 0 && e.Note == "" }

// wantsAsset reads what the browser says it needs the response for. Sec-Fetch-Dest
// is only sent over HTTPS, while Accept gives it away for all but media.
func wantsAsset(req httpmsg.Message) bool {
	switch req.Get("Sec-Fetch-Dest") {
	case "image", "style", "font", "audio", "video", "track":
		return true
	case "":
		accept := strings.ToLower(req.Get("Accept"))
		return strings.HasPrefix(accept, "image/") || strings.HasPrefix(accept, "text/css") || strings.Contains(accept, "font/")
	}
	return false
}

func (e *Entry) scheme() string {
	if e.TLS {
		return "https"
	}
	return "http"
}

// Authority is host[:port], omitting the scheme's default port.
func (e *Entry) Authority() string {
	h := e.Host
	if strings.Contains(h, ":") && !strings.HasPrefix(h, "[") {
		h = "[" + h + "]"
	}
	if e.Port == 0 || e.TLS && e.Port == 443 || !e.TLS && e.Port == 80 {
		return h
	}
	return h + ":" + strconv.Itoa(e.Port)
}

// Origin is scheme://host[:port].
func (e *Entry) Origin() string { return e.scheme() + "://" + e.Authority() }

// URL is the full URL of the request.
func (e *Entry) URL() string { return e.Origin() + e.Path }
