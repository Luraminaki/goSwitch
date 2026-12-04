// The /wait Server-Sent Events stream for clients waiting for a session slot.

package webapp

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/labstack/echo/v4"

	logging "goSwitch/modules/logging"
	session "goSwitch/modules/session"
)

// sseKeepAlive is an SSE comment line: clients ignore it, but it keeps idle-connection
// timeouts in proxies from closing a waiting stream.
const sseKeepAlive = ": ping\n\n"

// sseReconnectDelay is how long the browser waits before reopening a /wait stream that
// ended at its limit, sent as the stream's retry field: EventSource's own default is 3
// to 5 s, dead time for a player whose slot may already be free.
const sseReconnectDelay = time.Second

// Wait serves an SSE stream for a client that couldn't get a session slot. It rechecks
// every waitPollInterval, sending a comment ping each time so proxies and the client
// see a live stream, and once a slot frees up for this client's ID pushes a single
// "ready" event containing the rendered game fragment, then closes. The stream also
// closes after waitStreamLimit; the browser reconnects after sseReconnectDelay and gets a
// fresh cookie, which an event, sent after the headers, could not set.
func (wx *App) Wait(c echo.Context) error {
	id, ok := readSessionCookie(c)
	if !ok {
		return c.NoContent(http.StatusBadRequest)
	}

	if wx.waitingConns.Add(1) > int64(wx.Config.MaxWaitingConnections) {
		wx.waitingConns.Add(-1)
		slog.Warn("Wait -- rejected: too many concurrent waiting connections", logging.FuncAttrKey, logging.Caller())
		return c.NoContent(http.StatusServiceUnavailable)
	}
	defer wx.waitingConns.Add(-1)

	wx.setSessionCookie(c, id, wx.sessionTTL)
	resp := c.Response()
	resp.Header().Set(echo.HeaderContentType, "text/event-stream")
	resp.Header().Set(echo.HeaderCacheControl, "no-cache")
	resp.Header().Set(echo.HeaderConnection, "keep-alive")
	resp.WriteHeader(http.StatusOK)
	if _, err := fmt.Fprintf(resp, "retry: %d\n\n", sseReconnectDelay.Milliseconds()); err != nil {
		return nil // the client is gone; nothing more can be sent
	}
	// Without a flush the headers sit in the buffer until the first event, so the
	// client (and any proxy) sees no response at all while it waits.
	resp.Flush()

	ticker := time.NewTicker(wx.waitPollInterval)
	defer ticker.Stop()

	ctx := c.Request().Context()
	for waited := time.Duration(0); waited < wx.waitStreamLimit; waited += wx.waitPollInterval {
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
	return nil
}

// sendReady pushes sess's rendered game as the "ready" event. The stream's headers are
// already sent, so failures are only logged: an error returned to Echo would make it
// try to write an error response into the open stream.
func (wx *App) sendReady(c echo.Context, sess *session.Session) {
	state := wx.snapshot(sess, false, unchanged)
	resp := c.Response()

	err := renderPooled(c, "game", state, func(page []byte) error {
		if err := writeSSEEvent(resp, "ready", page); err != nil {
			slog.Warn(fmt.Sprintf("Wait -- failed writing SSE event (client likely disconnected): %v", err), logging.FuncAttrKey, logging.Caller())
			return nil // logged; only a render failure is left for the caller to report
		}
		resp.Flush()
		return nil
	})
	if err != nil {
		slog.Error(fmt.Sprintf("Wait -- rendering the ready event failed: %v", err), logging.FuncAttrKey, logging.Caller())
	}
}

// writeSSEEvent writes one Server-Sent Event named event, one data line per line of
// data.
func writeSSEEvent(w io.Writer, event string, data []byte) error {
	if _, err := fmt.Fprintf(w, "event: %s\n", event); err != nil {
		return err
	}
	for _, line := range bytes.Split(data, []byte("\n")) {
		if _, err := fmt.Fprintf(w, "data: %s\n", line); err != nil {
			return err
		}
	}
	_, err := fmt.Fprint(w, "\n")
	return err
}
