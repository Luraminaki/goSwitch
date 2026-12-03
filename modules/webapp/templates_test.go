package webapp

import (
	"bytes"
	"testing"

	grid "goSwitch/modules/grid"
)

// TestRealTemplatesRender renders the real webui templates with real pageState values
// in every state a page can be in. html/template resolves {{ template }} references and
// field names only at execution time, so a broken reference or a renamed field would
// otherwise surface on the first live request.
func TestRealTemplatesRender(t *testing.T) {
	app := newTestApp(t, nil)
	base := app.wx.baseState()

	game := base
	game.Config = configView{Dim: 2, Cheat: true, ToggleSequence: []bool{true, false, true}, AvailableToggleSequence: grid.SupportedPatterns}
	game.Board = boardView([][]int{{1, 1}, {1, 1}})
	game.Solution = []int{0, 3}
	game.Moves = []int{0}
	game.Win = true
	game.Expired = true
	game.Response = pageResponse{Status: statusError, Error: errNothingToRevert}

	waiting := base
	waiting.Waiting = true

	starting := base
	starting.Starting = true

	for _, tc := range []struct {
		name     string
		template string
		state    pageState
		want     []string
	}{
		{"full game page", "index", game, []string{"YOU WIN", expiredMarker, `id="trivia-cheat" disabled>[0 3]</textarea>`, errNothingToRevert, `data-state="1"`}},
		{"game fragment", "game", game, []string{"YOU WIN", historyMove0}},
		{"waiting page", "index", waiting, []string{waitingMarker, `sse-connect="/wait"`}},
		{"starting page", "index", starting, []string{startingMarker, `hx-trigger="load"`}},
		{"cookie note", "cookie-missing", starting, []string{cookieMissingMarker}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := app.wx.Server.Renderer.Render(&buf, tc.template, tc.state, nil); err != nil {
				t.Fatalf("rendering %q failed: %v", tc.template, err)
			}
			for _, want := range tc.want {
				mustContain(t, tc.name, buf.String(), want)
			}
		})
	}
}
