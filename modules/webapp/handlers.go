// Page state and the game's HTTP handlers.

package webapp

import (
	"fmt"
	"log/slog"
	"net/http"

	"github.com/labstack/echo/v4"

	grid "goSwitch/modules/grid"
	session "goSwitch/modules/session"
	utils "goSwitch/modules/utils"
)

// htmx request/response headers (https://htmx.org/reference/#headers).
const (
	headerHXRequest = "HX-Request"
	headerHXRefresh = "HX-Refresh"
)

// Client-facing error messages, shared with the tests that assert them.
const (
	errNothingToRevert   = "Not allowed: Nothing to revert to"
	errSwitchOutOfBounds = "Params error: row/col out of bounds for the current board"
	// errDegenerateBoard is formatted with the pattern list and the board size twice.
	errDegenerateBoard = "Params error: pattern %v on a %dx%d board flips every square at once, so no puzzle can be dealt; pick another size or pattern"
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
	Board    [][]int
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

// responseFromMap converts a utils.Parse*-style {"Status":..., "Error":...} map (the
// shape those functions' existing signatures require) into a typed pageResponse. The
// type assertions default to the zero value on a mismatch rather than panicking, but in
// practice every Parse* call site only ever stores plain strings in these two keys.
func responseFromMap(resp map[string]interface{}) pageResponse {
	status, _ := resp["Status"].(string)
	errMsg, _ := resp["Error"].(string)
	return pageResponse{Status: status, Error: errMsg}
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

func (wx *WebAppX) gameState(sess *session.Session, expired bool) pageState {
	state := wx.baseState()
	state.Config = configView{
		Dim:                     sess.Dim,
		Cheat:                   sess.Cheat,
		ToggleSequence:          sess.ToggleSequence,
		AvailableToggleSequence: wx.Config.AvailableToggleSequence,
	}
	state.Board = sess.Game.GetGrid()
	state.Solution = sess.Game.GetPossibleSolution()
	state.Moves = sess.Game.GetPreviousMoves()
	state.Win = sess.Game.CheckWin()
	state.Response = pageResponse{Status: "SUCCESS", Error: ""}
	state.Waiting = false
	state.Expired = expired

	return state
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
		return c.Render(http.StatusOK, "index", state)
	}
	switch {
	case state.Waiting:
		resp.Header().Set(headerHXRefresh, "true")
		return c.NoContent(http.StatusOK)
	case state.Starting:
		// Not the auto-loading shell: if this browser never returns the cookie, that
		// would refetch forever.
		return c.Render(http.StatusOK, "cookie-missing", state)
	default:
		return c.Render(http.StatusOK, "game", state)
	}
}

// renderSession locks sess, snapshots its state (with Response set from resp), renders
// and unlocks.
func (wx *WebAppX) renderSession(c echo.Context, sess *session.Session, expired bool, resp map[string]interface{}) error {
	sess.Lock()
	state := wx.gameState(sess, expired)
	state.Response = responseFromMap(resp)
	sess.Unlock()

	return wx.render(c, state)
}

func (wx *WebAppX) InitHTMX(c echo.Context) error {
	sess, expired, handled, err := wx.withSession(c)
	if handled {
		return err
	}

	// Debug, not Info: the session ID is the only value gating access to that session's
	// game state, so it shouldn't land in logs at a level that's likely to be enabled
	// (and read/retained) in a production deployment.
	if debugEnabled() {
		slog.Debug(fmt.Sprintf("Serving session %s", sess.ID), utils.FuncAttrKey, utils.Caller())
	}

	sess.Lock()
	state := wx.gameState(sess, expired)
	sess.Unlock()

	return wx.render(c, state)
}

func (wx *WebAppX) Reset(c echo.Context) error {
	sess, expired, handled, err := wx.withSession(c)
	if handled {
		return err
	}

	jsonMap := utils.ProcessRequestForm(c)
	resp := utils.OKResp()

	if debugEnabled() {
		slog.Debug(fmt.Sprintf("Data received: %v", jsonMap), utils.FuncAttrKey, utils.Caller())
	}

	dim, resp := utils.ParseDim(jsonMap, resp)
	if resp["Status"] == "ERROR" {
		return wx.renderSession(c, sess, expired, resp)
	}

	neighborhood, resp := utils.ParseNeighborhood(jsonMap, resp, wx.Config.AvailableToggleSequence)
	if resp["Status"] == "ERROR" {
		return wx.renderSession(c, sess, expired, resp)
	}

	if grid.Degenerate(dim, neighborhood) {
		msg := fmt.Sprintf(errDegenerateBoard, neighborhood, dim, dim)
		slog.Warn(msg, utils.FuncAttrKey, utils.Caller())
		return wx.renderSession(c, sess, expired, map[string]interface{}{"Status": "ERROR", "Error": msg})
	}

	cheat, resp := utils.ParseCheat(jsonMap, resp)
	if resp["Status"] == "ERROR" {
		return wx.renderSession(c, sess, expired, resp)
	}

	sess.Lock()

	sess.Dim = dim
	sess.ToggleSequence = utils.BuildToggleSequenceFromRequest(neighborhood, wx.Config.AvailableToggleSequence)
	sess.Cheat = cheat

	sess.Game = grid.NewGrid(dim, neighborhood)
	if debugEnabled() {
		slog.Debug(fmt.Sprintf("Possible solution: %v", sess.Game.GetPossibleSolution()), utils.FuncAttrKey, utils.Caller())
		sess.Game.PrettyPrintGrid()
	}

	state := wx.gameState(sess, expired)
	state.Response = responseFromMap(resp)
	sess.Unlock()

	return wx.render(c, state)
}

func (wx *WebAppX) RevertMove(c echo.Context) error {
	sess, expired, handled, err := wx.withSession(c)
	if handled {
		return err
	}

	sess.Lock()

	pos, ok := sess.Game.PopLastMove()
	if !ok {
		slog.Info(errNothingToRevert, utils.FuncAttrKey, utils.Caller())

		state := wx.gameState(sess, expired)
		state.Response = pageResponse{Status: "ERROR", Error: errNothingToRevert}
		sess.Unlock()

		return wx.render(c, state)
	}

	sess.Game.Switch(pos)

	if debugEnabled() {
		slog.Debug(fmt.Sprintf("Move History: %v", sess.Game.GetPreviousMoves()), utils.FuncAttrKey, utils.Caller())
		sess.Game.PrettyPrintGrid()
	}

	// Unlocked before Render (I/O-bound template execution + response write), rather
	// than held across it via defer, so a concurrent request for this same session
	// isn't serialized across I/O it doesn't need to wait on.
	state := wx.gameState(sess, expired)
	sess.Unlock()

	return wx.render(c, state)
}

func (wx *WebAppX) Switch(c echo.Context) error {
	sess, expired, handled, err := wx.withSession(c)
	if handled {
		return err
	}

	jsonMap := utils.ProcessRequestQuery(c)
	resp := utils.OKResp()

	if debugEnabled() {
		slog.Debug(fmt.Sprintf("Data received: %v", jsonMap), utils.FuncAttrKey, utils.Caller())
	}

	row, col, resp := utils.ParseRowCol(jsonMap, resp)
	if resp["Status"] == "ERROR" {
		return wx.renderSession(c, sess, expired, resp)
	}

	sess.Lock()

	// Bounds-checked here (rather than in ParseRowCol) since the valid range depends
	// on this session's current board size, which isn't known/lockable until now.
	if row < 0 || row >= sess.Game.Dim || col < 0 || col >= sess.Game.Dim {
		resp["Status"] = "ERROR"
		resp["Error"] = errSwitchOutOfBounds

		slog.Warn(errSwitchOutOfBounds, utils.FuncAttrKey, utils.Caller())

		state := wx.gameState(sess, expired)
		state.Response = responseFromMap(resp)
		sess.Unlock()

		return wx.render(c, state)
	}

	pos := (sess.Game.Dim * row) + col

	sess.Game.Switch(pos)
	sess.Game.RecordMove(pos)

	if debugEnabled() {
		slog.Debug(fmt.Sprintf("Move History: %v", sess.Game.GetPreviousMoves()), utils.FuncAttrKey, utils.Caller())
		sess.Game.PrettyPrintGrid()
	}

	// Unlocked before Render (I/O-bound template execution + response write), rather
	// than held across it via defer, so a concurrent request for this same session
	// isn't serialized across I/O it doesn't need to wait on.
	state := wx.gameState(sess, expired)
	sess.Unlock()

	return wx.render(c, state)
}
