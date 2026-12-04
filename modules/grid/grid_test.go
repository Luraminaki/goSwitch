package grid

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

// boardsPerCombination is how many boards each (dim, neighborhood) pair deals in the
// solvability test: enough to hit the retry loop and varied solution lengths.
const boardsPerCombination = 20

// Fixed PCG seeds: any values work, fixed ones make every dealt board reproducible.
const (
	testSeedHi = 2026
	testSeedLo = 12
)

// newTestRand returns a generator with the fixed test seeds.
func newTestRand() *rand.Rand {
	return rand.New(rand.NewPCG(testSeedHi, testSeedLo)) //nolint:gosec // reproducible test boards need a seeded, non-crypto generator
}

// allNeighborhoods lists every non-empty combination of the supported patterns.
var allNeighborhoods = [][]int{
	{PatternSelf}, {PatternOrthogonal}, {PatternDiagonal},
	{PatternSelf, PatternOrthogonal}, {PatternSelf, PatternDiagonal}, {PatternOrthogonal, PatternDiagonal},
	SupportedPatterns,
}

// TestNewGridBoardsAreSolvable is a regression test for unwinnable boards: every board
// dealt for a non-degenerate pair must be unsolved, well-formed, and solved by its own
// Solution. The old degenerate fallback flipped one raw cell and returned an
// empty solution for a board no move sequence could solve.
func TestNewGridBoardsAreSolvable(t *testing.T) {
	rng := newTestRand()
	for dim := 2; dim <= 5; dim++ {
		for _, neighborhood := range allNeighborhoods {
			if Degenerate(dim, neighborhood) {
				continue
			}
			for range boardsPerCombination {
				assertSolvableBoard(t, newGrid(dim, neighborhood, rng), dim, neighborhood)
			}
		}
	}
}

// assertSolvableBoard checks g is a dim x dim unsolved board whose sorted, in-range
// solution solves it.
func assertSolvableBoard(t *testing.T, g *Grid, dim int, neighborhood []int) {
	t.Helper()

	if board := g.Board(); g.Dim != dim || len(board) != dim || len(board[0]) != dim {
		t.Fatalf("dim=%d: got board %v (Dim=%d)", dim, board, g.Dim)
	}
	if g.CheckWin() {
		t.Fatalf("dim=%d neighborhood=%v: NewGrid dealt an already-won board", dim, neighborhood)
	}

	solution := g.Solution()
	if !slices.IsSorted(solution) {
		t.Fatalf("solution %v is not sorted ascending", solution)
	}
	for _, pos := range solution {
		if pos < 0 || pos >= dim*dim {
			t.Fatalf("solution position %d out of range for dim=%d", pos, dim)
		}
		g.Switch(pos)
	}
	if !g.CheckWin() {
		t.Fatalf("dim=%d neighborhood=%v: solution %v does not solve the board, left: %v",
			dim, neighborhood, solution, g.Board())
	}
}

// TestNewGridIsReproducibleFromItsSource checks dealing depends only on the random
// source, which is what lets the tests above be deterministic.
func TestNewGridIsReproducibleFromItsSource(t *testing.T) {
	first := newGrid(4, []int{PatternSelf, PatternOrthogonal}, newTestRand())
	second := newGrid(4, []int{PatternSelf, PatternOrthogonal}, newTestRand())

	if !slices.Equal(first.grid, second.grid) || !slices.Equal(first.solution, second.solution) {
		t.Fatalf("same seed dealt different boards: %v / %v vs %v / %v", first.grid, first.solution, second.grid, second.solution)
	}
}

// TestDegenerate pins down exactly which pairs Degenerate rejects: the brute-force
// GF(2) analysis found only empty neighborhoods and dim=2 with every pattern.
func TestDegenerate(t *testing.T) {
	for dim := 2; dim <= 5; dim++ {
		if !Degenerate(dim, []int{}) {
			t.Errorf("Degenerate(%d, []) = false, want true", dim)
		}
		for _, neighborhood := range allNeighborhoods {
			want := dim == 2 && len(neighborhood) == 3
			if got := Degenerate(dim, neighborhood); got != want {
				t.Errorf("Degenerate(%d, %v) = %v, want %v", dim, neighborhood, got, want)
			}
		}
	}
}

// TestSwitchAtCorner exercises switchV4/switchV8's OOB-clipping logic, which the
// center-of-a-3x3-grid cases used elsewhere in this file can't reach: a corner has
// fewer than 4 orthogonal/diagonal neighbors, so clipping bugs are only visible here.
func TestSwitchAtCorner(t *testing.T) {
	tests := []struct {
		name         string
		neighborhood []int
		want         []int
	}{
		{"self", []int{PatternSelf}, []int{1, 0, 0, 0, 0, 0, 0, 0, 0}},
		{"orthogonal", []int{PatternOrthogonal}, []int{0, 1, 0, 1, 0, 0, 0, 0, 0}},
		{"diagonal", []int{PatternDiagonal}, []int{0, 0, 0, 0, 1, 0, 0, 0, 0}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := &Grid{Dim: 3, neighborhood: tt.neighborhood, grid: make([]int, 9)}
			g.Switch(0) // top-left corner
			assertGrid(t, g, tt.want)
		})
	}
}

// TestNewGridNeverHangsOnDegenerateNeighborhood is a regression test: no unsolved
// board exists for dim=2 with every pattern, so NewGrid must give up after
// maxInitAttempts instead of spinning forever.
func TestNewGridNeverHangsOnDegenerateNeighborhood(t *testing.T) {
	const watchdog = 2 * time.Second // far above the few milliseconds 1000 attempts take
	done := make(chan struct{})

	go func() {
		NewGrid(2, SupportedPatterns)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(watchdog):
		t.Fatal("NewGrid hung on a degenerate (dim=2, every pattern) configuration")
	}
}

// TestSwitchSelfNeighborhood checks PatternSelf flips only the switched square.
func TestSwitchSelfNeighborhood(t *testing.T) {
	g := &Grid{Dim: 3, neighborhood: []int{PatternSelf}, grid: make([]int, 9)}

	g.Switch(4) // center of a 3x3 grid

	want := []int{0, 0, 0, 0, 1, 0, 0, 0, 0}
	assertGrid(t, g, want)
}

// TestSwitchPlusNeighborhood checks PatternOrthogonal flips the four side neighbors only.
func TestSwitchPlusNeighborhood(t *testing.T) {
	g := &Grid{Dim: 3, neighborhood: []int{PatternOrthogonal}, grid: make([]int, 9)}

	g.Switch(4) // center: flips its 4 orthogonal neighbors, not itself

	want := []int{0, 1, 0, 1, 0, 1, 0, 1, 0}
	assertGrid(t, g, want)
}

// TestSwitchDiagonalNeighborhood checks PatternDiagonal flips the four corner neighbors only.
func TestSwitchDiagonalNeighborhood(t *testing.T) {
	g := &Grid{Dim: 3, neighborhood: []int{PatternDiagonal}, grid: make([]int, 9)}

	g.Switch(4) // center: flips its 4 diagonal neighbors, not itself

	want := []int{1, 0, 1, 0, 0, 0, 1, 0, 1}
	assertGrid(t, g, want)
}

// TestSwitchCombinedNeighborhoods checks every pattern at once flips the whole 3x3 board.
func TestSwitchCombinedNeighborhoods(t *testing.T) {
	g := &Grid{Dim: 3, neighborhood: SupportedPatterns, grid: make([]int, 9)}

	g.Switch(4) // self + orthogonal + diagonal covers every cell of a 3x3 grid

	want := []int{1, 1, 1, 1, 1, 1, 1, 1, 1}
	assertGrid(t, g, want)
}

// TestSwitchOutOfBoundsIsNoOp checks a position off the board changes nothing.
func TestSwitchOutOfBoundsIsNoOp(t *testing.T) {
	for _, pos := range []int{-1, -100, 9, 100} {
		g := &Grid{Dim: 3, neighborhood: SupportedPatterns, grid: make([]int, 9)}

		g.Switch(pos)

		assertGrid(t, g, make([]int, 9))
	}
}

// TestBoardReturnsDefensiveCopy checks mutating Board's result leaves the grid intact.
func TestBoardReturnsDefensiveCopy(t *testing.T) {
	g := &Grid{Dim: 2, grid: []int{1, 0, 0, 1}}

	board := g.Board()
	board[0][0] = 99
	board[1][1] = 42

	if g.grid[0] != 1 || g.grid[3] != 1 {
		t.Fatalf("mutating Board()'s result affected the underlying grid: %v", g.grid)
	}
}

// TestSolutionReturnsDefensiveCopy checks mutating Solution's result leaves the grid intact.
func TestSolutionReturnsDefensiveCopy(t *testing.T) {
	g := &Grid{solution: []int{1, 2, 3}}

	sol := g.Solution()
	sol[0] = 99

	if g.solution[0] != 1 {
		t.Fatalf("mutating Solution()'s result affected internal state: %v", g.solution)
	}
}

// TestMovesReturnsDefensiveCopy is a regression test: Moves
// must copy g.moveHistory on the way out, matching the other accessors, so a
// caller mutating its result can't reach back in and corrupt internal state.
func TestMovesReturnsDefensiveCopy(t *testing.T) {
	g := &Grid{}

	if moves := g.Moves(); moves != nil {
		t.Fatalf("Moves() on a fresh Grid = %v, want nil", moves)
	}

	g.RecordMove(1)
	g.RecordMove(2)
	g.RecordMove(3)

	moves := g.Moves()
	if len(moves) != 3 || moves[0] != 1 || moves[1] != 2 || moves[2] != 3 {
		t.Fatalf("Moves() = %v, want [1 2 3]", moves)
	}

	moves[0] = 99
	if g.moveHistory[0] != 1 {
		t.Fatalf("mutating Moves()'s result affected internal state: %v", g.moveHistory)
	}
}

// TestRecordMoveTogglesMembership is a regression test for the toggle semantics
// RecordMove exists for: switching the same pos twice cancels out on the board (see
// Switch's doc comment), so the recorded history should reflect that -- a repeat
// entry removes the existing one instead of appending a duplicate -- while leaving
// the relative order of any other still-recorded moves untouched.
func TestRecordMoveTogglesMembership(t *testing.T) {
	g := &Grid{}

	g.RecordMove(0)
	if moves := g.Moves(); len(moves) != 1 || moves[0] != 0 {
		t.Fatalf("after RecordMove(0), moves = %v, want [0]", moves)
	}

	g.RecordMove(4)
	if moves := g.Moves(); len(moves) != 2 || moves[0] != 0 || moves[1] != 4 {
		t.Fatalf("after RecordMove(0), RecordMove(4), moves = %v, want [0 4]", moves)
	}

	// Reclicking 0 (not the most recent entry) should cancel it out, leaving 4 as
	// the sole (and now most recent) still-effective move.
	g.RecordMove(0)
	if moves := g.Moves(); len(moves) != 1 || moves[0] != 4 {
		t.Fatalf("after re-recording 0, moves = %v, want [4]", moves)
	}

	// Re-clicking 4 a third time overall (present once) should remove it entirely.
	g.RecordMove(4)
	if moves := g.Moves(); moves != nil {
		t.Fatalf("after canceling out the only remaining move, moves = %v, want nil", moves)
	}
}

// TestPopLastMove is a regression test for RevertMove's undo semantics: it must pop
// the most recently recorded move and report ok=false once history is empty, rather
// than the old bare-nil-slice check.
func TestPopLastMove(t *testing.T) {
	g := &Grid{}

	if _, ok := g.PopLastMove(); ok {
		t.Fatal("PopLastMove() on a fresh Grid should report ok=false")
	}

	g.RecordMove(1)
	g.RecordMove(2)

	pos, ok := g.PopLastMove()
	if !ok || pos != 2 {
		t.Fatalf("PopLastMove() = (%d, %v), want (2, true)", pos, ok)
	}
	if moves := g.Moves(); len(moves) != 1 || moves[0] != 1 {
		t.Fatalf("after popping 2, moves = %v, want [1]", moves)
	}

	pos, ok = g.PopLastMove()
	if !ok || pos != 1 {
		t.Fatalf("PopLastMove() = (%d, %v), want (1, true)", pos, ok)
	}
	if _, ok := g.PopLastMove(); ok {
		t.Fatal("PopLastMove() on an emptied history should report ok=false")
	}
}

// TestCheckWin checks a board is won exactly when all its squares match.
func TestCheckWin(t *testing.T) {
	tests := []struct {
		name string
		grid []int
		want bool
	}{
		{"all zeros", []int{0, 0, 0, 0}, true},
		{"all ones", []int{1, 1, 1, 1}, true},
		{"mixed", []int{1, 0, 1, 0}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := &Grid{Dim: 2, grid: tt.grid}
			if got := g.CheckWin(); got != tt.want {
				t.Errorf("CheckWin() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestNewGridDimEdgeCases documents NewGrid's behavior at the edges of its exported
// contract (dim=0, dim=1) -- none of these are reachable via the HTTP API, since
// the request parser only accepts [MinDim, MaxDim], but NewGrid itself has no such guard, so this pins
// down the actual behavior for any other caller.
func TestNewGridDimEdgeCases(t *testing.T) {
	t.Run("dim=0 panics", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("NewGrid(0, ...) did not panic (rand.IntN(0) is documented to)")
			}
		}()
		NewGrid(0, []int{PatternSelf})
	})

	t.Run("dim=1 is tautologically always won", func(t *testing.T) {
		g := NewGrid(1, []int{PatternSelf})
		if !g.CheckWin() {
			t.Fatal("dim=1's single cell should always satisfy CheckWin() (sum is always 0 or Dim*Dim)")
		}
	})
}

// TestSwitchWithDuplicateOrUnknownNeighborhood documents Switch's actual behavior for
// neighborhood values outside SupportedPatterns or containing duplicates -- not reachable via the
// HTTP API today (the request parser rejects both), but Switch itself has no
// validation of its own, so this pins down what a direct caller actually gets.
func TestSwitchWithDuplicateOrUnknownNeighborhood(t *testing.T) {
	t.Run("duplicate pattern cancels out to a no-op", func(t *testing.T) {
		g := &Grid{Dim: 3, neighborhood: []int{PatternOrthogonal, PatternOrthogonal}, grid: make([]int, 9)}
		g.Switch(4)
		assertGrid(t, g, make([]int, 9)) // each orthogonal neighbor toggled twice = unchanged
	})

	t.Run("unknown pattern value is silently ignored", func(t *testing.T) {
		g := &Grid{Dim: 3, neighborhood: []int{99}, grid: make([]int, 9)}
		g.Switch(4)
		assertGrid(t, g, make([]int, 9)) // no case in Switch's switch matches 99
	})
}

// assertGrid fails the test unless g's squares, row by row, are want.
func assertGrid(t *testing.T, g *Grid, want []int) {
	t.Helper()

	if len(g.grid) != len(want) {
		t.Fatalf("grid length = %d, want %d", len(g.grid), len(want))
	}
	for i := range want {
		if g.grid[i] != want[i] {
			t.Fatalf("grid = %v, want %v", g.grid, want)
		}
	}
}

// BenchmarkNewGrid measures dealing a board, done for every new session and reset.
func BenchmarkNewGrid(b *testing.B) {
	for _, bc := range []struct {
		dim          int
		neighborhood []int
	}{
		{3, []int{PatternSelf, PatternOrthogonal}},
		{5, []int{PatternSelf, PatternOrthogonal}},
		{5, SupportedPatterns},
	} {
		b.Run(fmt.Sprintf("dim%d_%v", bc.dim, bc.neighborhood), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				NewGrid(bc.dim, bc.neighborhood)
			}
		})
	}
}

// BenchmarkSwitch measures one switch on the largest board with every pattern.
func BenchmarkSwitch(b *testing.B) {
	g := &Grid{Dim: 5, neighborhood: SupportedPatterns, grid: make([]int, 25)}
	b.ReportAllocs()
	for b.Loop() {
		g.Switch(12) // the center: every pattern flips its full neighborhood
	}
}

// TestString checks the board renders row by row, squares separated by spaces.
func TestString(t *testing.T) {
	g := &Grid{Dim: 3, grid: []int{1, 0, 0, 0, 1, 0, 1, 1, 1}}
	if got, want := g.String(), "1 0 0\n0 1 0\n1 1 1"; got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}
