package webapp

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	config "goSwitch/modules/config"
	grid "goSwitch/modules/grid"
	session "goSwitch/modules/session"
)

// discardWriter is an http.ResponseWriter that drops the body, so a benchmark measures
// rendering rather than a recorder buffering the response.
type discardWriter struct {
	header http.Header
}

// Header returns the response headers.
func (w *discardWriter) Header() http.Header { return w.header }

// Write discards b.
func (w *discardWriter) Write(b []byte) (int, error) { return io.Discard.Write(b) }

// WriteHeader ignores the status code.
func (w *discardWriter) WriteHeader(int) {}

// BenchmarkRenderGame measures what every game request ends with: building the page
// state from a session and rendering the full page through render. It runs for the
// default and the largest board size.
func BenchmarkRenderGame(b *testing.B) {
	for _, dim := range []int{3, grid.MaxDim} {
		b.Run("dim"+strconv.Itoa(dim), func(b *testing.B) {
			app := newTestApp(b, func(c *config.Config) { c.Dim = dim; c.Cheat = true })
			sess, _, _ := app.wx.Sessions.Claim(session.NewID())
			req := httptest.NewRequest(http.MethodGet, "/", nil)

			b.ReportAllocs()
			for b.Loop() {
				c := app.wx.Server.NewContext(req, &discardWriter{header: http.Header{}})
				if err := app.wx.render(c, app.wx.snapshot(sess, false, okResponse)); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
