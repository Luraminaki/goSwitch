// Package webapp wires goSwitch's HTTP handlers, session resolution, and
// templates together into the echo server that main.go starts.
package webapp

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	"golang.org/x/time/rate"

	config "goSwitch/modules/config"
	logging "goSwitch/modules/logging"
	session "goSwitch/modules/session"
	template "goSwitch/modules/template"
	webui "goSwitch/webui"
)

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

// debugEnabled reports whether Debug logging is on, so callers skip formatting a
// message (a board, a request's fields) that would be discarded.
func debugEnabled() bool {
	return slog.Default().Enabled(context.Background(), slog.LevelDebug)
}

// App is the goSwitch web app: its configuration, sessions and Echo server.
type App struct {
	Config   *config.Config   // the validated configuration
	Sessions *session.Manager // the live sessions
	Server   *echo.Echo       // the HTTP server; routes come from RegisterRoutes
	Version  string           // the release number pages show

	// LogCloser releases the rotating log file's handle, at shutdown or when a test
	// removes its log directory.
	LogCloser io.Closer

	// waitingConns counts the open /wait streams, which Wait caps at
	// MaxWaitingConnections: waiting clients hold no session, so MaxSessions does not
	// bound them.
	waitingConns atomic.Int64

	// waitPollInterval is how often Wait rechecks for a free slot: the config's
	// SessionWaitCheckIntervalSeconds in production, shortened by tests.
	waitPollInterval time.Duration

	// sessionTTL is a session's full lifetime (SessionTTLSeconds): the cookie lifetime
	// of a client that holds no session yet.
	sessionTTL time.Duration

	// cookieGrace is how long the session cookie outlives its session: the idle
	// timeout (SessionIdleTimeoutSeconds), see setSessionCookie.
	cookieGrace time.Duration

	// waitStreamLimit is how long one /wait stream lasts before Wait ends it: half the
	// session TTL. The browser's EventSource reconnects after sseReconnectDelay, and each
	// new stream re-issues the cookie, so a wait longer than the TTL never outlives the
	// cookie.
	waitStreamLimit time.Duration
}

// New loads the configuration at configPath and the page templates, sets up
// logging and builds the server, without starting it or registering routes. It
// returns an error instead of exiting, so the caller decides how to stop.
func New(configPath string) (*App, error) {
	cfg, err := config.Load(configPath)
	if err != nil {
		return nil, fmt.Errorf("loading the config: %w", err)
	}
	renderer, err := template.New(webui.FS, "*"+templateExt)
	if err != nil {
		return nil, fmt.Errorf("loading the page templates: %w", err)
	}
	assets, err := loadStaticAssets(webui.FS)
	if err != nil {
		return nil, fmt.Errorf("loading the static files: %w", err)
	}

	// Last: from here on nothing fails, so the log file handle never leaks.
	logCloser := logging.Setup(logging.Options{
		FilePath: cfg.LogFilePath, MaxSizeMB: cfg.LogMaxSizeMB, MaxBackups: cfg.LogMaxBackups, Level: cfg.Level,
	})

	sessionTTL := time.Duration(cfg.SessionTTLSeconds) * time.Second
	return &App{
		Config:    &cfg,
		Sessions:  session.NewManager(&cfg, time.Now),
		Server:    newServer(&cfg, renderer, assets),
		LogCloser: logCloser,

		sessionTTL:       sessionTTL,
		cookieGrace:      time.Duration(cfg.SessionIdleTimeoutSeconds) * time.Second,
		waitPollInterval: time.Duration(cfg.SessionWaitCheckIntervalSeconds) * time.Second,
		waitStreamLimit:  sessionTTL / 2,
	}, nil
}

// newServer builds the Echo server: timeouts, middleware, static files and renderer.
func newServer(cfg *config.Config, renderer echo.Renderer, assets []staticAsset) *echo.Echo {
	server := echo.New()
	// No WriteTimeout: it would cut /wait's long-lived SSE streams.
	server.Server.ReadHeaderTimeout = readHeaderTimeout
	server.Server.IdleTimeout = idleTimeout
	// Echo's default trusts X-Forwarded-For from anyone, letting a direct client dodge
	// the per-IP rate limit. It is trusted only behind a declared proxy, from private
	// addresses (ExtractIPFromXFFHeader's defaults), which fits a PaaS edge like Render's.
	if cfg.TrustProxyHeaders {
		server.IPExtractor = echo.ExtractIPFromXFFHeader()
	} else {
		server.IPExtractor = echo.ExtractIPDirect()
	}
	server.Use(middleware.Recover())
	server.Use(middleware.SecureWithConfig(securityHeaders))
	// Refuses state-changing requests a browser marks as cross-site (Sec-Fetch-Site or
	// a foreign Origin): every game action is a POST, so this is the CSRF guard.
	server.Use(echo.WrapMiddleware(http.NewCrossOriginProtection().Handler))
	// The game reads a handful of short fields; 1M is ample while bounding how much
	// body a client can make the server parse.
	server.Use(middleware.BodyLimit("1M"))
	server.Use(middleware.RateLimiterWithConfig(middleware.RateLimiterConfig{
		// A page load fetches every asset at once; counting them would let a quick
		// reload exhaust the burst. They are cheap, cached and never touch a session.
		Skipper: isAssetRequest(assets),
		Store: middleware.NewRateLimiterMemoryStoreWithConfig(middleware.RateLimiterMemoryStoreConfig{
			Rate:  rate.Limit(cfg.RateLimitRequestsPerSecond),
			Burst: cfg.RateLimitBurst,
		}),
	}))
	for _, asset := range assets {
		server.GET("/"+asset.name, asset.serve)
	}
	server.Renderer = renderer

	return server
}

// RegisterRoutes binds every game route to its handler, so main and the tests serve
// the exact same route table.
func (wx *App) RegisterRoutes() {
	wx.Server.GET("/", wx.Index)
	wx.Server.POST("/reset", wx.Reset)
	wx.Server.POST("/switch", wx.Switch)
	wx.Server.POST("/revert", wx.RevertMove)
	wx.Server.GET("/wait", wx.Wait)
	wx.Server.GET("/healthz", Healthz)
}
