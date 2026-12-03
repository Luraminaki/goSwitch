package webapp

import "testing"

// TestBoardView checks each square carries its state and the strings webui/grid.html
// prints for it, row by row.
func TestBoardView(t *testing.T) {
	rows := boardView([][]int{{1, 0}, {0, 1}})

	want := [][]squareView{
		{{1, "Row 0, column 0, on", "row=0&col=0"}, {0, "Row 0, column 1, off", "row=0&col=1"}},
		{{0, "Row 1, column 0, off", "row=1&col=0"}, {1, "Row 1, column 1, on", "row=1&col=1"}},
	}
	for r := range want {
		for c := range want[r] {
			if rows[r][c] != want[r][c] {
				t.Errorf("square (%d, %d) = %+v, want %+v", r, c, rows[r][c], want[r][c])
			}
		}
	}
}
