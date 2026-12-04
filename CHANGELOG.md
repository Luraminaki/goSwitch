# Changelog

All notable changes to this project are documented here. Versioning loosely
follows [Semantic Versioning](https://semver.org/); the project is still
`-alpha`, so breaking changes can happen between minor versions.

The current version lives in [VERSION](VERSION) and is embedded into the
binary at build time -- it's also shown as a badge in the running app.

## 0.7.0-alpha

Security updates (24 reachable vulnerabilities), a second full review and its fixes:
unwinnable boards refused, game sessions only for clients that return the cookie, security
headers and cross-origin refusal, the web UI embedded in the binary, `PORT` and
`GOSWITCH_LOG_LEVEL` honoured, faster pages, and a test suite without sleeps. Existing
deployments: `config.json` must not carry unknown keys, and it now ships `LogLevel` `INFO`.

- **Rate limit:** static assets and the favicon no longer count towards a client's rate limit:
  a page load fetches them all at once, so a quick reload could exhaust the burst and get `429`.
- **Logging:** the function name in each line comes from the program counter `log/slog`
  records, instead of a `Caller()` lookup every call site ran even below `LogLevel`: a call
  below the level went from about 190 ns and 3 allocations to 3 ns and none, a logged line
  from about 930 ns to 660 ns.
- **Waiting room:** a wait longer than the session lifetime no longer loses the cookie (the
  first click after joining said "Session Cookie Missing"): each `/wait` stream re-issues the
  cookie and ends after half the lifetime, and the browser reconnects.
- **Waiting room:** `/wait` opens with an SSE `retry: 1000` field, so the browser reconnects
  one second after a stream ends at its limit instead of its default 3 to 5 seconds.
- **Sessions:** the session cookie now outlives its session by `SessionIdleTimeoutSeconds`.
  It used to expire together with the session, so a browser dropped it and the next click
  showed "Session Cookie Missing" instead of the notice that the previous session expired.
- **Security:** 24 known vulnerabilities reachable from goSwitch's code (`govulncheck`),
  fixed by updating the Go toolchain to go1.26.11 (`net/http`, `crypto/tls`, `crypto/x509`,
  `html/template`, `net/textproto`, `encoding/asn1`), Echo to v4.16.5 and `golang.org/x/net`
  to v0.63.0 (with `x/crypto`, `x/sys` and `x/text` as they require). `go.mod`'s `go` line now
  reads `1.26.0`: the updated modules declare that three-part form, which the bare `1.26`
  ranks below.
- **Errors:** a game field that isn't a number (`dim`, `neighborhood`, `cheat`, `row`, `col`)
  is reported by name, e.g. `'row' must be an integer, got "x"`, instead of as Go's
  `strconv.Atoi: parsing ...` message.
- **How to Play:** a help dialog that works without JavaScript.
- **Move History:** switching a square again now takes it off the list instead of adding it
  twice (the two switches cancel out).
- **CI:** `govulncheck` is pinned to v1.10.0 instead of `@latest`; tests run under the race
  detector; golangci-lint also enforces complexity, function and file size limits.
- **Unwinnable boards:** settings that can only deal unwinnable boards are refused -- a pattern
  selection with nothing enabled (in `config.json` or `/reset`), and all three patterns on a
  2x2 board, where every switch flips all four squares. Such a board used to be dealt with an
  empty "solution".
- **Sessions:** a visit without the session cookie no longer takes a slot: it gets the cookie
  and a page shell that fetches the board, so crawlers, health checks and cookieless clients
  can't fill the server. Cookies that aren't a server-issued ID are ignored.
- **Sessions:** a session past `SessionTTLSeconds` is replaced on its next request (with the
  expiry notice) instead of being kept until the server is full, and the session cookie
  always carries a `Max-Age` (it was dropped with under a second left).
- **Waiting room:** a player whose session lapsed while the server was full got stuck on the
  "All Tables Are Busy" page after their next click; the page now reloads into a working
  waiting room. `/wait` sends its headers at once and a keep-alive ping on every recheck,
  and open `/wait` streams close immediately on shutdown.
- **htmx:** moves, resets and undos now return just the game fragment instead of the whole page.
- **New route:** `GET /healthz` answers `200 ok` without creating a session, for uptime checks.
- **Security:** security headers on every response (`Content-Security-Policy`,
  `X-Content-Type-Options`, `X-Frame-Options`, `Referrer-Policy`); cross-site `POST`s are
  refused with `403`; the server has read-header and idle timeouts; unknown keys in
  `config.json` are rejected at startup.
- **Logging:** `config.json` ships `LogLevel` `INFO` (was `DEBUG`, which logged session IDs);
  the new `GOSWITCH_LOG_LEVEL` environment variable overrides it.
- **Performance:** dealing a board takes 8 to 23 times less time and 14 to 22 times less
  memory, and a switch no longer allocates.
- **How to Play:** clearer wording on how repeated switches leave the history and on the cheat,
  which needs a Reset and shows the solution as dealt.
- **Deployment:** the page templates and assets are embedded in the binary, so it runs from any
  directory; only `config.json` (and the `logs/` it writes) stay relative to the working
  directory. Static files send no `Last-Modified` (embedded files carry no date); see the
  `ETag` entry below.
- **Performance:** every embedded static file (any file under `webui/` but the page templates,
  no hand-kept list) is served with a content-hash `ETag` and `Cache-Control: no-cache`, so
  the browser revalidates its copy and gets `304 Not Modified`: a page reload downloads
  about 10.6 KB instead of 84.3 KB.
- **Deployment:** the `PORT` environment variable, when set, overrides `config.json`'s `Port`
  (validated like it); Render sets it, so nothing needs configuring there.
- **Startup errors:** a configuration that can't be loaded or validated is reported as
  `goSwitch: loading the config: ...` on stderr with exit code 1, after the code stopped exiting
  from inside library packages. Every config error names the field actually at fault: the
  environment variable (`PORT`, `GOSWITCH_LOG_LEVEL`) when it supplied the bad value, the
  `config.json` key otherwise. An empty `PORT` counts as unset instead of failing startup.
- **Performance:** a game page renders 26-30% faster with 67-77% less memory allocated (the
  board's per-square strings are precomputed and pages render into pooled buffers); about 25%
  more requests per second under load.
- **Code:** `modules/utils` is split into `modules/config` and `modules/logging`; request
  parsing works on typed values with Go errors; a session's game is only reachable under its
  lock; every package, type and function carries a doc comment, enforced for exported names
  by golangci-lint.

## 0.6.0-alpha

Full-codebase review (89 findings, triaged Critical -> High -> Medium -> Low/Info)
and a CI toolchain fix, in that order:

- **Security/concurrency (critical & high):** fixed a grid-solution-corruption bug;
  added row/col and neighborhood bounds validation; fixed a session-eviction race
  (now uses `TryLock`); fixed the session cookie's `MaxAge` not matching its actual
  TTL; added `TrustProxyHeaders` config + a real `IPExtractor` for rate limiting;
  demoted session-ID logging to `Debug`; capped concurrent `/wait` connections
  (unbounded-connection DoS); un-pinned `go.mod`'s exact patch version and added a
  `govulncheck` CI step.
- **Correctness & architecture (medium):** deduped `AvailableToggleSequence`; added a
  request body-size limit; `NewID` now returns an error instead of swallowing one;
  fixed a false "session expired" notice; unified `switchV4`/`switchV8`; made
  `SetPreviousMoves` copy defensively; routed `main.go`'s shutdown errors through
  `slog`; unlocked sessions before `Render` in `RevertMove`/`Switch` instead of
  across it; gated debug-only logging work behind a level check; replaced the
  `map[string]interface{}` template-data pattern with typed `pageState`/
  `pageResponse` structs; various accessibility fixes (checkbox/`aria-live`/
  `aria-label`) and CSS focus-visible/contrast fixes; fixed an unanchored
  `golangci-lint` `revive` exclude regex that silently suppressed an unrelated
  check.
- **Low/info cleanup:** `/revert` is now `POST`-only (was reachable via cross-site
  `GET` navigation); `Grid` now seeds `math/rand` from `crypto/rand` instead of the
  clock (avoids identical boards from concurrent session creation); CSS specificity,
  `prefers-reduced-motion`, mobile-width, and color-token fixes; bumped
  minor-behind `x/*` dependencies and added `go mod verify` to CI; narrowed an
  overly broad `.gitignore` pattern; `logging.go`'s `WithAttrs`/`WithGroup` now
  actually bind/qualify attributes instead of silently dropping them; fixed a
  `t.Cleanup` teardown ordering bug in the test suite; substantially expanded test
  coverage (real-template rendering, session-capacity/waiting-room branches, SSE
  client-disconnect, `SetupLogging`, `trimmedVersion`'s fallback, grid edge cases,
  defensive `CHANGELOG`/`VERSION` parsing).
- **CI:** fixed `govulncheck` failing on an unpatched `crypto/tls` stdlib
  (`GO-2026-5856`): `actions/setup-go@v6` pins `GOTOOLCHAIN=local` via its own
  `$GITHUB_ENV` write, silently overriding `go.mod`'s `toolchain go1.26.5` line and
  leaving CI on an older cataloged patch; now re-exported to `auto` right after
  `setup-go` so `go.mod` is the real source of truth again.

## 0.5.0-alpha

- Single source of truth for the version: the root `VERSION` file is now
  embedded into the binary and shown as a badge in the app itself, instead of
  being hand-tracked only in the README.
- Added this CHANGELOG, split out of the README's growing version list.
- Fixed the session cookie's `Secure` attribute being hardcoded `true`, which
  broke session-cookie round-tripping in CI: Go 1.25's `net/http/cookiejar`
  doesn't yet special-case loopback addresses as secure the way newer
  toolchains do. `Secure` is now set conditionally on the actual request
  scheme instead.
- Fixed CI breaking after `golangci-lint-action`'s `latest` silently resolved
  to golangci-lint v2 (a breaking config-schema change). Migrated
  `.golangci.yml` to the v2 schema and pinned the action/lint versions
  instead of tracking `latest`.
- Centered the win banner more robustly on narrow/mobile screens.

## 0.4.2-alpha

- Mobile fix (title clipping on narrow screens).
- Expanded linting (`revive`, `gocritic`, `prealloc`, `nestif`, `errorlint`,
  `wastedassign`, `contextcheck`).
- Idiomatic Go naming cleanups, package doc comments.
- Dependency/vulnerability audit (all clean).

## 0.4.1-alpha

- Structured `log/slog`-based logging (Python `logging`-style formatted
  lines, configurable level).
- Flashing retro "YOU WIN" banner.

## 0.4.0-alpha

- Graceful shutdown.
- Per-IP rate limiting.
- CI (build/vet/format/test/lint) + Dependabot.
- Session-expiry UX notice.
- Win/loading visual feedback.

## 0.3.0-alpha

- Rotating log files.
- Unit/integration test suite.
- Retro synthwave/arcade CSS reskin.

## 0.2.0-alpha

- Bug fixes, dependency upgrades.
- Per-client sessions (capacity limit, TTL, idle timeout) with an
  SSE-based waiting room.

## 0.1.0-alpha

- First release.
