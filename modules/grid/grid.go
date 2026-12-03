// Package grid implements the switch-toggle puzzle board: a square grid of
// two-state cells where switching one cell also flips its neighbors according to
// a configurable pattern (self, orthogonal, and/or diagonal).
package grid

import (
	cryptorand "crypto/rand"
	"encoding/binary"
	"fmt"
	"log/slog"
	"math/rand"
	"sort"
	"strings"
	"time"

	utils "goSwitch/modules/utils"
)

type Grid struct {
	Dim          int
	neighborhood []int
	grid         []int
	solution     []int
	moveHistory  []int
	rand         *rand.Rand
}

// maxInitAttempts bounds the "regenerate until not already won" retry loop in
// NewGrid. For any neighborhood that is not Degenerate a random board is rarely
// already won, so the cap is only a guard against spinning forever on a degenerate
// one a caller failed to reject.
const maxInitAttempts = 1000

// randSeed returns a seed sourced from crypto/rand rather than time.Now().UnixNano(),
// so two Grids created in the same process at nearly the same instant (e.g. two
// sessions Reset concurrently) can't end up with identical "random" boards/solutions --
// a real risk with a coarse, clock-based seed under concurrent creation. Falls back to
// the clock only if crypto/rand is ever unavailable, since this is puzzle shuffling, not
// a security-sensitive use of randomness.
func randSeed() int64 {
	var buf [8]byte
	if _, err := cryptorand.Read(buf[:]); err != nil {
		return time.Now().UnixNano()
	}
	return int64(binary.LittleEndian.Uint64(buf[:])) //nolint:gosec // puzzle shuffling, not security-sensitive
}

// NewGrid builds a dim x dim board using neighborhood as the active toggle patterns,
// scrambled by a random sequence of Switch moves that GetPossibleSolution reports.
// dim must be >= 1: dim <= 0 panics, and dim == 1 is a trivial single-cell board that
// is always won. Callers must reject Degenerate (dim, neighborhood) pairs first: no
// unsolved board exists for them, so NewGrid gives up after maxInitAttempts and
// returns an already-won one.
func NewGrid(dim int, neighborhood []int) *Grid {
	g := &Grid{
		Dim:          dim,
		neighborhood: neighborhood,
		grid:         make([]int, dim*dim),
		rand:         rand.New(rand.NewSource(randSeed())), //nolint:gosec // puzzle shuffling, not security-sensitive; the seed itself comes from crypto/rand
	}

	g.initGame()
	for attempts := 0; g.CheckWin() && attempts < maxInitAttempts; attempts++ {
		g.initGame()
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

func (g *Grid) initGame() {
	gridSize := g.Dim * g.Dim
	hits := make([]int, gridSize)

	start := g.rand.Intn(2)

	for pos := range gridSize {
		g.grid[pos] = start
		hits[pos] = pos
	}

	g.rand.Shuffle(gridSize, func(i, j int) {
		hits[i], hits[j] = hits[j], hits[i]
	})

	randIndex := g.rand.Intn(gridSize)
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

func (g *Grid) checkOOB(x, y int) bool {
	return (0 <= x && x < g.Dim) && (0 <= y && y < g.Dim)
}

// orthogonalOffsets and diagonalOffsets are the (dx, dy) pairs for the "4" (plus-shaped)
// and "8" (diagonal) neighborhood patterns, relative to the switched cell.
var (
	orthogonalOffsets = [][2]int{{1, 0}, {0, 1}, {-1, 0}, {0, -1}}
	diagonalOffsets   = [][2]int{{1, 1}, {-1, -1}, {1, -1}, {-1, 1}}
)

// neighborsAt returns the in-bounds cells at (x,y)+offset for each offset, discarding
// any that fall off the board.
func (g *Grid) neighborsAt(x, y int, offsets [][2]int) [][2]int {
	coordsToSwitch := [][2]int{}
	for _, off := range offsets {
		nx, ny := x+off[0], y+off[1]
		if g.checkOOB(nx, ny) {
			coordsToSwitch = append(coordsToSwitch, [2]int{nx, ny})
		}
	}
	return coordsToSwitch
}

func (g *Grid) Switch(pos int) {
	x, y := g.coordFlatToCart(pos)

	if !g.checkOOB(x, y) {
		return
	}

	var coordsToSwitch [][2]int
	for _, val := range g.neighborhood {
		switch val {
		case 0:
			coordsToSwitch = append(coordsToSwitch, [2]int{x, y})
		case 4:
			coordsToSwitch = append(coordsToSwitch, g.neighborsAt(x, y, orthogonalOffsets)...)
		case 8:
			coordsToSwitch = append(coordsToSwitch, g.neighborsAt(x, y, diagonalOffsets)...)
		}
	}
	for _, coord := range coordsToSwitch {
		g.grid[coord[0]+g.Dim*coord[1]] = 1 - g.grid[coord[0]+g.Dim*coord[1]]
	}
}

// GetGrid returns a defensive copy of the board, safe to read after the caller
// releases whatever lock was guarding this Grid.
func (g *Grid) GetGrid() [][]int {
	customGrid := make([][]int, g.Dim)
	for idx := 0; idx < g.Dim; idx++ {
		row := make([]int, g.Dim)
		copy(row, g.grid[g.Dim*idx:(idx+1)*g.Dim])
		customGrid[idx] = row
	}
	return customGrid
}

func (g *Grid) GetPossibleSolution() []int {
	return append([]int(nil), g.solution...)
}

func (g *Grid) GetPreviousMoves() []int {
	return append([]int(nil), g.moveHistory...)
}

// RecordMove toggles pos's membership in the move history rather than always
// appending it. Switch's own effects are self-inverse and commute (fixed
// 1-val flips over a fixed neighborhood for this Grid's lifetime), so switching the
// same pos twice always cancels out on the board regardless of what happened in
// between -- this keeps the recorded history matching the set of moves that still
// have a net effect, in the order they last took effect, instead of growing
// unboundedly every time a player reclicks the same cell.
func (g *Grid) RecordMove(pos int) {
	for i, m := range g.moveHistory {
		if m == pos {
			g.moveHistory = append(g.moveHistory[:i], g.moveHistory[i+1:]...)
			return
		}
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

func (g *Grid) CheckWin() bool {
	sum := 0
	for _, val := range g.grid {
		sum += val
	}
	return sum == 0 || sum == g.Dim*g.Dim
}

func (g *Grid) PrettyPrintGrid() {
	var sb strings.Builder

	sb.WriteString("Game Layout:\n")
	for _, row := range g.GetGrid() {
		for _, cell := range row {
			fmt.Fprintf(&sb, "%d ", cell)
		}
		sb.WriteString("\n")
	}

	slog.Debug(sb.String(), utils.FuncAttrKey, utils.Caller())
}
