// Page state and the game's HTTP handlers.

package webapp

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"sync"

	"github.com/labstack/echo/v4"

	grid "goSwitch/modules/grid"
	logging "goSwitch/modules/logging"
	session "goSwitch/modules/session"
)

// htmx request/response headers (https://htmx.org/reference/#headers).
const (
	headerHXRequest = "HX-Request"
	headerHXRefresh = "HX-Refresh"
)

// pageResponse statuses: whether the request that produced the page succeeded.
const (
	statusSuccess = "SUCCESS"
	statusError   = "ERROR"
)

// Client-facing error texts, shared with the tests that assert them.
const (
	// errNothingToRevert answers an undo with no move left to undo.
	errNothingToRevert = "Not allowed: Nothing to revert to"
	// paramsErrorPrefix opens every message about an invalid request field.
	paramsErrorPrefix = "Params error: "
)

// configView adapts a session's live game settings plus the app-wide list of
// available patterns into the shape the existing templates expect at .Config.
type configView struct {
	Dim                     int
	Cheat                   bool
	ToggleSequence          []bool
	AvailableToggleSequence []int
}

// pageResponse is the outcome of the request that produced a pageState -- whether it
// succeeded, and the validation error if not.
type pageResponse struct {
	Status string
	Error  string
}

// pageState is everything webui/*.html's templates read from the render data. A typed
// struct (rather than a map[string]interface{}) means a typo'd or renamed field fails
// at compile time instead of silently rendering as the zero value. Not every field is
// meaningful in every state -- e.g. Config/Board/Solution/Moves/Win are zero-valued
// while Waiting is true; the templates themselves gate on .Waiting/.Expired to know
// which fields apply.
type pageState struct {
	SessionCount int
	MaxSessions  int
	Version      string

	Config   configView
	Board    [][]squareView
	Solution []int
	Moves    []int
	Win      bool

	// Starting marks the page shell sent to a client without a session cookie; it
	// fetches the real board once the cookie is set (see startVisit).
	Starting bool
	Waiting  bool
	Expired  bool
	Response pageResponse
}

// okResponse is the response of a request that succeeded.
func okResponse() pageResponse {
	return pageResponse{Status: statusSuccess}
}

// paramsError is the response of a request with an invalid field, described by err.
func paramsError(err error) pageResponse {
	return pageResponse{Status: statusError, Error: paramsErrorPrefix + err.Error()}
}

// baseState holds the fields every rendered page needs regardless of whether a client
// has a live session or is waiting for one, so gameState and waitState can't drift on
// them independently.
func (wx *WebAppX) baseState() pageState {
	return pageState{
		SessionCount: wx.Sessions.Count(),
		MaxSessions:  wx.Config.MaxSessions,
		Version:      wx.Version,
	}
}

// gameState is the page for sess's current game, answering the request with resp. The
// caller holds sess's lock.
func (wx *WebAppX) gameState(sess *session.Session, expired bool, resp pageResponse) pageState {
	state := wx.baseState()
	state.Config = configView{
		Dim:                     sess.Dim,
		Cheat:                   sess.Cheat,
		ToggleSequence:          sess.ToggleSequence,
		AvailableToggleSequence: wx.Config.AvailableToggleSequence,
	}
	state.Board = boardView(sess.Game.GetGrid())
	state.Solution = sess.Game.GetPossibleSolution()
	state.Moves = sess.Game.GetPreviousMoves()
	state.Win = sess.Game.CheckWin()
	state.Response = resp
	state.Expired = expired

	return state
}

// snapshot runs apply under sess's lock and returns the resulting page, answering with
// apply's response. The lock is released before the caller renders, so a concurrent
// request for the same session never waits on template execution or the network.
func (wx *WebAppX) snapshot(sess *session.Session, expired bool, apply func() pageResponse) pageState {
	sess.Lock()
	defer sess.Unlock()

	return wx.gameState(sess, expired, apply())
}

func (wx *WebAppX) waitState() pageState {
	state := wx.baseState()
	state.Waiting = true

	return state
}

// Healthz reports the server is up without touching sessions.
func Healthz(c echo.Context) error {
	return c.String(http.StatusOK, "ok")
}

// render answers with state: the full page for a normal navigation, or the game
// fragment for an htmx request, which swaps it into <body>. A waiting client reached
// through htmx gets a full reload instead, since the waiting room's SSE hookup lives on
// <body> itself, which a swap never replaces; an htmx request without a session cookie
// gets a note that cookies are needed.
func (wx *WebAppX) render(c echo.Context, state pageState) error {
	resp := c.Response()
	// The same URL answers differently with and without HX-Request.
	resp.Header().Add(echo.HeaderVary, headerHXRequest)

	if c.Request().Header.Get(headerHXRequest) != "true" {
		return renderTemplate(c, "index", state)
	}
	switch {
	case state.Waiting:
		resp.Header().Set(headerHXRefresh, "true")
		return c.NoContent(http.StatusOK)
	case state.Starting:
		// Not the auto-loading shell: if this browser never returns the cookie, that
		// would refetch forever.
		return renderTemplate(c, "cookie-missing", state)
	default:
		return renderTemplate(c, "game", state)
	}
}

// pageBuffers recycles the buffers pages are rendered into. A page is about 10 KB,
// which a fresh buffer only reaches after several regrowths, on every request.
var pageBuffers = sync.Pool{New: func() any { return new(bytes.Buffer) }}

// renderTemplate renders the template name with state into a pooled buffer and sends
// it as a 200 HTML response: what c.Render does, without a new buffer per request.
func renderTemplate(c echo.Context, name string, state pageState) error {
	buf := pageBuffers.Get().(*bytes.Buffer) // New is the only source of pool values
	defer pageBuffers.Put(buf)

	buf.Reset()
	if err := c.Echo().Renderer.Render(buf, name, state, c); err != nil {
		return err
	}
	return c.HTMLBlob(http.StatusOK, buf.Bytes())
}

// InitHTMX serves the page for the client's session as it stands.
func (wx *WebAppX) InitHTMX(c echo.Context) error {
	sess, expired, handled, err := wx.withSession(c)
	if handled {
		return err
	}

	// Debug, not Info: the session ID is the only value gating access to that session's
	// game state, so it shouldn't land in logs at a level that's likely to be enabled
	// (and read/retained) in a production deployment.
	if debugEnabled() {
		slog.Debug(fmt.Sprintf("Serving session %s", sess.ID), logging.FuncAttrKey, logging.Caller())
	}

	return wx.render(c, wx.snapshot(sess, expired, okResponse))
}

// Reset deals the session a new board with the settings from the request's form.
func (wx *WebAppX) Reset(c echo.Context) error {
	sess, expired, handled, err := wx.withSession(c)
	if handled {
		return err
	}

	settings, err := readResetForm(c, wx.Config.AvailableToggleSequence)
	if err != nil {
		return wx.rejectParams(c, sess, expired, err)
	}

	return wx.render(c, wx.snapshot(sess, expired, func() pageResponse {
		sess.Dim = settings.dim
		sess.ToggleSequence = toggleSequence(settings.neighborhood, wx.Config.AvailableToggleSequence)
		sess.Cheat = settings.cheat
		sess.Game = grid.NewGrid(settings.dim, settings.neighborhood)
		if debugEnabled() {
			slog.Debug(fmt.Sprintf("Possible solution: %v\nGame Layout:\n%s", sess.Game.GetPossibleSolution(), sess.Game),
				logging.FuncAttrKey, logging.Caller())
		}
		return okResponse()
	}))
}

// RevertMove undoes the session's most recent move still in effect.
func (wx *WebAppX) RevertMove(c echo.Context) error {
	sess, expired, handled, err := wx.withSession(c)
	if handled {
		return err
	}

	return wx.render(c, wx.snapshot(sess, expired, func() pageResponse {
		pos, ok := sess.Game.PopLastMove()
		if !ok {
			slog.Info(errNothingToRevert, logging.FuncAttrKey, logging.Caller())
			return pageResponse{Status: statusError, Error: errNothingToRevert}
		}
		sess.Game.Switch(pos)
		debugMoves(sess.Game)
		return okResponse()
	}))
}

// Switch switches the square the request's query string names.
func (wx *WebAppX) Switch(c echo.Context) error {
	sess, expired, handled, err := wx.withSession(c)
	if handled {
		return err
	}

	row, col, err := readSwitchQuery(c)
	if err != nil {
		return wx.rejectParams(c, sess, expired, err)
	}

	return wx.render(c, wx.snapshot(sess, expired, func() pageResponse {
		// Bounds-checked here, not while parsing: they depend on the session's board.
		game := sess.Game
		if row < 0 || row >= game.Dim || col < 0 || col >= game.Dim {
			slog.Warn(errSwitchOutOfBounds.Error(), logging.FuncAttrKey, logging.Caller())
			return paramsError(errSwitchOutOfBounds)
		}
		pos := game.Dim*row + col
		game.Switch(pos)
		game.RecordMove(pos)
		debugMoves(game)
		return okResponse()
	}))
}

// rejectParams logs a request field error and answers with the unchanged game and the
// error.
func (wx *WebAppX) rejectParams(c echo.Context, sess *session.Session, expired bool, err error) error {
	slog.Warn(paramsErrorPrefix+err.Error(), logging.FuncAttrKey, logging.Caller())
	return wx.render(c, wx.snapshot(sess, expired, func() pageResponse { return paramsError(err) }))
}

// debugMoves logs game's move history and board when Debug logging is on. The caller
// holds the session's lock.
func debugMoves(game *grid.Grid) {
	if !debugEnabled() {
		return
	}
	slog.Debug(fmt.Sprintf("Move History: %v\nGame Layout:\n%s", game.GetPreviousMoves(), game), logging.FuncAttrKey, logging.Caller())
}
