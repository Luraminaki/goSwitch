// Package webapp wires goSwitch's HTTP handlers, session resolution, and
// templates together into the echo server that main.go starts.
package webapp

import (
	"context"
	"io"
	"log"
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

// debugEnabled reports whether Debug-level logging is actually enabled, so callers can
// skip building an expensive message (a Sprintf over a whole map/slice, or a full O(N^2)
// board string) when it would just be discarded. Deliberately doesn't call
// logging.Caller() itself -- that must stay called directly at each real log call site,
// or its hardcoded stack-frame skip count would silently point at the wrong frame.
func debugEnabled() bool {
	return slog.Default().Enabled(context.Background(), slog.LevelDebug)
}

// STRUCTS

type WebAppX struct {
	Config   *config.Config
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

// WebApp

func NewWebApp(configPath string) *WebAppX {
	cfg, err := config.Load(configPath)
	if err != nil {
		log.Fatal("Error when loading config: ", err.Error())
	}
	// Load validated LogLevel, so this cannot fail.
	level, _ := logging.ParseLevel(cfg.LogLevel)
	logCloser := logging.Setup(logging.Options{
		FilePath: cfg.LogFilePath, MaxSizeMB: cfg.LogMaxSizeMB, MaxBackups: cfg.LogMaxBackups, Level: level,
	})

	server := echo.New()
	// No WriteTimeout: it would cut /wait's long-lived SSE streams.
	server.Server.ReadHeaderTimeout = readHeaderTimeout
	server.Server.IdleTimeout = idleTimeout
	// Echo's default RealIP() trusts X-Forwarded-For unconditionally, which lets any
	// direct client spoof its way around the per-IP rate limiter below. Only trust it
	// when explicitly told we're behind a real reverse proxy (Config.TrustProxyHeaders);
	// ExtractIPFromXFFHeader's defaults (trust loopback/link-local/private-net) are
	// exactly right for a PaaS edge proxy on a private network, e.g. Render's.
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
	// The only form fields this app ever reads (dim, neighborhood, cheat, row, col) are
	// a handful of short values -- 1M is generous headroom over that, while still
	// bounding how much body an attacker can make the server read/parse per request.
	server.Use(middleware.BodyLimit("1M"))
	server.Use(middleware.RateLimiter(middleware.NewRateLimiterMemoryStoreWithConfig(
		middleware.RateLimiterMemoryStoreConfig{
			Rate:  rate.Limit(cfg.RateLimitRequestsPerSecond),
			Burst: cfg.RateLimitBurst,
		},
	)))
	server.File("/favicon.ico", "webui/favicon.ico")
	server.File("/assets/style.css", "webui/assets/style.css")
	server.File("/assets/help.css", "webui/assets/help.css")
	server.File("/assets/htmx.min.js", "webui/assets/htmx.min.js")
	server.File("/assets/sse.min.js", "webui/assets/sse.min.js")

	template.NewTemplateRenderer(server, "webui/*.html")

	webApp := &WebAppX{
		Config:    &cfg,
		Sessions:  session.NewManager(&cfg, time.Now),
		Server:    server,
		LogCloser: logCloser,

		waitPollInterval: time.Duration(cfg.SessionWaitCheckIntervalSeconds) * time.Second,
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
