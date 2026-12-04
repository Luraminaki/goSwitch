package webapp

import (
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v4"

	config "goSwitch/modules/config"
	webui "goSwitch/webui"
)

// slowRefill is a rate so low no token comes back during a test: after the burst of
// one, the next request from the same client is always throttled.
const slowRefill = 0.001

// oneRequestBudget allows each client IP a single request per test.
func oneRequestBudget(c *config.Config) {
	c.RateLimitRequestsPerSecond = slowRefill
	c.RateLimitBurst = 1
}

// TestRateLimitBlocksExcessRequests checks a client over its burst gets 429.
func TestRateLimitBlocksExcessRequests(t *testing.T) {
	app := newTestApp(t, oneRequestBudget)

	if status := app.get(t, http.DefaultClient, "/healthz").status; status != http.StatusOK {
		t.Fatalf("first request = %d, want 200", status)
	}
	if status := app.get(t, http.DefaultClient, "/healthz").status; status != http.StatusTooManyRequests {
		t.Fatalf("second request = %d, want 429", status)
	}
}

// getFrom sends GET /healthz claiming, through X-Forwarded-For, to come from clientIP.
func (a *testApp) getFrom(t *testing.T, clientIP string) int {
	t.Helper()
	req := newRequest(t, http.MethodGet, a.srv.URL+"/healthz", nil)
	req.Header.Set(echo.HeaderXForwardedFor, clientIP)
	return mustDo(t, http.DefaultClient, req).status
}

// TestRateLimitKeysOnForwardedForOnlyWhenTrusted checks X-Forwarded-For picks the
// rate-limit key behind a trusted proxy only: otherwise any client could dodge the
// limit by sending a new address each time.
func TestRateLimitKeysOnForwardedForOnlyWhenTrusted(t *testing.T) {
	const (
		firstClient  = "203.0.113.1" // documentation-range public addresses
		secondClient = "203.0.113.2"
	)

	for _, tc := range []struct {
		trusted    bool
		wantSecond int
	}{
		{trusted: true, wantSecond: http.StatusOK},
		{trusted: false, wantSecond: http.StatusTooManyRequests},
	} {
		t.Run(fmt.Sprintf("trusted=%v", tc.trusted), func(t *testing.T) {
			app := newTestApp(t, func(c *config.Config) {
				oneRequestBudget(c)
				c.TrustProxyHeaders = tc.trusted
			})

			if status := app.getFrom(t, firstClient); status != http.StatusOK {
				t.Fatalf("first client = %d, want 200", status)
			}
			if status := app.getFrom(t, secondClient); status != tc.wantSecond {
				t.Fatalf("second client = %d, want %d", status, tc.wantSecond)
			}
		})
	}
}

// TestStaticAssetsAreServed checks every static file is served from the embedded
// webui.FS with its content type. The test runs from modules/webapp, where no webui/
// directory exists, so the bytes can only come from the binary.
func TestStaticAssetsAreServed(t *testing.T) {
	app := newTestApp(t, nil)

	for path, contentType := range map[string]string{
		"/favicon.ico":        "image/vnd.microsoft.icon",
		"/assets/style.css":   "text/css; charset=utf-8",
		"/assets/help.css":    "text/css; charset=utf-8",
		"/assets/htmx.min.js": "text/javascript; charset=utf-8",
		"/assets/sse.min.js":  "text/javascript; charset=utf-8",
	} {
		res := app.get(t, http.DefaultClient, path)
		if res.status != http.StatusOK || res.header.Get(echo.HeaderContentType) != contentType {
			t.Errorf("GET %s = %d %q, want 200 %q", path, res.status, res.header.Get(echo.HeaderContentType), contentType)
		}
		embedded, err := fs.ReadFile(webui.FS, strings.TrimPrefix(path, "/"))
		if err != nil || res.body != string(embedded) {
			t.Errorf("GET %s body (%d bytes) differs from the embedded file (%d bytes, %v)", path, len(res.body), len(embedded), err)
		}
	}
}

// TestOversizedBodyIsRefused checks the body limit (1 MB) stops a huge form before any
// handler parses it. It calls the router directly: over a real connection, net/http
// lingers 500 ms before closing a connection whose body it did not read.
func TestOversizedBodyIsRefused(t *testing.T) {
	const overLimit = 1<<20 + 1 // one byte past BodyLimit("1M")
	app := newTestApp(t, nil)

	form := url.Values{fieldDim: {strings.Repeat("9", overLimit)}}
	rec := httptest.NewRecorder()
	app.wx.Server.ServeHTTP(rec, newRequest(t, http.MethodPost, "/reset", form))

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("POST /reset with a %d-byte field = %d, want 413", overLimit, rec.Code)
	}
}

// TestServerTimeouts checks the slow-client guards are set, and that no WriteTimeout
// is, which would cut /wait's long-lived streams.
func TestServerTimeouts(t *testing.T) {
	app := newTestApp(t, nil)
	server := app.wx.Server.Server

	if server.ReadHeaderTimeout != 10*time.Second {
		t.Errorf("ReadHeaderTimeout = %v, want 10s", server.ReadHeaderTimeout)
	}
	if server.IdleTimeout != 2*time.Minute {
		t.Errorf("IdleTimeout = %v, want 2m", server.IdleTimeout)
	}
	if server.WriteTimeout != 0 {
		t.Errorf("WriteTimeout = %v, want 0 (unset)", server.WriteTimeout)
	}
}

// TestSecurityHeaders checks every kind of response carries the security headers.
func TestSecurityHeaders(t *testing.T) {
	app := newTestApp(t, nil)

	for _, path := range []string{"/", "/healthz", "/assets/style.css"} {
		header := app.get(t, http.DefaultClient, path).header
		for name, want := range map[string]string{
			echo.HeaderXContentTypeOptions:   "nosniff",
			echo.HeaderXFrameOptions:         "DENY",
			echo.HeaderReferrerPolicy:        "same-origin",
			echo.HeaderContentSecurityPolicy: "default-src 'self'; base-uri 'none'; object-src 'none'; form-action 'self'; frame-ancestors 'none'",
		} {
			if got := header.Get(name); got != want {
				t.Errorf("GET %s: %s = %q, want %q", path, name, got, want)
			}
		}
	}
}

// TestCrossOriginPostIsRefused checks the CSRF guard: a POST a browser marks as
// cross-site is refused before reaching the game, while the page's own htmx POST
// passes.
func TestCrossOriginPostIsRefused(t *testing.T) {
	app := newTestApp(t, nil)
	client := newClient(t)
	app.joinGame(t, client)

	for _, header := range []http.Header{
		{echo.HeaderSecFetchSite: {"cross-site"}},
		{echo.HeaderOrigin: {"https://evil.example"}},
	} {
		req := newRequest(t, http.MethodPost, app.srv.URL+"/switch?row=0&col=0", nil)
		maps.Copy(req.Header, header)
		if res := mustDo(t, client, req); res.status != http.StatusForbidden {
			t.Errorf("cross-origin POST with %v = %d, want 403", header, res.status)
		}
	}

	req := newRequest(t, http.MethodPost, app.srv.URL+"/switch?row=0&col=0", nil)
	req.Header.Set(headerHXRequest, "true")
	req.Header.Set(echo.HeaderSecFetchSite, "same-origin")
	req.Header.Set(echo.HeaderOrigin, app.srv.URL)
	res := mustDo(t, client, req)
	if res.status != http.StatusOK {
		t.Fatalf("same-origin htmx POST = %d, want 200", res.status)
	}
	mustContain(t, "same-origin htmx POST", res.body, historyMove0)
}
