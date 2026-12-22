package history

import (
	"testing"
)

func TestFilter(t *testing.T) {
	e := (&Entry{Host: "www.example.com", Port: 443, TLS: true,
		Req:  []byte("POST /api/login.php?x=1 HTTP/1.1\r\n\r\nuser=Bob"),
		Resp: []byte("HTTP/1.1 403 Forbidden\r\nContent-Type: application/json\r\n\r\n{\"e\":\"CSRF token\"}")}).Finish()
	for f, want := range map[string]bool{
		"": true, "login": true, "-login": false, "host:example status:4xx": true, "status:200,403": true,
		"status:5xx": false, "-status:4": false, "method:get,post": true, "mime:json ext:php params:yes": true,
		`resp:"csrf token"`: true, "req:bob": true, "req:alice": false, "host:": true,
	} {
		if got := ParseFilter(f).Matches(e); got != want {
			t.Errorf("%q: %v", f, got)
		}
	}
}
