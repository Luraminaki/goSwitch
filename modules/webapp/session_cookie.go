// Session cookie handling: reading and writing the goswitch_sid cookie and mapping
// a request to its session.

package webapp

import (
	"log/slog"
	"math"
	"net/http"
	"time"

	"github.com/labstack/echo/v4"

	logging "goSwitch/modules/logging"
	session "goSwitch/modules/session"
)

// sessionCookieName names the cookie that carries a client's session ID.
const sessionCookieName = "goswitch_sid"

// readSessionCookie returns the session ID from the client's goswitch_sid cookie, if
// present and shaped like an ID NewID mints. Anything else is ignored, so arbitrary
// client-chosen strings never become session map keys.
func readSessionCookie(c echo.Context) (id string, ok bool) {
	cookie, err := c.Cookie(sessionCookieName)
	if err != nil || !session.ValidID(cookie.Value) {
		return "", false
	}
	return cookie.Value, true
}

// setSessionCookie (re)writes the session cookie for id, whose session has remaining
// left to live. The cookie outlives the session by cookieGrace, so the request after
// the session expires still carries the stale ID and Claim answers it with the
// expiry notice, instead of the client looking like one that never had a cookie.
func (wx *App) setSessionCookie(c echo.Context, id string, remaining time.Duration) {
	// c.Scheme() trusts X-Forwarded-Proto, which a direct client could forge, so it is
	// only used behind a trusted proxy; otherwise only TLS in this process counts.
	secure := c.Request().TLS != nil
	if wx.Config.TrustProxyHeaders {
		secure = c.Scheme() == "https"
	}

	c.SetCookie(&http.Cookie{ //nolint:gosec // Secure is set whenever the client connection is TLS; forcing it would break plain-http local play
		Name:     sessionCookieName,
		Value:    id,
		Path:     "/",
		MaxAge:   cookieMaxAge(remaining + wx.cookieGrace),
		Secure:   secure,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

// cookieMaxAge converts the cookie's lifetime into a MaxAge, rounded up and never below
// 1: a MaxAge of 0 would drop the Max-Age attribute altogether and turn the cookie into
// a browser-session cookie with no bound at all.
func cookieMaxAge(lifetime time.Duration) int {
	return max(1, int(math.Ceil(lifetime.Seconds())))
}

// withSession resolves the session for c and answers the two outcomes every handler
// shares: a client without a valid cookie (see startVisit) and a client that must
// wait (the waiting room). Then handled is true and the caller returns err as is;
// otherwise sess is the client's session. A waiting client's cookie is rewritten too,
// so its /wait stream later claims the same ID. expired reports that the ID's previous
// session was evicted, which the page tells the player. The cookie follows the session's
// remaining TTL plus the grace period of setSessionCookie.
func (wx *App) withSession(c echo.Context) (sess *session.Session, expired bool, handled bool, err error) {
	id, hasCookie := readSessionCookie(c)
	if !hasCookie {
		return nil, false, true, wx.startVisit(c)
	}

	sess, ok, expired := wx.Sessions.Claim(id)
	if !ok {
		wx.setSessionCookie(c, id, wx.sessionTTL)
		slog.Info("Client waiting for a session slot", logging.FuncAttrKey, logging.Caller())
		return nil, false, true, wx.render(c, wx.waitState())
	}

	// MaxAge tracks the session's real remaining TTL instead of rolling forward on
	// every request, so the cookie expires a fixed grace period after the session.
	wx.setSessionCookie(c, id, wx.Sessions.SessionMaxAge(sess))
	return sess, expired, false, nil
}

// startVisit answers a client without a valid session cookie: it mints an ID and sets
// the cookie, but claims no session slot. The page shell it renders fetches the board
// with a follow-up request that carries the cookie back; only that request claims a
// slot, which crawlers, health checks and other cookieless clients never send.
func (wx *App) startVisit(c echo.Context) error {
	id := session.NewID()
	wx.setSessionCookie(c, id, wx.sessionTTL)
	state := wx.baseState()
	state.Starting = true
	return wx.render(c, state)
}
