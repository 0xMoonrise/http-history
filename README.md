# http-history

An intercepting HTTP/HTTPS proxy with a terminal UI. It records the traffic,
lets you browse and filter it, turns any request into an editable curl command,
and saves everything to a single compressed file.

## Install

```sh
go mod tidy && go build ./cmd/http-history    # Go 1.26+
```

## Use

```sh
./http-history ~/path/to/Project1/ProjectName.gzip         # create or continue a session
./http-history ~/path/to/Project1/ProjectName.gzip -view   # browse only, no proxy
./http-history -l 127.0.0.1:9090 -curl-args "-k"           # other port, default curl flags
```

### Browser setup

1. Set `127.0.0.1:8080` as the proxy for HTTP and HTTPS.
2. Open <http://http-history/> through the proxy, download the CA certificate and
   trust it for websites.

Firefox does not proxy `localhost` unless `network.proxy.allow_hijacking_localhost`
is `true` in `about:config`.

The CA is created on first run in the user config directory (`~/.config/http-history`
on Linux). Whoever has `ca.key` can intercept that browser, so keep it private and
use a separate browser profile for testing.

## Keys

Press `?` for the full list.

| Key | Action |
|---|---|
| `/` | filter: `host:example status:4xx method:post -mime:script resp:"csrf"` |
| `l` | scope, blacklist, extensions and browser noise |
| `x` / `a` | blacklist the host of the selected request / add it to the scope |
| `tab` | list / request / response |
| `c` | show the request as curl |
| `e` | edit the curl command: `ctrl+s` copy and log, `ctrl+z` undo, `alt+z` redo, `ctrl+r` original, `esc` done |
| `y` | copy the curl command and log it |
| `C` | log of copied commands, `Y` copies it all as a script |
| `ctrl+x` | export the raw request to a `.req` file |
| `ctrl+o` | save now |

Commands are only copied, never executed. `●` in the list marks requests with an
edited or copied command.

## Scope and blacklist

`l` opens the rules that decide what the list shows. They are saved in the session.

- **Scope**: regexes, one per line, matched against the whole URL. If there are any,
  only matching requests are shown.
- **Blacklist**: same format, hides what matches.
- **Extensions**: `.php,.js,.jsx` to show only those, or to hide them. Each item can
  be a regex such as `php\d?`, and `none` stands for paths without extension.
- **Background traffic** of browsers and systems (captive portal checks, updates,
  telemetry, OCSP) is hidden by default. The list is in `internal/history/noise.go`.

Regexes ignore case and use Go syntax, which has no lookaheads. `#` starts a comment.
Hidden requests are still forwarded and recorded.

## Exporting requests

`ctrl+x` asks where to write the selected request, `tab` completes the path. A
directory gets a name such as `shop.example.com-POST-login.req`, and a name without
extension gets `.req`. The file has the exact bytes that were sent, which is what
other tools expect:

```sh
sqlmap -r login.req --force-ssl
ffuf -request login.req -request-proto https -w words.txt
```

The file does not say whether the request used HTTPS, hence those flags. The export
is always the original request, not the edited curl command.

## Session file

Gzip compressed JSON lines: `zcat ProjectName.gzip | jq .` works. It holds the traffic,
the edited curl commands, the command log and the state of the UI (filter,
selection, options). It is saved every minute, with
`ctrl+o` and on exit, so a crash loses at most the last minute. The file contains cookies and passwords; it is created with mode 0600.

## Limits

- HTTP/1.1 only: servers and browsers are told not to use HTTP/2. gRPC does not work.
- Only the handshake of WebSockets is recorded.
- Messages over 10 MB are forwarded in full but recorded truncated.
- Invalid server certificates are accepted, with a warning above the response.
- Requests cannot be paused or modified in transit.

## Layout

```
cmd/http-history     flags and start-up
internal/httpmsg     raw HTTP message parsing
internal/history     entries and filters
internal/proxy       intercepting proxy and CA
internal/session     session file
internal/curl        request to curl command
internal/tui         terminal interface
internal/wiretest    test helpers
```

Tests: `go test ./...`
