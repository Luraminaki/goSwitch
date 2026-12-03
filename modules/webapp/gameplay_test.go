package webapp

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
)

// Move-history renderings (webui/trivia.html) used across the gameplay tests.
const (
	historyEmpty = `id="trivia-history" disabled>[]</textarea>`
	historyMove0 = `id="trivia-history" disabled>[0]</textarea>`
	historyMove8 = `id="trivia-history" disabled>[8]</textarea>`
)

func TestFullGamePlayFlow(t *testing.T) {
	app := newTestApp(t, nil)
	client := newClient(t)

	res := app.joinGame(t, client)
	if res.status != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", res.status)
	}
	mustContain(t, "GET /", res.body, "Sessions: 1/10")
	mustContain(t, "GET /", res.body, `<p class="version-badge">vtest</p>`)

	res = app.post(t, client, "/switch?row=0&col=0", nil)
	if res.status != http.StatusOK {
		t.Fatalf("POST /switch = %d, want 200", res.status)
	}
	mustContain(t, "POST /switch", res.body, historyMove0)

	form := url.Values{"dim": {"4"}, "neighborhood": {"0", "4"}, "cheat": {"1"}}
	res = app.post(t, client, "/reset", form)
	if res.status != http.StatusOK {
		t.Fatalf("POST /reset = %d, want 200", res.status)
	}
	mustContain(t, "POST /reset", res.body, `id="config-size" value="4"`)
	mustContain(t, "POST /reset", res.body, `id="trivia-cheat"`)

	res = app.post(t, client, "/revert", nil)
	if res.status != http.StatusOK {
		t.Fatalf("POST /revert = %d, want 200", res.status)
	}
	mustContain(t, "POST /revert after a reset", res.body, errNothingToRevert)
}

// TestRevertMoveSuccessPath confirms a real move is undone, not just the error path.
func TestRevertMoveSuccessPath(t *testing.T) {
	app := newTestApp(t, nil)
	client := newClient(t)
	app.joinGame(t, client)

	res := app.post(t, client, "/switch?row=0&col=0", nil)
	mustContain(t, "POST /switch", res.body, historyMove0)

	res = app.post(t, client, "/revert", nil)
	if res.status != http.StatusOK {
		t.Fatalf("POST /revert = %d, want 200", res.status)
	}
	mustContain(t, "POST /revert", res.body, historyEmpty)
	mustNotContain(t, "POST /revert", res.body, errNothingToRevert)
}

// TestSwitchOutOfBoundsLeavesGameUnchanged checks an out-of-range square is refused
// without touching the board or the move history.
func TestSwitchOutOfBoundsLeavesGameUnchanged(t *testing.T) {
	app := newTestApp(t, nil)
	client := newClient(t)
	before := app.joinGame(t, client)

	for _, target := range []string{"/switch?row=3&col=0", "/switch?row=0&col=-1"} {
		res := app.post(t, client, target, nil)
		mustContain(t, target, res.body, errSwitchOutOfBounds.Error())
		mustContain(t, target, res.body, historyEmpty)
		if got, want := boardOf(t, res.body), boardOf(t, before.body); got != want {
			t.Fatalf("%s changed the board:\n got %s\nwant %s", target, got, want)
		}
	}
}

func TestPerSessionIsolation(t *testing.T) {
	app := newTestApp(t, nil)
	clientA := newClient(t)
	clientB := newClient(t)

	app.joinGame(t, clientA)
	app.joinGame(t, clientB)

	app.post(t, clientA, "/switch?row=0&col=0", nil)
	app.post(t, clientB, "/switch?row=2&col=2", nil)

	bodyA := app.joinGame(t, clientA).body
	bodyB := app.joinGame(t, clientB).body

	mustContain(t, "client A", bodyA, historyMove0)
	mustContain(t, "client B", bodyB, historyMove8)
	mustContain(t, "client A", bodyA, "Sessions: 2/10")
}

// TestMalformedRequestsDontCrash is a regression test for a fixed bug where hitting
// /switch or /reset without the expected params panicked, killing the server.
func TestMalformedRequestsDontCrash(t *testing.T) {
	app := newTestApp(t, nil)
	client := newClient(t)
	app.joinGame(t, client)

	for _, path := range []string{"/switch", "/reset"} {
		if res := app.post(t, client, path, nil); res.status != http.StatusOK {
			t.Fatalf("POST %s with no params = %d, want 200 (graceful error, not a crash)", path, res.status)
		}
	}

	if res := app.joinGame(t, client); res.status != http.StatusOK {
		t.Fatalf("server did not survive malformed requests: GET / = %d", res.status)
	}
}

// TestResetErrorIsEscaped is a regression test for a fixed reflected-XSS bug: error
// messages that echo back user input must be HTML-escaped, not raw.
func TestResetErrorIsEscaped(t *testing.T) {
	app := newTestApp(t, nil)
	client := newClient(t)
	app.joinGame(t, client)

	res := app.post(t, client, "/reset", url.Values{"dim": {"<script>alert(1)</script>"}})

	mustNotContain(t, "POST /reset", res.body, "<script>alert(1)</script>")
	mustContain(t, "POST /reset", res.body, "&lt;script&gt;")
}

// TestResetRejectsBadParams checks each invalid Reset field is reported and leaves the
// session's settings as they were.
func TestResetRejectsBadParams(t *testing.T) {
	app := newTestApp(t, nil)
	client := newClient(t)
	app.joinGame(t, client)

	for _, tc := range []struct {
		name string
		form url.Values
		want string
	}{
		{"unsupported neighborhood", url.Values{"dim": {"4"}, "neighborhood": {"5"}}, "&#39;neighborhood&#39; value 5 is not a supported pattern"},
		{"missing neighborhood", url.Values{"dim": {"4"}}, "&#39;neighborhood&#39; key missing"},
		{"non-numeric cheat", url.Values{"dim": {"4"}, "neighborhood": {"0"}, "cheat": {"yes"}}, `parsing &#34;yes&#34;: invalid syntax`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := app.post(t, client, "/reset", tc.form)
			mustContain(t, tc.name, res.body, tc.want)
			mustContain(t, tc.name, res.body, `id="config-size" value="3"`)
		})
	}
}

// boardOf extracts the rendered grid (webui/grid.html) from a page body.
func boardOf(t *testing.T, body string) string {
	t.Helper()

	const (
		boardStart = `<div class="grid-game">` // opens the board in webui/grid.html
		boardEnd   = `</fieldset>`             // closes the board's fieldset
	)
	_, after, found := strings.Cut(body, boardStart)
	if !found {
		t.Fatalf("no board in the body: %s", body)
	}
	board, _, _ := strings.Cut(after, boardEnd)
	return board
}

// TestResetRejectsDegenerateBoard is a regression test for unwinnable boards: on a 2x2
// board every pattern at once flips all four squares, so Reset must refuse it and keep
// the current game instead of dealing a board nothing can solve.
func TestResetRejectsDegenerateBoard(t *testing.T) {
	app := newTestApp(t, nil)
	client := newClient(t)
	app.joinGame(t, client)

	res := app.post(t, client, "/reset", url.Values{"dim": {"2"}, "neighborhood": {"0", "4", "8"}})

	mustContain(t, "POST /reset", res.body, "pattern [0 4 8] on a 2x2 board flips every square at once")
	mustContain(t, "POST /reset", res.body, `id="config-size" value="3"`)
}

// TestValidateDefaultBoard checks a configured default with no dealable puzzle is
// rejected at startup, naming the fields to change.
func TestValidateDefaultBoard(t *testing.T) {
	config := validTestConfig(t.TempDir())
	if err := validateDefaultBoard(&config); err != nil {
		t.Fatalf("validateDefaultBoard() on the valid fixture = %v, want nil", err)
	}

	config.Dim = 2
	config.ToggleSequence = []bool{true, true, true}
	err := validateDefaultBoard(&config)
	if err == nil || !strings.Contains(err.Error(), "'Dim' 2 with 'ToggleSequence' patterns [0 4 8]") {
		t.Fatalf("validateDefaultBoard() with Dim=2 and every pattern = %v, want the degenerate-board error", err)
	}
}

// TestHTMXPostRendersGameFragment is a regression test: htmx swaps the response into
// <body>, so an htmx request must get the game fragment, not a whole HTML document.
func TestHTMXPostRendersGameFragment(t *testing.T) {
	app := newTestApp(t, nil)
	client := newClient(t)
	app.joinGame(t, client)

	res := app.htmx(t, client, http.MethodPost, "/switch?row=0&col=0")

	mustNotContain(t, "htmx POST /switch", res.body, "<!DOCTYPE html>")
	mustContain(t, "htmx POST /switch", res.body, historyMove0)
	if vary := res.header.Values(echo.HeaderVary); !slices.Contains(vary, headerHXRequest) {
		t.Fatalf("Vary = %v, want it to list %s", vary, headerHXRequest)
	}
}
