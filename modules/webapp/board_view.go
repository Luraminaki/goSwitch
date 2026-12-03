// The board as webui/grid.html renders it.

package webapp

import (
	"strconv"

	grid "goSwitch/modules/grid"
)

// squareView is one board square with every string webui/grid.html prints for it
// already built, so the template runs one field lookup per value instead of a
// pipeline of comparisons and formatting per square: rendering the board is most of a
// request's cost.
type squareView struct {
	// State is the square's state, 0 or 1.
	State int
	// Label is the square's accessible name: "Row r, column c, on" (or off).
	Label string
	// Query is the /switch query string that switches the square: "row=r&col=c".
	Query string
}

// squareTexts holds, for every square of the largest board, its /switch query and its
// label per state. Built once: a page then shares these strings instead of formatting
// them again for every square of every response.
var squareTexts = buildSquareTexts()

// squareText is one square's precomputed strings: its query and its label for each
// state (index 0 off, 1 on).
type squareText struct {
	query string
	label [2]string
}

// buildSquareTexts formats every square's strings, for boards up to grid.MaxDim.
func buildSquareTexts() [grid.MaxDim][grid.MaxDim]squareText {
	var texts [grid.MaxDim][grid.MaxDim]squareText
	for row := range grid.MaxDim {
		for col := range grid.MaxDim {
			r, c := strconv.Itoa(row), strconv.Itoa(col)
			position := "Row " + r + ", column " + c + ", "
			texts[row][col] = squareText{
				query: fieldRow + "=" + r + "&" + fieldCol + "=" + c,
				label: [2]string{position + "off", position + "on"},
			}
		}
	}
	return texts
}

// boardView turns board (rows of 0/1 states, at most grid.MaxDim square) into the rows
// of squares webui/grid.html renders. All squares share one backing array.
func boardView(board [][]int) [][]squareView {
	squares := make([]squareView, 0, len(board)*len(board))
	rows := make([][]squareView, len(board))
	for row, states := range board {
		start := len(squares)
		for col, state := range states {
			text := &squareTexts[row][col]
			squares = append(squares, squareView{State: state, Label: text.label[state], Query: text.query})
		}
		rows[row] = squares[start:len(squares):len(squares)]
	}
	return rows
}
