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
	Dim                     int    // board size, the size field's value
	Cheat                   bool   // whether the cheat box is ticked
	ToggleSequence          []bool // per available pattern, whether its box is ticked
	AvailableToggleSequence []int  // the patterns offered as boxes
}

// pageResponse is the outcome of the request that produced a pageState -- whether it
// succeeded, and the validation error if not.
type pageResponse struct {
	Status string // statusSuccess or statusError
	Error  string // the error shown to the player, empty on success
}

// pageState is everything webui/*.html's templates read. Not every field applies in
// every state: the game fields stay zero while Waiting or Starting, and the templates
// gate on those flags.
type pageState struct {
	SessionCount int    // live sessions, for the header badge
	MaxSessions  int    // session capacity, for the header badge
	Version      string // release number, for the header badge

	Config   configView     // the configuration form's values
	Board    [][]squareView // the board's rows
	Solution []int          // the dealt solution, shown when cheating
	Moves    []int          // the moves in effect, oldest first
	Win      bool           // whether the board is won

	// Starting marks the page shell sent to a client without a session cookie; it
	// fetches the real board once the cookie is set (see startVisit).
	Starting bool
	Waiting  bool         // the client waits for a session slot
	Expired  bool         // the client's previous session was evicted
	Response pageResponse // the outcome of the request
}

// okResponse is the response of a request that succeeded.
func okResponse() pageResponse {
	return pageResponse{Status: statusSuccess}
}

// paramsError is the response of a request with an invalid field, described by err.
func paramsError(err error) pageResponse {
	return pageResponse{Status: statusError, Error: paramsErrorPrefix + err.Error()}
}

// baseState is the part of every page that does not depend on a session: the
// session count and the version.
func (wx *App) baseState() pageState {
	return pageState{
		SessionCount: wx.Sessions.Count(),
		MaxSessions:  wx.Config.MaxSessions,
		Version:      wx.Version,
	}
}

// gameState is the page for game, answering the request with resp. The caller holds
// the game's session lock (see session.Session.With).
func (wx *App) gameState(game *session.Game, expired bool, resp pageResponse) pageState {
	state := wx.baseState()
	state.Config = configView{
		Dim:                     game.Dim,
		Cheat:                   game.Cheat,
		ToggleSequence:          game.ToggleSequence,
		AvailableToggleSequence: wx.Config.AvailableToggleSequence,
	}
	state.Board = boardView(game.Grid.Board())
	state.Solution = game.Grid.Solution()
	state.Moves = game.Grid.Moves()
	state.Win = game.Grid.CheckWin()
	state.Response = resp
	state.Expired = expired

	return state
}

// snapshot runs apply on sess's game under the session lock and returns the resulting
// page, answering with apply's response. The lock is released before the caller
// renders, so a concurrent request for the same session never waits on template
// execution or the network.
func (wx *App) snapshot(sess *session.Session, expired bool, apply func(*session.Game) pageResponse) pageState {
	var state pageState
	sess.With(func(game *session.Game) {
		state = wx.gameState(game, expired, apply(game))
	})
	return state
}

// unchanged is the apply of a request that only shows the game: it succeeds without
// touching it.
func unchanged(*session.Game) pageResponse {
	return okResponse()
}

// waitState is the waiting room page.
func (wx *App) waitState() pageState {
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
func (wx *App) render(c echo.Context, state pageState) error {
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

// renderTemplate renders the template name with state and sends it as a 200 HTML
// response: what c.Render does, without a new buffer per request.
func renderTemplate(c echo.Context, name string, state pageState) error {
	return renderPooled(c, name, state, func(page []byte) error {
		return c.HTMLBlob(http.StatusOK, page)
	})
}

// renderPooled renders the template name with state into a pooled buffer and hands the
// bytes to send, which must not keep them past its return. It returns the render's
// error, or else send's.
func renderPooled(c echo.Context, name string, state pageState, send func(page []byte) error) error {
	buf := pageBuffers.Get().(*bytes.Buffer) // New is the only source of pool values
	defer pageBuffers.Put(buf)

	buf.Reset()
	if err := c.Echo().Renderer.Render(buf, name, state, c); err != nil {
		return err
	}
	return send(buf.Bytes())
}

// Index serves the page for the client's session as it stands.
func (wx *App) Index(c echo.Context) error {
	sess, expired, handled, err := wx.withSession(c)
	if handled {
		return err
	}

	// Debug only: the session ID is the key to the session, so it stays out of logs at
	// production levels.
	if debugEnabled() {
		slog.Debug(fmt.Sprintf("Serving session %s", sess.ID), logging.FuncAttrKey, logging.Caller())
	}

	return wx.render(c, wx.snapshot(sess, expired, unchanged))
}

// Reset deals the session a new board with the settings from the request's form.
func (wx *App) Reset(c echo.Context) error {
	sess, expired, handled, err := wx.withSession(c)
	if handled {
		return err
	}

	settings, err := readResetForm(c, wx.Config.AvailableToggleSequence)
	if err != nil {
		return wx.rejectParams(c, sess, expired, err)
	}

	return wx.render(c, wx.snapshot(sess, expired, func(game *session.Game) pageResponse {
		game.Dim = settings.dim
		game.ToggleSequence = toggleSequence(settings.neighborhood, wx.Config.AvailableToggleSequence)
		game.Cheat = settings.cheat
		game.Grid = grid.NewGrid(settings.dim, settings.neighborhood)
		if debugEnabled() {
			slog.Debug(fmt.Sprintf("Possible solution: %v\nGame Layout:\n%s", game.Grid.Solution(), game.Grid),
				logging.FuncAttrKey, logging.Caller())
		}
		return okResponse()
	}))
}

// RevertMove undoes the session's most recent move still in effect.
func (wx *App) RevertMove(c echo.Context) error {
	sess, expired, handled, err := wx.withSession(c)
	if handled {
		return err
	}

	return wx.render(c, wx.snapshot(sess, expired, func(game *session.Game) pageResponse {
		pos, ok := game.Grid.PopLastMove()
		if !ok {
			slog.Info(errNothingToRevert, logging.FuncAttrKey, logging.Caller())
			return pageResponse{Status: statusError, Error: errNothingToRevert}
		}
		game.Grid.Switch(pos)
		debugMoves(game.Grid)
		return okResponse()
	}))
}

// Switch switches the square the request's query string names.
func (wx *App) Switch(c echo.Context) error {
	sess, expired, handled, err := wx.withSession(c)
	if handled {
		return err
	}

	row, col, err := readSwitchQuery(c)
	if err != nil {
		return wx.rejectParams(c, sess, expired, err)
	}

	return wx.render(c, wx.snapshot(sess, expired, func(game *session.Game) pageResponse {
		// Bounds-checked here, not while parsing: they depend on the session's board.
		board := game.Grid
		if row < 0 || row >= board.Dim || col < 0 || col >= board.Dim {
			slog.Warn(errSwitchOutOfBounds.Error(), logging.FuncAttrKey, logging.Caller())
			return paramsError(errSwitchOutOfBounds)
		}
		pos := board.Dim*row + col
		board.Switch(pos)
		board.RecordMove(pos)
		debugMoves(board)
		return okResponse()
	}))
}

// rejectParams logs a request field error and answers with the unchanged game and the
// error.
func (wx *App) rejectParams(c echo.Context, sess *session.Session, expired bool, err error) error {
	slog.Warn(paramsErrorPrefix+err.Error(), logging.FuncAttrKey, logging.Caller())
	return wx.render(c, wx.snapshot(sess, expired, func(*session.Game) pageResponse { return paramsError(err) }))
}

// debugMoves logs board's move history and squares when Debug logging is on. The
// caller holds the session's lock.
func debugMoves(board *grid.Grid) {
	if !debugEnabled() {
		return
	}
	slog.Debug(fmt.Sprintf("Move History: %v\nGame Layout:\n%s", board.Moves(), board), logging.FuncAttrKey, logging.Caller())
}
