// Session cookie handling: reading and writing the goswitch_sid cookie and mapping
// a request to its session.

package webapp

import (
	"fmt"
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
	// c.Scheme() trusts the X-Forwarded-Proto header, which is only safe to rely on
	// behind a real reverse proxy (Config.TrustProxyHeaders) -- otherwise a direct
	// client could set that header itself and force Secure false on a real TLS
	// connection. Without a trusted proxy, fall back to checking whether TLS is
	// actually terminated in this process, which can't be spoofed by a header.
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

// withSession resolves the session for c, handling the outcomes every handler shares:
// a client without a valid cookie (see startVisit) and a client that must wait (the
// waiting room rendered). In either case handled is true and the caller should just
// `return err` immediately. Only when handled is false does the caller have a real sess
// to work with. The cookie is rewritten even for a waiting client, so its /wait stream
// can later claim the same ID. expired reports whether the ID's previous session was
// purged, worth telling the player since their board otherwise silently resets.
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
	id, err := session.NewID()
	if err != nil {
		slog.Error(fmt.Sprintf("session.NewID failed: %v", err), logging.FuncAttrKey, logging.Caller())
		return c.NoContent(http.StatusInternalServerError)
	}

	wx.setSessionCookie(c, id, wx.Config.SessionTTLSeconds)
	state := wx.baseState()
	state.Starting = true
	return wx.render(c, state)
}
