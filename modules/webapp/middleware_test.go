package webapp

import (
	"maps"
	"net/http"
	"testing"
	"time"

	"github.com/labstack/echo/v4"

	utils "goSwitch/modules/utils"
)

func TestRateLimitBlocksExcessRequests(t *testing.T) {
	const attempts = 20 // far past a burst of 1, so throttling must kick in
	app := newTestApp(t, func(c *utils.Config) {
		c.RateLimitRequestsPerSecond = 1
		c.RateLimitBurst = 1
	})
	client := newClient(t)

	sawOK := false
	sawThrottled := false
	for i := 0; i < attempts && !sawThrottled; i++ {
		switch status := app.get(t, client, "/").status; status {
		case http.StatusOK:
			sawOK = true
		case http.StatusTooManyRequests:
			sawThrottled = true
		default:
			t.Fatalf("GET / = %d, want 200 or 429", status)
		}
	}

	if !sawOK {
		t.Fatal("expected at least one request to succeed before throttling kicked in")
	}
	if !sawThrottled {
		t.Fatal("expected the rate limiter to eventually respond with 429 Too Many Requests")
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
		{"Sec-Fetch-Site": {"cross-site"}},
		{"Origin": {"https://evil.example"}},
	} {
		req := newRequest(t, http.MethodPost, app.srv.URL+"/switch?row=0&col=0", nil)
		maps.Copy(req.Header, header)
		if res := mustDo(t, client, req); res.status != http.StatusForbidden {
			t.Errorf("cross-origin POST with %v = %d, want 403", header, res.status)
		}
	}

	req := newRequest(t, http.MethodPost, app.srv.URL+"/switch?row=0&col=0", nil)
	req.Header.Set(headerHXRequest, "true")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set(echo.HeaderOrigin, app.srv.URL)
	res := mustDo(t, client, req)
	if res.status != http.StatusOK {
		t.Fatalf("same-origin htmx POST = %d, want 200", res.status)
	}
	mustContain(t, "same-origin htmx POST", res.body, historyMove0)
}
