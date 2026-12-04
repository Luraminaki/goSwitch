package webapp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v4"

	config "goSwitch/modules/config"
	grid "goSwitch/modules/grid"
	"goSwitch/modules/internal/fakeclock"
	session "goSwitch/modules/session"
)

// These tests drive the real server over HTTP, from this package's directory: the
// templates and assets are embedded, and config.json is a per-test temp file.

const (
	// testVersion is the version string test apps render in their badge.
	testVersion = "test"
	// testMaxSessions is the fixture's session capacity, rendered as "Sessions: n/10".
	testMaxSessions = 10
	// testTTLSeconds is the fixture's absolute session lifetime.
	testTTLSeconds = 1800
	// testIdleSeconds is the fixture's idle timeout, under the TTL as validateConfig
	// requires; it is also how long the cookie outlives its session.
	testIdleSeconds = 300
	// testRateLimit is high enough that no ordinary test is ever throttled.
	testRateLimit = 1000
	// testWaitPollInterval keeps /wait's recheck loop fast so SSE tests run in milliseconds.
	testWaitPollInterval = time.Millisecond
	// clientTimeout bounds every test request, so a hung handler fails its test quickly.
	clientTimeout = 10 * time.Second

	// pastIdle is longer than testIdleSeconds but shorter than the TTL: idle-expired only.
	pastIdle = testIdleSeconds*time.Second + time.Second
	// pastTTL is just past testTTLSeconds: the session has expired, while its cookie's
	// grace period (testIdleSeconds) still runs.
	pastTTL = testTTLSeconds*time.Second + time.Second
)

// testEpoch is the fake clock's start; any fixed instant works, a fixed one keeps runs reproducible.
var testEpoch = time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

// Page markers: text from webui/*.html that identifies which state was rendered.
const (
	// waitingMarker is the waiting room's legend (webui/waiting.html).
	waitingMarker = "All Tables Are Busy"
	// startingMarker is the legend of the cookieless page shell (webui/starting.html).
	startingMarker = "Dealing Your Board"
	// cookieMissingMarker is the legend shown to an htmx request without a cookie.
	cookieMissingMarker = "Session Cookie Missing"
	// expiredMarker opens the session-expired notice (webui/game.html).
	expiredMarker = "SYSTEM MESSAGE"
	// readyEvent is the SSE event line Wait sends once a slot is free.
	readyEvent = "event: ready"
)

// testApp is a running test server plus the handles tests use to steer it.
type testApp struct {
	wx    *App
	srv   *httptest.Server
	clock *fakeclock.Clock
}

// validTestConfig returns the one valid configuration every HTTP test starts from,
// logging into dir.
func validTestConfig(dir string) config.Config {
	return config.Config{
		Port:                            "0",
		Cheat:                           false,
		Dim:                             3,
		ToggleSequence:                  []bool{true, true, false},
		AvailableToggleSequence:         grid.SupportedPatterns,
		MaxSessions:                     testMaxSessions,
		SessionTTLSeconds:               testTTLSeconds,
		SessionIdleTimeoutSeconds:       testIdleSeconds,
		SessionWaitCheckIntervalSeconds: 1,
		MaxWaitingConnections:           50,
		LogFilePath:                     filepath.Join(dir, "test.log"),
		LogMaxSizeMB:                    5,
		LogMaxBackups:                   5,
		LogLevel:                        "DEBUG",
		RateLimitRequestsPerSecond:      testRateLimit,
		RateLimitBurst:                  testRateLimit,
	}
}

// writeTestConfig writes validTestConfig, adjusted by override when non-nil, to a temp
// config.json and returns its path.
func writeTestConfig(t testing.TB, override func(*config.Config)) string {
	t.Helper()

	dir := t.TempDir()
	cfg := validTestConfig(dir)
	if override != nil {
		override(&cfg)
	}

	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("failed to marshal test config: %v", err)
	}

	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	return path
}

// newTestApp starts a server built exactly like main's, with a fake session clock and
// a fast /wait poll interval.
func newTestApp(t testing.TB, override func(*config.Config)) *testApp {
	t.Helper()

	configPath := writeTestConfig(t, override)

	wx, err := New(configPath)
	if err != nil {
		t.Fatalf("New() = %v, want nil", err)
	}
	wx.Version = testVersion
	clock := fakeclock.New(testEpoch)
	wx.Sessions = session.NewManager(wx.Config, clock.Now)
	wx.waitPollInterval = testWaitPollInterval
	wx.RegisterRoutes()

	srv := httptest.NewServer(wx.Server)
	// Cleanups run LIFO: the server (which waits for in-flight requests) closes before
	// the log file, so a request still logging during shutdown never hits a closed file.
	t.Cleanup(func() { _ = wx.LogCloser.Close() })
	t.Cleanup(srv.Close)

	return &testApp{wx: wx, srv: srv, clock: clock}
}

// newClient returns an HTTP client with its own cookie jar: one simulated browser.
func newClient(t *testing.T) *http.Client {
	t.Helper()

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("failed to create cookie jar: %v", err)
	}

	return &http.Client{Jar: jar, Timeout: clientTimeout}
}

// newRequest builds a request to target, bound to the test's context, form-encoding
// form as the body when non-nil.
func newRequest(t *testing.T, method, target string, form url.Values) *http.Request {
	t.Helper()

	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}

	req, err := http.NewRequestWithContext(t.Context(), method, target, body)
	if err != nil {
		t.Fatalf("failed to build %s %s request: %v", method, target, err)
	}
	if form != nil {
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	}

	return req
}

// result is a fully read response.
type result struct {
	status int
	header http.Header
	body   string
}

// mustDo sends req with client and reads the whole response, failing the test on any
// transport error.
func mustDo(t *testing.T, client *http.Client, req *http.Request) result {
	t.Helper()

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s failed: %v", req.Method, req.URL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading the %s %s response failed: %v", req.Method, req.URL, err)
	}

	return result{status: resp.StatusCode, header: resp.Header, body: string(body)}
}

// get sends a plain GET for path.
func (a *testApp) get(t *testing.T, client *http.Client, path string) result {
	t.Helper()
	return mustDo(t, client, newRequest(t, http.MethodGet, a.srv.URL+path, nil))
}

// post sends a POST for path with form as its body (nil for none).
func (a *testApp) post(t *testing.T, client *http.Client, path string, form url.Values) result {
	t.Helper()
	return mustDo(t, client, newRequest(t, http.MethodPost, a.srv.URL+path, form))
}

// htmx sends a request for path the way htmx does, with the HX-Request header.
func (a *testApp) htmx(t *testing.T, client *http.Client, method, path string) result {
	t.Helper()
	req := newRequest(t, method, a.srv.URL+path, nil)
	req.Header.Set(headerHXRequest, "true")
	return mustDo(t, client, req)
}

// joinGame loads the page the way a browser does: a first visit gets the page shell,
// whose htmx request fetches the board, and a waiting answer to that triggers a full
// reload. It returns the response that finally shows the board or the waiting room.
func (a *testApp) joinGame(t *testing.T, client *http.Client) result {
	t.Helper()

	res := a.get(t, client, "/")
	if !strings.Contains(res.body, startingMarker) {
		return res
	}
	res = a.htmx(t, client, http.MethodGet, "/")
	if res.header.Get(headerHXRefresh) != "true" {
		return res
	}
	return a.get(t, client, "/")
}

// fillOnlySlot has a fresh client take a session, for tests running with MaxSessions=1.
func (a *testApp) fillOnlySlot(t *testing.T) {
	t.Helper()
	a.joinGame(t, newClient(t))
}

// mustContain fails the test unless body contains want.
func mustContain(t *testing.T, what, body, want string) {
	t.Helper()
	if !strings.Contains(body, want) {
		t.Fatalf("%s: want %q in the body, got: %s", what, want, body)
	}
}

// mustNotContain fails the test if body contains unwanted.
func mustNotContain(t *testing.T, what, body, unwanted string) {
	t.Helper()
	if strings.Contains(body, unwanted) {
		t.Fatalf("%s: did not want %q in the body, got: %s", what, unwanted, body)
	}
}

// oneSlot limits the app to a single session.
func oneSlot(c *config.Config) {
	c.MaxSessions = 1
}
