// Package webapp wires goSwitch's HTTP handlers, session resolution, and
// templates together into the echo server that main.go starts.
package webapp

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"log/slog"
	"math"
	"strings"
	"sync/atomic"
	"time"

	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	"golang.org/x/time/rate"

	grid "goSwitch/modules/grid"
	session "goSwitch/modules/session"
	template "goSwitch/modules/template"
	utils "goSwitch/modules/utils"
)

const sessionCookieName = "goswitch_sid"

// Server timeouts: ReadHeaderTimeout stops slow-header (Slowloris) clients from holding
// connections open; IdleTimeout reclaims idle keep-alive connections.
const (
	readHeaderTimeout = 10 * time.Second
	idleTimeout       = 2 * time.Minute
)

// contentSecurityPolicy allows only same-origin resources and no framing. It holds no
// 'unsafe-inline' because the page carries no inline script or style: htmx's injected
// indicator styles are turned off in webui/index.html's htmx-config meta tag.
const contentSecurityPolicy = "default-src 'self'; base-uri 'none'; object-src 'none'; form-action 'self'; frame-ancestors 'none'"

// securityHeaders are sent on every response.
var securityHeaders = middleware.SecureConfig{
	ContentTypeNosniff:    "nosniff",
	XFrameOptions:         "DENY",
	ContentSecurityPolicy: contentSecurityPolicy,
	ReferrerPolicy:        "same-origin",
}

// sseKeepAlive is an SSE comment line: clients ignore it, but it keeps idle-connection
// timeouts in proxies from closing a waiting stream.
const sseKeepAlive = ": ping\n\n"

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

// debugEnabled reports whether Debug-level logging is actually enabled, so callers can
// skip building an expensive message (a Sprintf over a whole map/slice, or a full O(N^2)
// PrettyPrintGrid string) when it would just be discarded. Deliberately doesn't call
// utils.Caller() itself -- that must stay called directly at each real log call site,
// or its hardcoded stack-frame skip count would silently point at the wrong frame.
func debugEnabled() bool {
	return slog.Default().Enabled(context.Background(), slog.LevelDebug)
}

// STRUCTS

type WebAppX struct {
	Config   *utils.Config
	Sessions *session.Manager
	Server   *echo.Echo
	Version  string

	// LogCloser releases the rotating log file's handle. Production code doesn't
	// need to call it (the process holds it for its whole lifetime), but callers
	// that need the log file removable afterward -- e.g. tests cleaning up a temp
	// directory -- should Close() it once done.
	LogCloser io.Closer

	// waitingConns counts clients currently parked in Wait(), independent of and
	// uncapped by MaxSessions -- without this, a client that never gets (or doesn't
	// even have) a real session could still hold an unbounded number of open SSE
	// connections/goroutines.
	waitingConns atomic.Int32

	// waitPollInterval is how often Wait rechecks for a free slot: the config's
	// SessionWaitCheckIntervalSeconds in production, shortened by tests.
	waitPollInterval time.Duration
}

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

// WebApp

func NewWebApp(configPath string) *WebAppX {
	config := utils.ParseJSONConfig(configPath)
	if err := validateDefaultBoard(&config); err != nil {
		log.Fatal("Error when validating config: ", err.Error())
	}
	logCloser := utils.SetupLogging(&config)

	server := echo.New()
	// No WriteTimeout: it would cut /wait's long-lived SSE streams.
	server.Server.ReadHeaderTimeout = readHeaderTimeout
	server.Server.IdleTimeout = idleTimeout
	// Echo's default RealIP() trusts X-Forwarded-For unconditionally, which lets any
	// direct client spoof its way around the per-IP rate limiter below. Only trust it
	// when explicitly told we're behind a real reverse proxy (Config.TrustProxyHeaders);
	// ExtractIPFromXFFHeader's defaults (trust loopback/link-local/private-net) are
	// exactly right for a PaaS edge proxy on a private network, e.g. Render's.
	if config.TrustProxyHeaders {
		server.IPExtractor = echo.ExtractIPFromXFFHeader()
	} else {
		server.IPExtractor = echo.ExtractIPDirect()
	}
	server.Use(middleware.Recover())
	server.Use(middleware.SecureWithConfig(securityHeaders))
	// Refuses state-changing requests a browser marks as cross-site (Sec-Fetch-Site or
	// a foreign Origin): every game action is a POST, so this is the CSRF guard.
	server.Use(echo.WrapMiddleware(http.NewCrossOriginProtection().Handler))
	// The only form fields this app ever reads (dim, neighborhood, cheat, row, col) are
	// a handful of short values -- 1M is generous headroom over that, while still
	// bounding how much body an attacker can make the server read/parse per request.
	server.Use(middleware.BodyLimit("1M"))
	server.Use(middleware.RateLimiter(middleware.NewRateLimiterMemoryStoreWithConfig(
		middleware.RateLimiterMemoryStoreConfig{
			Rate:  rate.Limit(config.RateLimitRequestsPerSecond),
			Burst: config.RateLimitBurst,
		},
	)))
	server.File("/favicon.ico", "webui/favicon.ico")
	server.File("/assets/style.css", "webui/assets/style.css")
	server.File("/assets/htmx.min.js", "webui/assets/htmx.min.js")
	server.File("/assets/sse.min.js", "webui/assets/sse.min.js")

	template.NewTemplateRenderer(server, "webui/*.html")

	webApp := &WebAppX{
		Config:    &config,
		Sessions:  session.NewManager(&config, time.Now),
		Server:    server,
		LogCloser: logCloser,

		waitPollInterval: time.Duration(config.SessionWaitCheckIntervalSeconds) * time.Second,
	}

	return webApp
}

// RegisterRoutes binds every game route to its handler, so main and the tests serve
// the exact same route table.
func (wx *WebAppX) RegisterRoutes() {
	wx.Server.GET("/", wx.InitHTMX)
	wx.Server.POST("/reset", wx.Reset)
	wx.Server.POST("/switch", wx.Switch)
	wx.Server.POST("/revert", wx.RevertMove)
	wx.Server.GET("/wait", wx.Wait)
	wx.Server.GET("/healthz", Healthz)
}

// validateDefaultBoard rejects a configured default (Dim, ToggleSequence) pair for which
// no puzzle can be dealt (see grid.Degenerate). It lives here rather than in
// utils.validateConfig because grid imports utils.
func validateDefaultBoard(config *utils.Config) error {
	neighborhood := utils.BuildNeighborhoodFromConfig(config)
	if grid.Degenerate(config.Dim, neighborhood) {
		return fmt.Errorf("'Dim' %d with 'ToggleSequence' patterns %v flips every square at once: no puzzle can be dealt",
			config.Dim, neighborhood)
	}
	return nil
}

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
		slog.Info("Client waiting for a session slot", utils.FuncAttrKey, utils.Caller())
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
		slog.Error(fmt.Sprintf("session.NewID failed: %v", err), utils.FuncAttrKey, utils.Caller())
		return c.NoContent(http.StatusInternalServerError)
	}

	wx.setSessionCookie(c, id, wx.Config.SessionTTLSeconds)
	state := wx.baseState()
	state.Starting = true
	return wx.render(c, state)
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
