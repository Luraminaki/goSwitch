package webapp

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v4"

	config "goSwitch/modules/config"
	session "goSwitch/modules/session"
)

// sessionCookieOf returns the session cookie a response set, failing the test if none.
func sessionCookieOf(t *testing.T, res result) *http.Cookie {
	t.Helper()

	cookies := (&http.Response{Header: res.header}).Cookies()
	for _, c := range cookies {
		if c.Name == sessionCookieName {
			return c
		}
	}
	t.Fatalf("no %s cookie set, got cookies: %v", sessionCookieName, cookies)
	return nil
}

// TestSessionCookieAttributes is a regression test for the bug that once broke CI: a
// hard-coded Secure flag silently dropped the cookie over plain http. It reads the
// raw Set-Cookie header, bypassing the cookie jar, so a regression fails here directly.
func TestSessionCookieAttributes(t *testing.T) {
	app := newTestApp(t, nil)

	cookie := sessionCookieOf(t, app.get(t, http.DefaultClient, "/"))

	if !cookie.HttpOnly {
		t.Error("session cookie should be HttpOnly")
	}
	if cookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("session cookie SameSite = %v, want Lax", cookie.SameSite)
	}
	// Plain http with TrustProxyHeaders off: a Secure cookie would never come back.
	if cookie.Secure {
		t.Error("session cookie should not be Secure over a plain-http, untrusted-proxy connection")
	}
	if cookie.Value == "" {
		t.Error("session cookie value should not be empty")
	}
	if cookie.MaxAge != 2100 {
		t.Errorf("session cookie MaxAge = %d, want 2100 (the full TTL plus the idle-timeout grace)", cookie.MaxAge)
	}
}

// TestSessionCookieSecureOverTLS checks the cookie is Secure on a TLS connection.
func TestSessionCookieSecureOverTLS(t *testing.T) {
	app := newTestApp(t, nil)
	tlsSrv := httptest.NewTLSServer(app.wx.Server)
	t.Cleanup(tlsSrv.Close)

	res := mustDo(t, tlsSrv.Client(), newRequest(t, http.MethodGet, tlsSrv.URL+"/", nil))
	if !sessionCookieOf(t, res).Secure {
		t.Fatal("session cookie over a TLS connection should be Secure")
	}
}

// TestSessionCookieSecureViaForwardedProto checks X-Forwarded-Proto marks the cookie
// Secure behind a trusted proxy only: a direct client must not control the flag.
func TestSessionCookieSecureViaForwardedProto(t *testing.T) {
	for _, trusted := range []bool{true, false} {
		t.Run(fmt.Sprintf("trusted=%v", trusted), func(t *testing.T) {
			app := newTestApp(t, func(c *config.Config) { c.TrustProxyHeaders = trusted })

			req := newRequest(t, http.MethodGet, app.srv.URL+"/", nil)
			req.Header.Set(echo.HeaderXForwardedProto, "https")
			if got := sessionCookieOf(t, mustDo(t, http.DefaultClient, req)).Secure; got != trusted {
				t.Errorf("X-Forwarded-Proto: https: Secure = %v, want %v", got, trusted)
			}
		})
	}
}

// TestCapacityRendersWaitingRoom checks a client finding no free slot gets the waiting room.
func TestCapacityRendersWaitingRoom(t *testing.T) {
	app := newTestApp(t, oneSlot)
	clientA := newClient(t)
	clientB := newClient(t)

	mustContain(t, "client A", app.joinGame(t, clientA).body, "Sessions: 1/1")
	mustContain(t, "client B", app.joinGame(t, clientB).body, waitingMarker)
}

// TestHandlersRenderWaitingPageAtCapacity checks Reset, Switch and RevertMove -- not
// just Index -- fall back to the waiting page instead of dereferencing a nil
// session when the client has no slot.
func TestHandlersRenderWaitingPageAtCapacity(t *testing.T) {
	app := newTestApp(t, oneSlot)
	app.fillOnlySlot(t)

	clientB := newClient(t)
	app.joinGame(t, clientB) // gets a waiting-room cookie, no session

	for _, path := range []string{"/reset", "/switch?row=0&col=0", "/revert"} {
		t.Run(path, func(t *testing.T) {
			res := app.post(t, clientB, path, nil)
			if res.status != http.StatusOK {
				t.Fatalf("POST %s while waiting = %d, want 200", path, res.status)
			}
			mustContain(t, path, res.body, waitingMarker)
		})
	}
}

// TestSessionExpiryNotice checks a client whose session was purged while away is told
// so, while a first-time client never is.
func TestSessionExpiryNotice(t *testing.T) {
	app := newTestApp(t, oneSlot)
	clientA := newClient(t)
	clientB := newClient(t)

	mustNotContain(t, "first visit", app.joinGame(t, clientA).body, expiredMarker)

	app.clock.Advance(pastIdle) // A's session goes idle; B's arrival evicts it
	mustNotContain(t, "brand-new client", app.joinGame(t, clientB).body, expiredMarker)

	app.clock.Advance(pastIdle) // B goes idle too, so A can come back
	mustContain(t, "returning client A", app.joinGame(t, clientA).body, expiredMarker)
}

// TestCookieMaxAge checks the remaining lifetime is rounded up and never below 1.
func TestCookieMaxAge(t *testing.T) {
	for _, tc := range []struct {
		remaining time.Duration
		want      int
	}{
		{0, 1},
		{500 * time.Millisecond, 1},
		{1200 * time.Millisecond, 2},
		{testTTLSeconds * time.Second, 1800},
	} {
		if got := cookieMaxAge(tc.remaining); got != tc.want {
			t.Errorf("cookieMaxAge(%v) = %d, want %d", tc.remaining, got, tc.want)
		}
	}
}

// TestCookieMaxAgeRoundsUp checks a fraction of a second left still counts as a whole
// one: with 0.5 s of TTL left, the cookie lasts 1 s plus the grace period.
func TestCookieMaxAgeRoundsUp(t *testing.T) {
	app := newTestApp(t, nil)
	client := newClient(t)
	app.joinGame(t, client)

	app.clock.Advance(testTTLSeconds*time.Second - 500*time.Millisecond)

	if got := sessionCookieOf(t, app.joinGame(t, client)).MaxAge; got != 301 {
		t.Fatalf("session cookie MaxAge with 0.5 s of TTL left = %d, want 301", got)
	}
}

// TestCookieOutlivesExpiredSession is a regression test: the cookie's MaxAge was the
// session's remaining TTL, so a browser dropped it the moment the session expired and
// the next click got the "Session Cookie Missing" note instead of the expiry notice.
// The cookie now outlives the session by the idle timeout.
func TestCookieOutlivesExpiredSession(t *testing.T) {
	app := newTestApp(t, nil)
	cookie := sessionCookieOf(t, app.joinGame(t, newClient(t)))
	if cookie.MaxAge != 2100 {
		t.Fatalf("a fresh session's cookie MaxAge = %d, want 2100 (TTL 1800 + grace 300)", cookie.MaxAge)
	}

	app.clock.Advance(pastTTL)

	req := newRequest(t, http.MethodPost, app.srv.URL+"/switch?row=0&col=0", nil)
	req.Header.Set(headerHXRequest, "true")
	// The browser sends the cookie only while its MaxAge has not run out.
	if time.Duration(cookie.MaxAge)*time.Second > pastTTL {
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: cookie.Value}) //nolint:gosec // a request cookie: Secure/HttpOnly/SameSite only exist on responses
	}
	res := mustDo(t, http.DefaultClient, req)

	mustContain(t, "htmx POST after the TTL", res.body, expiredMarker)
	mustNotContain(t, "htmx POST after the TTL", res.body, cookieMissingMarker)
}

// TestHTMXWaitingClientGetsFullReload is a regression test: an htmx request landing in
// the waiting room used to swap the waiting page into <body> without the sse-connect
// attribute that lives on <body> itself, so the client never joined. It must be told
// to reload the whole page instead.
func TestHTMXWaitingClientGetsFullReload(t *testing.T) {
	app := newTestApp(t, oneSlot)
	app.fillOnlySlot(t)
	clientB := newClient(t)
	app.joinGame(t, clientB)

	res := app.htmx(t, clientB, http.MethodPost, "/switch?row=0&col=0")

	if got := res.header.Get(headerHXRefresh); got != "true" {
		t.Fatalf("%s = %q, want \"true\"", headerHXRefresh, got)
	}
	if res.body != "" {
		t.Fatalf("body = %q, want empty (the page reloads)", res.body)
	}
}

// TestCookielessVisitsClaimNoSession is a regression test: every request without a
// cookie used to create a session, so one client could fill MaxSessions in seconds and
// hold every slot for the idle timeout. A cookieless visit now only gets the page shell
// and a fresh, well-formed cookie.
func TestCookielessVisitsClaimNoSession(t *testing.T) {
	const visits = 2 * testMaxSessions // more than enough to have filled every slot before
	app := newTestApp(t, nil)

	for range visits {
		res := app.get(t, http.DefaultClient, "/")
		mustContain(t, "cookieless GET /", res.body, startingMarker)
		if id := sessionCookieOf(t, res).Value; !session.ValidID(id) {
			t.Fatalf("cookieless GET / set a malformed session id %q", id)
		}
	}

	if got := app.wx.Sessions.Count(); got != 0 {
		t.Fatalf("Sessions.Count() after %d cookieless visits = %d, want 0", visits, got)
	}
}

// TestMalformedCookieIsIgnored checks a cookie that is not a NewID-shaped value never
// becomes a session key: the client is treated as new and handed a valid cookie.
func TestMalformedCookieIsIgnored(t *testing.T) {
	app := newTestApp(t, nil)

	for _, value := range []string{
		"../../etc/passwd",
		"0123456789ABCDEF0123456789ABCDEF",  // uppercase hex
		"0123456789abcdef0123456789abcde",   // one digit short
		"0123456789abcdef0123456789abcdef0", // one digit long
		"0123456789abcdef0123456789abcdeg",  // non-hex digit
	} {
		for _, route := range []struct{ method, path string }{
			{http.MethodGet, "/"},
			{http.MethodPost, "/switch?row=0&col=0"},
		} {
			req := newRequest(t, route.method, app.srv.URL+route.path, nil)
			req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: value}) //nolint:gosec // a request cookie: Secure/HttpOnly/SameSite only exist on responses
			res := mustDo(t, http.DefaultClient, req)

			mustContain(t, route.path+" with cookie "+value, res.body, startingMarker)
			if id := sessionCookieOf(t, res).Value; id == value || !session.ValidID(id) {
				t.Fatalf("%s with cookie %q set session id %q, want a fresh valid one", route.path, value, id)
			}
		}
	}

	if got := app.wx.Sessions.Count(); got != 0 {
		t.Fatalf("Sessions.Count() = %d, want 0: malformed cookies must not create sessions", got)
	}
}

// TestHTMXRequestWithoutCookie checks an htmx request with no cookie gets a static
// note instead of the auto-loading shell, which would refetch forever in a browser
// that never returns the cookie.
func TestHTMXRequestWithoutCookie(t *testing.T) {
	app := newTestApp(t, nil)

	res := app.htmx(t, http.DefaultClient, http.MethodGet, "/")

	mustContain(t, "cookieless htmx GET /", res.body, cookieMissingMarker)
	mustNotContain(t, "cookieless htmx GET /", res.body, `hx-trigger="load"`)
}

// TestHealthzTouchesNoSession checks health checks neither claim a slot nor set a cookie.
func TestHealthzTouchesNoSession(t *testing.T) {
	app := newTestApp(t, nil)

	res := app.get(t, http.DefaultClient, "/healthz")

	if res.status != http.StatusOK || res.body != "ok" {
		t.Fatalf("GET /healthz = %d %q, want 200 \"ok\"", res.status, res.body)
	}
	if cookies := res.header.Values(echo.HeaderSetCookie); len(cookies) != 0 {
		t.Fatalf("GET /healthz set cookies %v, want none", cookies)
	}
	if got := app.wx.Sessions.Count(); got != 0 {
		t.Fatalf("Sessions.Count() after GET /healthz = %d, want 0", got)
	}
}
