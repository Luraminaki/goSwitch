package webapp

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v4"

	config "goSwitch/modules/config"
	session "goSwitch/modules/session"
)

// waitWatchdog bounds how long a test waits for a /wait stream to end before failing.
const waitWatchdog = 5 * time.Second

// TestCapacityAndSSEWait checks a waiting client's /wait stream delivers the game once a
// slot frees up.
func TestCapacityAndSSEWait(t *testing.T) {
	app := newTestApp(t, oneSlot)
	clientB := app.newWaitingClient(t)

	app.clock.Advance(pastIdle) // the slot holder goes idle, so B's next poll can claim it

	res := mustDo(t, clientB, newRequest(t, http.MethodGet, app.srv.URL+"/wait", nil))
	mustContain(t, "GET /wait", res.body, readyEvent)

	body := app.joinGame(t, clientB).body
	mustNotContain(t, "client B after the wait", body, waitingMarker)
	// B only ever waited, so it must not be told a previous session expired.
	mustNotContain(t, "client B after the wait", body, expiredMarker)
}

// TestWaitWithoutCookieIsBadRequest checks /wait refuses a client without a session cookie.
func TestWaitWithoutCookieIsBadRequest(t *testing.T) {
	app := newTestApp(t, nil)

	if res := app.get(t, newClient(t), "/wait"); res.status != http.StatusBadRequest {
		t.Fatalf("GET /wait without a cookie = %d, want 400", res.status)
	}
}

// waitStream is an open /wait response.
type waitStream struct {
	header http.Header
	body   *bufio.Reader
	// disconnect drops the connection, like a browser tab closing.
	disconnect context.CancelFunc
}

// openWait opens client's /wait stream and returns as soon as its headers arrive; the
// stream stays open until disconnect or the end of the test.
func (a *testApp) openWait(t *testing.T, client *http.Client) waitStream {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.srv.URL+"/wait", nil)
	if err != nil {
		t.Fatalf("failed to build the /wait request: %v", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("GET /wait failed: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		_ = resp.Body.Close()
	})

	return waitStream{header: resp.Header, body: bufio.NewReader(resp.Body), disconnect: cancel}
}

// newWaitingClient fills the only slot and returns a second client parked in the
// waiting room, ready to open /wait.
func (a *testApp) newWaitingClient(t *testing.T) *http.Client {
	t.Helper()

	a.fillOnlySlot(t)
	client := newClient(t)
	mustContain(t, "waiting client", a.joinGame(t, client).body, waitingMarker)
	return client
}

// TestWaitStreamsHeadersAndPings is a regression test: Wait used to send nothing --
// not even its headers -- until a slot freed up, so the client and any proxy saw a
// silent connection. Headers must arrive at once, then the retry field (a regression
// test too: without it the browser waited its default 3 to 5 s to reconnect after a
// stream's limit), and each recheck must send a ping.
func TestWaitStreamsHeadersAndPings(t *testing.T) {
	app := newTestApp(t, oneSlot)
	client := app.newWaitingClient(t)

	stream := app.openWait(t, client)

	if got := stream.header.Get(echo.HeaderContentType); got != "text/event-stream" {
		t.Fatalf("Content-Type = %q, want text/event-stream", got)
	}
	for _, want := range []string{"retry: 1000\n", "\n", ": ping\n"} {
		line, err := stream.body.ReadString('\n')
		if err != nil {
			t.Fatalf("reading the /wait stream failed: %v", err)
		}
		if line != want {
			t.Fatalf("stream line = %q, want %q", line, want)
		}
	}
}

// TestWaitReturnsOnClientDisconnect is a regression test for a goroutine/connection
// leak: Wait must return once its client goes away, releasing its waiting slot.
func TestWaitReturnsOnClientDisconnect(t *testing.T) {
	app := newTestApp(t, oneSlot)
	client := app.newWaitingClient(t)

	stream := app.openWait(t, client)
	if got := app.wx.waitingConns.Load(); got != 1 {
		t.Fatalf("waiting connections with one stream open = %d, want 1", got)
	}
	stream.disconnect()

	// Close waits for every in-flight handler, so it returns only once Wait has.
	closed := make(chan struct{})
	go func() {
		app.srv.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(waitWatchdog):
		t.Fatal("Wait did not return after its client disconnected")
	}

	if got := app.wx.waitingConns.Load(); got != 0 {
		t.Fatalf("waiting connections after the client left = %d, want 0", got)
	}
}

// TestWaitConnectionCapIsEnforced is a regression test for an unbounded-connections
// DoS vector: past MaxWaitingConnections, /wait must refuse new streams.
func TestWaitConnectionCapIsEnforced(t *testing.T) {
	const maxWaiting = 2 // parked streams allowed before /wait refuses more
	app := newTestApp(t, func(c *config.Config) {
		c.MaxSessions = 1
		c.MaxWaitingConnections = maxWaiting
	})
	app.fillOnlySlot(t)

	for range maxWaiting {
		client := newClient(t)
		app.joinGame(t, client)
		app.openWait(t, client)
	}

	clientC := newClient(t)
	app.joinGame(t, clientC)
	if res := app.get(t, clientC, "/wait"); res.status != http.StatusServiceUnavailable {
		t.Fatalf("a /wait stream beyond MaxWaitingConnections=2 = %d, want 503", res.status)
	}
}

// failingRenderer is an echo.Renderer whose every render fails.
type failingRenderer struct{}

// errRenderFailed is what failingRenderer returns.
var errRenderFailed = errors.New("render failed")

// Render always fails.
func (failingRenderer) Render(io.Writer, string, any, echo.Context) error {
	return errRenderFailed
}

// TestWaitRenderErrorIsSwallowed is a regression test: a render error after the SSE
// headers were sent used to be returned to Echo, whose error handler cannot answer on
// a stream that is already open. Wait must log it and return nil.
func TestWaitRenderErrorIsSwallowed(t *testing.T) {
	app := newTestApp(t, nil)
	app.wx.Server.Renderer = failingRenderer{}

	id := session.NewID()
	req := httptest.NewRequest(http.MethodGet, "/wait", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: id}) //nolint:gosec // a request cookie: Secure/HttpOnly/SameSite only exist on responses
	rec := httptest.NewRecorder()

	if err := app.wx.Wait(app.wx.Server.NewContext(req, rec)); err != nil {
		t.Fatalf("Wait() with a failing renderer = %v, want nil", err)
	}
	if strings.Contains(rec.Body.String(), readyEvent) {
		t.Fatalf("Wait() sent a ready event despite the render failure: %q", rec.Body.String())
	}
}

// TestWaitStreamReissuesTheCookie is a regression test: a waiting client's cookie was
// set once, by the waiting page, so a wait longer than the TTL lost it and the first
// click after joining found no cookie. Each /wait stream now re-issues it.
func TestWaitStreamReissuesTheCookie(t *testing.T) {
	app := newTestApp(t, oneSlot)
	client := app.newWaitingClient(t)

	stream := app.openWait(t, client)

	cookies := (&http.Response{Header: stream.header}).Cookies()
	if len(cookies) != 1 || cookies[0].Name != sessionCookieName {
		t.Fatalf("/wait Set-Cookie = %v, want one session cookie", cookies)
	}
	if cookies[0].MaxAge != 2100 {
		t.Fatalf("/wait cookie MaxAge = %d, want 2100 (the full TTL plus the grace)", cookies[0].MaxAge)
	}
}

// playedAfterJoining is how long a client plays after joining through /wait, so its
// cookie's MaxAge shows the new session's remaining TTL rather than the full one.
const playedAfterJoining = 100 * time.Second

// TestCookieAfterJoiningThroughWait checks the first page load after a /wait join
// re-issues the cookie for the new session: its remaining TTL plus the grace period.
func TestCookieAfterJoiningThroughWait(t *testing.T) {
	app := newTestApp(t, oneSlot)
	client := app.newWaitingClient(t)
	app.clock.Advance(pastIdle) // the slot holder goes idle, so /wait can claim its slot
	mustContain(t, "GET /wait", app.get(t, client, "/wait").body, readyEvent)

	app.clock.Advance(playedAfterJoining)

	if got := sessionCookieOf(t, app.get(t, client, "/")).MaxAge; got != 2000 {
		t.Fatalf("cookie MaxAge %v after joining = %d, want 2000 (1700 s of TTL left + 300 s grace)",
			playedAfterJoining, got)
	}
}

// waitStreamTicks is how many rechecks a test's /wait stream lasts before Wait ends it.
const waitStreamTicks = 3

// TestWaitStreamEndsAfterItsLimit is a regression test: a /wait stream lasted until a
// slot freed up, so its cookie could expire mid-wait. It must end after waitStreamLimit,
// letting the browser reconnect for a fresh cookie.
func TestWaitStreamEndsAfterItsLimit(t *testing.T) {
	app := newTestApp(t, oneSlot)
	app.wx.waitStreamLimit = waitStreamTicks * testWaitPollInterval
	client := app.newWaitingClient(t)

	stream := app.openWait(t, client)

	ended := make(chan string, 1) // buffered: the reader never blocks if the watchdog fired first
	go func() {
		rest, _ := io.ReadAll(stream.body)
		ended <- string(rest)
	}()
	select {
	case rest := <-ended:
		if got := strings.Count(rest, ": ping\n"); got != 3 {
			t.Fatalf("pings before the stream ended = %d, want 3", got)
		}
	case <-time.After(waitWatchdog):
		t.Fatal("the /wait stream did not end after its limit")
	}
}
