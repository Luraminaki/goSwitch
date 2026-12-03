// The /wait Server-Sent Events stream for clients waiting for a session slot.

package webapp

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	session "goSwitch/modules/session"
	utils "goSwitch/modules/utils"
)

// sseKeepAlive is an SSE comment line: clients ignore it, but it keeps idle-connection
// timeouts in proxies from closing a waiting stream.
const sseKeepAlive = ": ping\n\n"

// Wait serves an SSE stream for a client that couldn't get a session slot. It rechecks
// every waitPollInterval, sending a comment ping each time so proxies and the client
// see a live stream, and once a slot frees up for this client's ID pushes a single
// "ready" event containing the rendered game fragment, then closes.
func (wx *WebAppX) Wait(c echo.Context) error {
	id, ok := readSessionCookie(c)
	if !ok {
		return c.NoContent(http.StatusBadRequest)
	}

	if wx.waitingConns.Add(1) > int32(wx.Config.MaxWaitingConnections) { //nolint:gosec // MaxWaitingConnections is validated >= 1 at startup, never near int32's range
		wx.waitingConns.Add(-1)
		slog.Warn("Wait -- rejected: too many concurrent waiting connections", utils.FuncAttrKey, utils.Caller())
		return c.NoContent(http.StatusServiceUnavailable)
	}
	defer wx.waitingConns.Add(-1)

	resp := c.Response()
	resp.Header().Set(echo.HeaderContentType, "text/event-stream")
	resp.Header().Set(echo.HeaderCacheControl, "no-cache")
	resp.Header().Set(echo.HeaderConnection, "keep-alive")
	resp.WriteHeader(http.StatusOK)
	// Without a flush the headers sit in the buffer until the first event, so the
	// client (and any proxy) sees no response at all while it waits.
	resp.Flush()

	ticker := time.NewTicker(wx.waitPollInterval)
	defer ticker.Stop()

	ctx := c.Request().Context()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}

		sess, claimed, _ := wx.Sessions.Claim(id)
		if claimed {
			wx.sendReady(c, sess)
			return nil
		}
		if _, err := io.WriteString(resp, sseKeepAlive); err != nil {
			return nil // the client is gone; ctx.Done would follow
		}
		resp.Flush()
	}
}

// sendReady pushes sess's rendered game as the "ready" event. The stream's headers are
// already sent, so failures are only logged: an error returned to Echo would make it
// try to write an error response into the open stream.
func (wx *WebAppX) sendReady(c echo.Context, sess *session.Session) {
	sess.Lock()
	state := wx.gameState(sess, false)
	sess.Unlock()

	var buf bytes.Buffer
	if err := c.Echo().Renderer.Render(&buf, "game", state, c); err != nil {
		slog.Error(fmt.Sprintf("Wait -- rendering the ready event failed: %v", err), utils.FuncAttrKey, utils.Caller())
		return
	}

	resp := c.Response()
	if err := writeSSEEvent(resp, "ready", buf.String()); err != nil {
		slog.Warn(fmt.Sprintf("Wait -- failed writing SSE event (client likely disconnected): %v", err), utils.FuncAttrKey, utils.Caller())
		return
	}
	resp.Flush()
}

func writeSSEEvent(w io.Writer, event, data string) error {
	if _, err := fmt.Fprintf(w, "event: %s\n", event); err != nil {
		return err
	}
	for _, line := range strings.Split(data, "\n") {
		if _, err := fmt.Fprintf(w, "data: %s\n", line); err != nil {
			return err
		}
	}
	_, err := fmt.Fprint(w, "\n")
	return err
}
