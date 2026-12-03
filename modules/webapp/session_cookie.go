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

// setSessionCookie (re)writes the session cookie for id with the given MaxAge.
func (wx *WebAppX) setSessionCookie(c echo.Context, id string, maxAge int) {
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
		MaxAge:   maxAge,
		Secure:   secure,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

// cookieMaxAge converts a session's remaining lifetime into a cookie MaxAge, rounded up
// and never below 1: a MaxAge of 0 would drop the Max-Age attribute altogether and turn
// the cookie into a browser-session cookie that outlives the server-side session.
func cookieMaxAge(remaining time.Duration) int {
	return max(1, int(math.Ceil(remaining.Seconds())))
}

// withSession resolves the session for c and answers the two outcomes every handler
// shares: a client without a valid cookie (see startVisit) and a client that must
// wait (the waiting room). Then handled is true and the caller returns err as is;
// otherwise sess is the client's session. A waiting client's cookie is rewritten too,
// so its /wait stream later claims the same ID. expired reports that the ID's previous
// session was evicted, which the page tells the player.
func (wx *WebAppX) withSession(c echo.Context) (sess *session.Session, expired bool, handled bool, err error) {
	id, hasCookie := readSessionCookie(c)
	if !hasCookie {
		return nil, false, true, wx.startVisit(c)
	}

	sess, ok, expired := wx.Sessions.Claim(id)
	if !ok {
		wx.setSessionCookie(c, id, wx.Config.SessionTTLSeconds)
		slog.Info("Client waiting for a session slot", logging.FuncAttrKey, logging.Caller())
		return nil, false, true, wx.render(c, wx.waitState())
	}

	// MaxAge tracks the session's real remaining TTL instead of rolling forward on
	// every request, so the cookie never outlives the server-side session.
	wx.setSessionCookie(c, id, cookieMaxAge(wx.Sessions.SessionMaxAge(sess)))
	return sess, expired, false, nil
}

// startVisit answers a client without a valid session cookie: it mints an ID and sets
// the cookie, but claims no session slot. The page shell it renders fetches the board
// with a follow-up request that carries the cookie back; only that request claims a
// slot, which crawlers, health checks and other cookieless clients never send.
func (wx *WebAppX) startVisit(c echo.Context) error {
	id := session.NewID()
	wx.setSessionCookie(c, id, wx.Config.SessionTTLSeconds)
	state := wx.baseState()
	state.Starting = true
	return wx.render(c, state)
}
