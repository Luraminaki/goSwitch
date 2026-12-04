# GOSWITCH

Couple of years ago (back in early 2022), a friend asked me to give him a hand for a `Kotlin` game he was trying to code: A 3x3 grid of 2 states switches that, when toggled, change the state of their neighbours in a + shaped area around the aforementioned toggled switches. (I later learned that the game is called [Lights out](https://en.wikipedia.org/wiki/Lights_Out_(game)))

Being a complete noob in `Kotlin`, I whipped up a [python draft](#python-draft) script in order to illustrate how I'd proceed...

Fast forward to 2024, after recieving some UIX advices from a former colleague and friend for a [side project](https://github.com/Luraminaki/pySET), he suggested me to give a try to `Go` and `HTMX`... And for some reason, this game from 2022 just popped in my brain... So... Here `Go`es nothing I guess... :D

_although some parts could have been a lot simpler, had I used some `JS`, I feel that it would have defeated the whole purpose of this project which was to stick to `Go` and `HTMX` as much as possible..._

<p align="center">
  <img src="screenshots/gameplay.png" alt="goSwitch gameplay: a 3x3 switch-toggle grid, mid-game" width="49%">
  <img src="screenshots/win.png" alt="goSwitch on a win: the flashing YOU WIN banner and a fully-cleared grid" width="49%">
</p>

## VERSION

The current version lives in [VERSION](VERSION) -- it's embedded into the binary at
build time and shown as a badge in the running app. See [CHANGELOG.md](CHANGELOG.md)
for the full version history.

## TABLE OF CONTENT

<!-- TOC -->

- [GOSWITCH](#goswitch)
  - [VERSION](#version)
  - [TABLE OF CONTENT](#table-of-content)
  - [TL;DR](#tldr)
  - [INSTALL AND RUN](#install-and-run)
  - [CONFIGURATION](#configuration)
  - [ROUTES](#routes)
  - [SESSIONS](#sessions)
  - [LOGGING](#logging)
  - [DEPLOYING ON RENDER](#deploying-on-render)
  - [TESTING](#testing)
  - [DEVELOPMENT](#development)
  - [PYTHON DRAFT](#python-draft)

<!-- /TOC -->

## TL;DR

"I don't want to install anything or read anything, just make it quick and easy please." I hear you say? Sure, just click [here](https://goswitch.onrender.com/) and have fun. 

## INSTALL AND RUN

For detailed, platform-specific setup (Windows, Debian/Ubuntu, Arch), see [INSTALL.md](INSTALL.md).

Quick start, once `Go` is installed:

```sh
go run .
```

Then open your favorite web browser to [start the game](http://localhost:10000).

To compile an executable instead:

```sh
go build
```

The page templates and assets under `webui/` are embedded in the executable, so it runs
from any directory. It reads `config.json` from its working directory and writes its log to
`LogFilePath` (`./logs/` by default, relative to the working directory) -- run it from the
repository root, or ship `config.json` alongside it.

## CONFIGURATION

Everything is driven by [config.json](config.json), read once at startup:

| Key                               | Meaning                                                                                   |
|-----------------------------------|-------------------------------------------------------------------------------------------|
| `Port`                            | TCP port the server listens on, as a JSON string (`"10000"`; `"0"` lets the OS pick one) |
| `Cheat`                           | Default: reveal the winning combination in a new session                                  |
| `Dim`                             | Default grid size (`N x N`) for a new session, in `[2, 5]` -- the same range the in-game grid-size field accepts |
| `ToggleSequence`                  | Default pattern selection, parallel to `AvailableToggleSequence`                          |
| `AvailableToggleSequence`         | The full set of selectable neighborhood patterns (`0`: self, `4`: plus-shaped, `8`: diagonals) |
| `MaxSessions`                     | Max number of concurrent per-client sessions                                              |
| `SessionTTLSeconds`               | Absolute max lifetime of a session, from creation                                         |
| `SessionIdleTimeoutSeconds`       | Max inactivity a session can accrue once `MaxSessions` is reached (see [SESSIONS](#sessions)) |
| `SessionWaitCheckIntervalSeconds` | How often a waiting client is re-checked for a freed-up slot (and pinged over SSE)        |
| `MaxWaitingConnections`           | Max number of clients waiting for a slot at once (open `/wait` streams); more get `503`   |
| `LogFilePath`                     | Path to the rotating log file (see [LOGGING](#logging))                                   |
| `LogMaxSizeMB`                    | Max size (MB) a log file reaches before it's rotated                                      |
| `LogMaxBackups`                   | Max number of rotated log files kept around                                               |
| `LogLevel`                        | Minimum level logged: `DEBUG`, `INFO`, `WARN` (or `WARNING`), or `ERROR`, case-insensitive. Ships as `INFO`: `DEBUG` logs session IDs |
| `RateLimitRequestsPerSecond`      | Sustained requests/second allowed per client IP                                           |
| `RateLimitBurst`                  | Max requests a single client IP can burst above the sustained rate                        |
| `TrustProxyHeaders`               | Whether to trust `X-Forwarded-For`/`X-Forwarded-Proto` (see below)                        |

The file is validated at startup, which stops with an error naming the offending key when:

- a key is unknown (e.g. misspelled) or the JSON is malformed;
- `Port` is not a number in `[0, 65535]`, or `Dim` is outside `[2, 5]`;
- `AvailableToggleSequence` is empty, holds a value other than `0`, `4`, `8`, or a duplicate;
- `ToggleSequence` doesn't have one entry per `AvailableToggleSequence` value, or enables none
  of them (every switch would be a no-op);
- the default `Dim` and patterns can't deal a puzzle: on a 2x2 board, `0`, `4` and `8` together
  flip all four squares on every switch;
- `MaxSessions`, `SessionTTLSeconds`, `SessionWaitCheckIntervalSeconds`,
  `MaxWaitingConnections`, `LogMaxSizeMB`, `LogMaxBackups` or `RateLimitBurst` is below 1;
- `SessionIdleTimeoutSeconds` is outside `[1, SessionTTLSeconds]`;
- `LogFilePath` is empty, `LogLevel` is unknown, or `RateLimitRequestsPerSecond` isn't > 0.

Three environment variables override the file per deployment, without editing it:

| Variable                       | Overrides           | Accepted values                                         |
|--------------------------------|---------------------|---------------------------------------------------------|
| `PORT`                         | `Port`              | the `Port` values above (hosting platforms such as Render set it) |
| `GOSWITCH_TRUST_PROXY_HEADERS` | `TrustProxyHeaders` | anything Go's `strconv.ParseBool` reads (`true`, `false`, `1`, `0`...) |
| `GOSWITCH_LOG_LEVEL`           | `LogLevel`          | the `LogLevel` values above                             |

An invalid value stops startup with an error naming the variable. An empty variable counts as
unset for `PORT` (the file's `Port` applies); for the other two it is an invalid value.

`TrustProxyHeaders` should stay `false` for a bare `go run .`/direct-exposed deployment (the
default) -- otherwise a direct client could spoof those headers to dodge the per-IP rate limit
or force the session cookie's `Secure` flag off over an actual TLS connection. Deployments that
really do sit behind a reverse proxy that sets those headers (e.g. Render's edge) should set it
to `true` via `GOSWITCH_TRUST_PROXY_HEADERS` rather than editing the committed `config.json`, so
the same file works correctly for both local dev and production.

## ROUTES

| Method | Path                  | What it does                                                                     |
|--------|-----------------------|----------------------------------------------------------------------------------|
| `GET`  | `/`                   | The game page (or the waiting room when every slot is taken)                     |
| `POST` | `/switch?row=R&col=C` | Switch the square at row `R`, column `C`                                         |
| `POST` | `/reset`              | Deal a new board; form fields `dim`, `neighborhood` (repeatable), `cheat` (`1` to enable) |
| `POST` | `/revert`             | Undo the last move in the history                                                |
| `GET`  | `/wait`               | Server-Sent Events stream for a waiting client: re-issues the session cookie, sends `retry: 1000`, then `: ping` comments, then one `ready` event carrying the game. It ends after half of `SessionTTLSeconds`, and the browser reconnects after about a second; `400` without a session cookie |
| `GET`  | `/healthz`            | `200 ok`, for uptime checks; touches no session and sets no cookie               |
| `GET`  | `/assets/*`, `/favicon.ico` | Stylesheets (`style.css`, `help.css`), vendored htmx and its SSE extension, icon: every non-template file of `webui/`, embedded in the binary. Each carries a content-hash `ETag` and `Cache-Control: no-cache`, so a browser revalidates and gets `304`; unknown paths get `404` |

Requests sent by htmx (`HX-Request: true`) get the game fragment rather than the whole page,
or `HX-Refresh: true` when they have to wait, so the browser reloads into the waiting room. An
htmx request without a session cookie gets a short note that the game needs cookies ("Session
Cookie Missing") instead of the board.

Every response carries `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`,
`Referrer-Policy: same-origin` and a same-origin-only `Content-Security-Policy`. `POST`s a
browser marks as cross-site (`Sec-Fetch-Site`, or an `Origin` that isn't the site's own) are
refused with `403`; bodies over 1 MB get `413`; a client IP over its rate limit gets `429` (the static assets and the favicon don't count towards it: a page load fetches them all at once).

## SESSIONS

Each client gets its own isolated grid, tracked via a cookie, capped at `MaxSessions` concurrent players.

A slot is only taken by a request that sends the cookie back. A first visit (or a cookie that
isn't one the server could have issued) gets a fresh cookie and a page shell whose htmx request
then fetches the board -- invisible in a browser, while crawlers, health checks and other clients
that never return the cookie never take a slot. The cookie's `Max-Age` is the session's
remaining lifetime plus a grace period of `SessionIdleTimeoutSeconds`: a session past
`SessionTTLSeconds` is replaced on the player's next request, which still carries the cookie and
so gets the expiry notice described below.

Purging other clients' sessions is lazy: nothing is evicted while there's a free slot. Only when a new client shows up and every slot is taken does the server look for something to reclaim, in order:

1. Any session past its `SessionTTLSeconds` (absolute lifetime).
2. Any session past its `SessionIdleTimeoutSeconds` (inactivity) -- this idle check only ever runs under this capacity pressure, never proactively.
3. If nothing is reclaimable, the new client waits.

A waiting client isn't polling: it opens a single [Server-Sent Events](https://developer.mozilla.org/en-US/docs/Web/API/Server-sent_events) connection (via the vendored [htmx-ext-sse](https://github.com/bigskysoftware/htmx-extensions/tree/main/src/sse) extension, no hand-written JS) and is pushed straight into a live game the moment a slot frees up.
Each stream re-issues the session cookie and ends after half of `SessionTTLSeconds`; the browser
reconnects about a second later, so a wait of any length keeps its cookie.

If a client comes back with a cookie for a session that's since been purged (past its `SessionTTLSeconds`, or evicted under capacity pressure while they were away), they're handed a fresh game along with a small on-screen notice explaining what happened, instead of a silently reset board.

## LOGGING

All server output goes through the standard `log/slog` package with a custom handler (in `logging.Setup`, `modules/logging`), formatted as:

```
[2006-01-02 15:04:05,000] [pid] [name] [LEVEL]: funcName -- message
```

i.e. the Python `logging` module's classic `"[%(asctime)s] [%(process)s] [%(name)s] [%(levelname)s]: %(funcName)s -- %(message)s"`. Lines are written to both stdout and a rotating file at `LogFilePath`, via [lumberjack](https://github.com/natefinch/lumberjack). Once a log file reaches `LogMaxSizeMB`, it's rotated; once more than `LogMaxBackups` rotated files have piled up, the oldest is deleted. The log directory is created automatically if it doesn't exist. Only lines at or above `LogLevel` are emitted. `funcName` is the fully-qualified Go function that logged (a closure shows as `….func1`), taken from the program counter `log/slog` records with each call; a call below `LogLevel` costs nothing.

## DEPLOYING ON RENDER

goSwitch runs on [Render](https://render.com/) as a native Go web service, no Docker needed:

1. New **Web Service** from this repository, runtime **Go**.
2. **Build command:** `go build -o goSwitch .` -- **Start command:** `./goSwitch`. The service
   starts from the repository root, so `config.json` is where the binary expects it.
3. **Environment:** `GOSWITCH_TRUST_PROXY_HEADERS=true` (Render's edge terminates TLS and sets
   `X-Forwarded-For`/`-Proto`); optionally `GOSWITCH_LOG_LEVEL`.
4. **Health check path:** `/healthz`.

goSwitch listens on the `PORT` Render sets for the service, overriding `config.json`'s `Port`;
no setting is needed. Logs go to stdout (Render's log view)
as well as `LogFilePath` on the instance's ephemeral disk.

## TESTING

```sh
go test ./...
```

Unit tests live next to each package (`config`, `grid`, `logging`, `session`, `template`), and
the root `main_test.go` checks that `VERSION` matches the newest release in `CHANGELOG.md`; the
HTTP tests in `modules/webapp` start the real server (same routes, middleware and embedded
templates) and drive it over
HTTP: gameplay, per-client session isolation, cookies, the capacity/waiting room and its SSE
stream, rate limiting, security headers and cross-origin refusal, plus regression tests for
previously fixed bugs. Session time and the `/wait` recheck interval are injected, so nothing
sleeps and the suite runs in well under a second. CI runs it under the race detector
(`go test -race ./...`, which needs cgo).

`modules/webapp` also has a benchmark of the work every game request ends with (page state plus
full page render):

```sh
go test ./modules/webapp -run '^$' -bench RenderGame
```

## DEVELOPMENT

The code is laid out as:

| Path                      | What it holds                                                                 |
|---------------------------|-------------------------------------------------------------------------------|
| `main.go`                 | Starts the app, serves until `SIGINT`/`SIGTERM`, shuts down gracefully          |
| `modules/config`          | Loads `config.json`, applies the environment overrides, validates every key    |
| `modules/logging`         | The `log/slog` line format and the rotating log file                           |
| `modules/grid`            | The puzzle board: dealing, switching, win check, supported patterns and sizes  |
| `modules/session`         | Per-client sessions: capacity, TTL and idle eviction, session IDs              |
| `modules/template`        | `html/template` behind Echo's renderer interface                               |
| `modules/webapp`          | Routes, middleware, request parsing, handlers, session cookie, `/wait` stream, static files |
| `modules/internal/fakeclock` | A manually advanced clock for the tests                                     |
| `webui`                   | Page templates and static assets, embedded into the binary (`webui.FS`)        |

CI ([.github/workflows/ci.yml](.github/workflows/ci.yml)) runs on every push/PR: a `gofmt` check,
`go mod verify`, `go build ./...`, `go vet ./...`, `go test -race ./...`,
[govulncheck](https://go.dev/doc/security/vuln/) v1.10.0 and
[golangci-lint](https://golangci-lint.run/) v2.12.2 (config: [.golangci.yml](.golangci.yml),
which also caps functions at cyclomatic complexity 10 and 50 lines and files at 500 lines).
[Dependabot](.github/dependabot.yml) keeps `go.mod` and the CI Actions themselves up to date
automatically (the vendored, self-hosted JS in `webui/assets/` isn't Go-module-tracked, so that
still needs an occasional manual check upstream).

The same checks locally, after installing the pinned tools once:

```sh
go install golang.org/x/vuln/cmd/govulncheck@v1.10.0
go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.12.2

gofmt -l .                # must print nothing
go mod verify
go build ./...
go vet ./...
go test -race ./...
govulncheck ./...
golangci-lint run
```

The server shuts down gracefully on `SIGINT`/`SIGTERM` (or Ctrl+C): open `/wait` streams end
at once, and other in-flight requests get up to 10 seconds to finish before the listener is
forced closed.

## PYTHON DRAFT

<details>
<summary>CODE</summary>

```py
#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
Created on Mon Jan 31 22:59:51 2022

@author: Luraminaki
"""

#===================================================================================================
import random

#pylint: disable=wrong-import-order, wrong-import-position

#pylint: enable=wrong-import-order, wrong-import-position
#===================================================================================================


__version__ = '0.1.0'


class Grid():
    def __init__(self, dim: int, neighborhood: list[int]):
        self._rows = dim
        self._cols = dim
        self._neighborhood = neighborhood

        self._grid: list[int] = []
        self._solution: list[int] = [] # Not necessarily the fastest

        self._rand = random.Random()

        self.init_game()
        while self.check_win():
            self.init_game()


    def init_game(self) -> None:
        grid_size = self._rows*self._cols
        start = self._rand.choice(range(1))

        self._grid = [start] * grid_size
        self._solution = self._rand.sample(list(range(grid_size)),
                                           k=self._rand.choice(range(grid_size)) + 1)
        self._solution.sort()

        for hit in self._solution:
            self.switch(hit)


    def coord_flat_to_cart(self, dim: int) -> tuple[int]:
        if dim >= len(self._grid):
            return -1, -1
        return (dim % self._cols, dim // self._rows)


    def check_oob(self, x: int, y: int) -> bool:
        if (0 <= x < self._cols) and (0 <= y < self._rows):
            return True
        return False


    def switch_v4(self, x: int, y: int) -> list[list[int]] | list:
        coords_to_switch = []

        if self.check_oob(x + 1, y):
            coords_to_switch.append([x+1, y])
        if self.check_oob(x, y+1):
            coords_to_switch.append([x, y+1])
        if self.check_oob(x - 1, y):
            coords_to_switch.append([x-1, y])
        if self.check_oob(x, y - 1):
            coords_to_switch.append([x, y-1])

        return coords_to_switch


    def switch_v8(self, x: int, y: int) -> list[list[int]] | list:
        coords_to_switch = []

        if self.check_oob(x + 1, y + 1):
            coords_to_switch.append([x+1, y+1])
        if self.check_oob(x - 1, y - 1):
            coords_to_switch.append([x-1, y-1])
        if self.check_oob(x + 1, y - 1):
            coords_to_switch.append([x+1, y-1])
        if self.check_oob(x - 1, y + 1):
            coords_to_switch.append([x-1, y+1])

        return coords_to_switch


    def switch(self, pos: int) -> None:
        x, y = self.coord_flat_to_cart(pos)

        if not self.check_oob(x, y):
            return None

        coords_to_switch = []

        for val in self._neighborhood:
            if val == 0:
                coords_to_switch = coords_to_switch + [[x, y]]

            elif val == 4:
                coords_to_switch = coords_to_switch + self.switch_v4(x, y)

            elif val == 8:
                coords_to_switch = coords_to_switch + self.switch_v8(x, y)

            else:
                continue

        for cx, cy in coords_to_switch:
            self._grid[cx + self._cols*cy] = int(not self._grid[cx + self._cols*cy])


    def get_possible_solution(self) -> list[int]:
        return self._solution.copy()


    def get_grid(self) -> list[int]:
        return self._grid.copy()


    def check_win(self) -> bool:
        if sum(self._grid) in [0, self._rows*self._cols]:
            return True
        return False


    def pretty_print_grid(self) -> None:
        print("Game Layout:")
        line = ""
        r = 0
        while r < self._rows:
            c = 0
            while c < self._cols:
                line = line + str(self._grid[c + self._cols*r]) + " "
                c = c + 1
            print(line)
            line = ""
            r = r + 1
        print("")


def main() -> None:
    dim = 3
    switch_game = Grid(dim, [0, 4])

    print(f"Possible solution: {switch_game.get_possible_solution()}")

    switch_game.pretty_print_grid()

    while not switch_game.check_win():
        print(f"Input Switch Position (0 ~ {(dim*dim)-1}):")
        try:
            pos = int(input())
        except Exception as err:
            print(f"Error when reading input value: {repr(err)}")
            continue

        print(f"Switching ({pos})\n")
        switch_game.switch(pos)
        switch_game.pretty_print_grid()
        print(f"Did I Win: {'Yes' if switch_game.check_win() else 'No'}")


if __name__ == "__main__":
    main()
```
</details>
