// Package grid implements the switch-toggle puzzle board: a square grid of
// two-state cells where switching one cell also flips its neighbors according to
// a configurable pattern (self, orthogonal, and/or diagonal).
package grid

import (
	"math/rand/v2"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Neighborhood patterns: which squares around the switched one also flip.
const (
	// PatternSelf flips the switched square itself.
	PatternSelf = 0
	// PatternOrthogonal flips the up to four squares sharing a side with it.
	PatternOrthogonal = 4
	// PatternDiagonal flips the up to four squares sharing only a corner with it.
	PatternDiagonal = 8
)

// SupportedPatterns lists every pattern Switch understands, for validating settings.
var SupportedPatterns = []int{PatternSelf, PatternOrthogonal, PatternDiagonal}

// MinDim and MaxDim bound the board sizes the game deals: below MinDim there is no
// puzzle, above MaxDim the board no longer fits the page.
const (
	MinDim = 2
	MaxDim = 5
)

// Grid is one game's board: its squares, the patterns a switch flips, the solution
// it was dealt with and the moves played since. It is not safe for concurrent use.
type Grid struct {
	Dim          int // the board's side, in squares
	neighborhood []int
	grid         []int
	solution     []int
	moveHistory  []int
}

// maxInitAttempts bounds the "regenerate until not already won" retry loop in
// NewGrid. For any neighborhood that is not Degenerate a random board is rarely
// already won, so the cap is only a guard against spinning forever on a degenerate
// one a caller failed to reject.
const maxInitAttempts = 1000

// runtimeSource is a rand.Source over math/rand/v2's process-wide generator, which is
// seeded randomly at startup and safe for concurrent use: no per-grid seeding needed,
// and concurrently created grids can't share a sequence.
type runtimeSource struct{}

// Uint64 returns a value from the process-wide generator.
func (runtimeSource) Uint64() uint64 {
	return rand.Uint64() //nolint:gosec // puzzle shuffling, not security-sensitive
}

// NewGrid builds a dim x dim board using neighborhood as the active toggle patterns,
// scrambled by a random sequence of Switch moves that Solution reports.
// dim must be >= 1: dim <= 0 panics, and dim == 1 is a trivial single-cell board that
// is always won. Callers must reject Degenerate (dim, neighborhood) pairs first: no
// unsolved board exists for them, so NewGrid gives up after maxInitAttempts and
// returns an already-won one.
func NewGrid(dim int, neighborhood []int) *Grid {
	return newGrid(dim, neighborhood, rand.New(runtimeSource{})) //nolint:gosec // puzzle shuffling, not security-sensitive
}

// newGrid is NewGrid drawing from rng, so tests can deal reproducible boards.
func newGrid(dim int, neighborhood []int, rng *rand.Rand) *Grid {
	g := &Grid{
		Dim:          dim,
		neighborhood: neighborhood,
		grid:         make([]int, dim*dim),
	}

	g.initGame(rng)
	for attempts := 0; g.CheckWin() && attempts < maxInitAttempts; attempts++ {
		g.initGame(rng)
	}

	return g
}

// Degenerate reports whether no puzzle can be dealt for dim and neighborhood: every
// Switch flips either nothing or the whole board, so every reachable board is already
// won. That covers an empty neighborhood and, on a 2x2 board, all three patterns at
// once (each switch then flips all four squares).
func Degenerate(dim int, neighborhood []int) bool {
	probe := &Grid{Dim: dim, neighborhood: neighborhood, grid: make([]int, dim*dim)}
	for pos := range probe.grid {
		probe.Switch(pos)
		if !probe.CheckWin() {
			return false
		}
		probe.Switch(pos) // Switch is self-inverse: back to the all-zero probe
	}
	return true
}

// initGame deals a board: every square starts in the same random state, then a random
// subset of squares (the solution) is switched.
func (g *Grid) initGame(rng *rand.Rand) {
	gridSize := g.Dim * g.Dim
	hits := make([]int, gridSize)

	start := rng.IntN(2)

	for pos := range gridSize {
		g.grid[pos] = start
		hits[pos] = pos
	}

	rng.Shuffle(gridSize, func(i, j int) {
		hits[i], hits[j] = hits[j], hits[i]
	})

	randIndex := rng.IntN(gridSize)
	g.solution = hits[:randIndex]
	sort.Ints(g.solution)

	for _, hit := range g.solution {
		g.Switch(hit)
	}
}

// coordFlatToCart converts a flat board position into (x, y) cartesian coordinates.
func (g *Grid) coordFlatToCart(pos int) (int, int) {
	if pos >= len(g.grid) {
		return -1, -1
	}
	return pos % g.Dim, pos / g.Dim
}

// checkOOB reports whether (x, y) lies on the board.
func (g *Grid) checkOOB(x, y int) bool {
	return (0 <= x && x < g.Dim) && (0 <= y && y < g.Dim)
}

// orthogonalOffsets and diagonalOffsets are the (dx, dy) pairs PatternOrthogonal and
// PatternDiagonal flip, relative to the switched square.
var (
	orthogonalOffsets = [][2]int{{1, 0}, {0, 1}, {-1, 0}, {0, -1}}
	diagonalOffsets   = [][2]int{{1, 1}, {-1, -1}, {1, -1}, {-1, 1}}
)

// flipOffsets flips every in-bounds cell at (x,y)+offset, in place.
func (g *Grid) flipOffsets(x, y int, offsets [][2]int) {
	for _, off := range offsets {
		nx, ny := x+off[0], y+off[1]
		if g.checkOOB(nx, ny) {
			g.grid[nx+g.Dim*ny] ^= 1
		}
	}
}

// Switch flips the square at pos and its neighbors per the active patterns; an
// out-of-range pos is ignored. Flips happen in place, with no allocation.
func (g *Grid) Switch(pos int) {
	x, y := g.coordFlatToCart(pos)

	if !g.checkOOB(x, y) {
		return
	}

	for _, val := range g.neighborhood {
		switch val {
		case PatternSelf:
			g.grid[x+g.Dim*y] ^= 1
		case PatternOrthogonal:
			g.flipOffsets(x, y, orthogonalOffsets)
		case PatternDiagonal:
			g.flipOffsets(x, y, diagonalOffsets)
		}
	}
}

// Board returns a copy of the board as rows of square states (0 or 1), safe to read
// after the caller releases whatever lock was guarding this Grid.
func (g *Grid) Board() [][]int {
	board := make([][]int, g.Dim)
	for row := range board {
		board[row] = slices.Clone(g.grid[row*g.Dim : (row+1)*g.Dim])
	}
	return board
}

// Solution returns a copy of the moves the board was dealt with, in ascending order
// (nil if none): switching each of them once solves the fresh board.
func (g *Grid) Solution() []int {
	return append([]int(nil), g.solution...)
}

// Moves returns a copy of the recorded moves still in effect (see RecordMove), oldest
// first, or nil when there are none.
func (g *Grid) Moves() []int {
	return append([]int(nil), g.moveHistory...)
}

// RecordMove toggles pos's membership in the move history rather than appending it:
// switches are self-inverse and commute, so switching a square twice cancels out
// whatever happened in between. The history then holds exactly the moves still in
// effect, in the order they last took effect, and never grows past the board size.
func (g *Grid) RecordMove(pos int) {
	if i := slices.Index(g.moveHistory, pos); i >= 0 {
		g.moveHistory = slices.Delete(g.moveHistory, i, i+1)
		return
	}
	g.moveHistory = append(g.moveHistory, pos)
}

// PopLastMove removes and returns the most recently recorded move (the one a
// RevertMove should undo next). ok is false if there's nothing to revert.
func (g *Grid) PopLastMove() (pos int, ok bool) {
	if len(g.moveHistory) == 0 {
		return 0, false
	}
	last := len(g.moveHistory) - 1
	pos = g.moveHistory[last]
	g.moveHistory = g.moveHistory[:last]
	return pos, true
}

// CheckWin reports whether the board is won: every square in the same state.
func (g *Grid) CheckWin() bool {
	sum := 0
	for _, val := range g.grid {
		sum += val
	}
	return sum == 0 || sum == g.Dim*g.Dim
}

// String renders the board one row per line, squares separated by spaces, for debug
// logs.
func (g *Grid) String() string {
	var sb strings.Builder
	sb.Grow(2 * len(g.grid))
	for pos, cell := range g.grid {
		if pos > 0 {
			sep := byte(' ')
			if pos%g.Dim == 0 {
				sep = '\n'
			}
			sb.WriteByte(sep)
		}
		sb.WriteString(strconv.Itoa(cell))
	}
	return sb.String()
}
