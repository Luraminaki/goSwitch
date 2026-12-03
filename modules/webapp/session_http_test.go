package webapp

import (
	"net/http"
	"testing"
	"time"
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

	cookie := sessionCookieOf(t, app.joinGame(t, http.DefaultClient))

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
	if cookie.MaxAge != testTTLSeconds {
		t.Errorf("session cookie MaxAge = %d, want %d (a fresh session's full TTL)", cookie.MaxAge, testTTLSeconds)
	}
}

func TestCapacityRendersWaitingRoom(t *testing.T) {
	app := newTestApp(t, oneSlot)
	clientA := newClient(t)
	clientB := newClient(t)

	mustContain(t, "client A", app.joinGame(t, clientA).body, "Sessions: 1/1")
	mustContain(t, "client B", app.joinGame(t, clientB).body, waitingMarker)
}

// TestHandlersRenderWaitingPageAtCapacity checks Reset, Switch and RevertMove -- not
// just InitHTMX -- fall back to the waiting page instead of dereferencing a nil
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

// TestCookieMaxAgeNeverZero is a regression test: with under a second of TTL left the
// cookie used to get MaxAge 0, which drops Max-Age and makes a browser-session cookie.
func TestCookieMaxAgeNeverZero(t *testing.T) {
	app := newTestApp(t, nil)
	client := newClient(t)
	app.joinGame(t, client)

	app.clock.Advance(testTTLSeconds*time.Second - 500*time.Millisecond)

	if got := sessionCookieOf(t, app.joinGame(t, client)).MaxAge; got != 1 {
		t.Fatalf("session cookie MaxAge with 0.5 s of TTL left = %d, want 1", got)
	}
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

	res := app.htmxPost(t, clientB, "/switch?row=0&col=0", nil)

	if got := res.header.Get(headerHXRefresh); got != "true" {
		t.Fatalf("%s = %q, want \"true\"", headerHXRefresh, got)
	}
	if res.body != "" {
		t.Fatalf("body = %q, want empty (the page reloads)", res.body)
	}
}
