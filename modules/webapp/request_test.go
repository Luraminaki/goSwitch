package webapp

import (
	"net/url"
	"slices"
	"testing"

	grid "goSwitch/modules/grid"
)

// overflowInt is a number strconv.Atoi rejects with strconv.ErrRange.
const overflowInt = "99999999999999999999"

// checkErr fails the test unless err's text is want, where "" means no error.
func checkErr(t *testing.T, call string, err error, want string) {
	t.Helper()
	got := ""
	if err != nil {
		got = err.Error()
	}
	if got != want {
		t.Errorf("%s error = %q, want %q", call, got, want)
	}
}

// TestParseDim checks the board size is read, range-checked and its errors reported.
func TestParseDim(t *testing.T) {
	for _, tc := range []struct {
		name    string
		values  url.Values
		want    int
		wantErr string
	}{
		{"valid", url.Values{fieldDim: {"3"}}, 3, ""},
		{"lowest", url.Values{fieldDim: {"2"}}, 2, ""},
		{"highest", url.Values{fieldDim: {"5"}}, 5, ""},
		{"missing key", url.Values{}, 0, "'dim' key missing"},
		{"key without value", url.Values{fieldDim: {}}, 0, "'dim' key missing"},
		{"not a number", url.Values{fieldDim: {"abc"}}, 0, `strconv.Atoi: parsing "abc": invalid syntax`},
		{"below range", url.Values{fieldDim: {"1"}}, 0, "dim ∈ [2, 5]"},
		{"above range", url.Values{fieldDim: {"6"}}, 0, "dim ∈ [2, 5]"},
		{"overflow", url.Values{fieldDim: {overflowInt}}, 0, `strconv.Atoi: parsing "99999999999999999999": value out of range`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseDim(tc.values)
			checkErr(t, "parseDim()", err, tc.wantErr)
			if got != tc.want {
				t.Errorf("parseDim() = %d, want %d", got, tc.want)
			}
		})
	}
}

// TestParseNeighborhood checks the patterns are read and unknown or repeated ones refused.
func TestParseNeighborhood(t *testing.T) {
	for _, tc := range []struct {
		name    string
		values  url.Values
		want    []int
		wantErr string
	}{
		{"single", url.Values{fieldNeighborhood: {"4"}}, []int{4}, ""},
		{"several", url.Values{fieldNeighborhood: {"0", "8"}}, []int{0, 8}, ""},
		{"missing key", url.Values{}, nil, "'neighborhood' key missing"},
		{"key without value", url.Values{fieldNeighborhood: {}}, nil, "'neighborhood' key missing"},
		{"not a number", url.Values{fieldNeighborhood: {"x"}}, nil, `strconv.Atoi: parsing "x": invalid syntax`},
		{"unsupported", url.Values{fieldNeighborhood: {"99"}}, nil, "'neighborhood' value 99 is not a supported pattern"},
		{"duplicated", url.Values{fieldNeighborhood: {"4", "4"}}, nil, "'neighborhood' value 4 is duplicated"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseNeighborhood(tc.values, grid.SupportedPatterns)
			checkErr(t, "parseNeighborhood()", err, tc.wantErr)
			if !slices.Equal(got, tc.want) {
				t.Errorf("parseNeighborhood() = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestParseCheat checks the optional cheat flag.
func TestParseCheat(t *testing.T) {
	for _, tc := range []struct {
		name    string
		values  url.Values
		want    bool
		wantErr string
	}{
		{"absent is false", url.Values{}, false, ""},
		{"1 is true", url.Values{fieldCheat: {"1"}}, true, ""},
		{"0 is false", url.Values{fieldCheat: {"0"}}, false, ""},
		{"not a number", url.Values{fieldCheat: {"x"}}, false, `strconv.Atoi: parsing "x": invalid syntax`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseCheat(tc.values)
			checkErr(t, "parseCheat()", err, tc.wantErr)
			if got != tc.want {
				t.Errorf("parseCheat() = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestParseRowCol checks /switch's square is read and its errors reported.
func TestParseRowCol(t *testing.T) {
	for _, tc := range []struct {
		name     string
		values   url.Values
		row, col int
		wantErr  string
	}{
		{"valid", url.Values{fieldRow: {"1"}, fieldCol: {"2"}}, 1, 2, ""},
		{"no params at all", url.Values{}, 0, 0, "'row' key missing"},
		{"missing col", url.Values{fieldRow: {"1"}}, 0, 0, "'col' key missing"},
		{"invalid row", url.Values{fieldRow: {"x"}, fieldCol: {"2"}}, 0, 0, `strconv.Atoi: parsing "x": invalid syntax`},
		{"invalid col", url.Values{fieldRow: {"1"}, fieldCol: {"x"}}, 0, 0, `strconv.Atoi: parsing "x": invalid syntax`},
		{"row overflow", url.Values{fieldRow: {overflowInt}, fieldCol: {"2"}}, 0, 0, `strconv.Atoi: parsing "99999999999999999999": value out of range`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row, col, err := parseRowCol(tc.values)
			checkErr(t, "parseRowCol()", err, tc.wantErr)
			if row != tc.row || col != tc.col {
				t.Errorf("parseRowCol() = (%d, %d), want (%d, %d)", row, col, tc.row, tc.col)
			}
		})
	}
}

// TestParseReset checks /reset's fields are read in order and that a board no puzzle
// can be dealt on is refused.
func TestParseReset(t *testing.T) {
	got, err := parseReset(url.Values{fieldDim: {"4"}, fieldNeighborhood: {"0", "4"}, fieldCheat: {"1"}}, grid.SupportedPatterns)
	checkErr(t, "parseReset()", err, "")
	if got.dim != 4 || !slices.Equal(got.neighborhood, []int{0, 4}) || !got.cheat {
		t.Errorf("parseReset() = %+v, want {dim:4 neighborhood:[0 4] cheat:true}", got)
	}

	_, err = parseReset(url.Values{fieldDim: {"2"}, fieldNeighborhood: {"0", "4", "8"}}, grid.SupportedPatterns)
	checkErr(t, "parseReset() on a degenerate board", err,
		"pattern [0 4 8] on a 2x2 board flips every square at once, so no puzzle can be dealt; pick another size or pattern")

	_, err = parseReset(url.Values{fieldDim: {"3"}}, grid.SupportedPatterns)
	checkErr(t, "parseReset() without a neighborhood", err, "'neighborhood' key missing")
}

// TestToggleSequence checks each available pattern is marked by whether it is enabled.
func TestToggleSequence(t *testing.T) {
	got := toggleSequence([]int{grid.PatternSelf, grid.PatternDiagonal}, grid.SupportedPatterns)
	if want := []bool{true, false, true}; !slices.Equal(got, want) {
		t.Errorf("toggleSequence() = %v, want %v", got, want)
	}
}

// TestToggleSequenceIgnoresUnknownPatterns pins that a pattern missing from the
// available list is dropped without error: parseNeighborhood rejects those first.
func TestToggleSequenceIgnoresUnknownPatterns(t *testing.T) {
	got := toggleSequence([]int{grid.PatternSelf, 99}, grid.SupportedPatterns)
	if want := []bool{true, false, false}; !slices.Equal(got, want) {
		t.Errorf("toggleSequence() = %v, want %v", got, want)
	}
}
