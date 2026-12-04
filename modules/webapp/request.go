// Request parsing: turning a request's form or query values into typed game settings.

package webapp

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strconv"

	"github.com/labstack/echo/v4"

	grid "goSwitch/modules/grid"
	logging "goSwitch/modules/logging"
)

// Request fields the game reads: /reset's form and /switch's query string.
const (
	fieldDim          = "dim"
	fieldNeighborhood = "neighborhood"
	fieldCheat        = "cheat"
	fieldRow          = "row"
	fieldCol          = "col"
)

// errSwitchOutOfBounds reports a /switch square outside the session's current board.
var errSwitchOutOfBounds = errors.New("row/col out of bounds for the current board")

// readResetForm reads /reset's settings from the request's form (see parseReset).
func readResetForm(c echo.Context, available []int) (resetSettings, error) {
	form, err := c.FormParams()
	if err != nil {
		return resetSettings{}, err
	}
	debugReceived(form)
	return parseReset(form, available)
}

// readSwitchQuery reads the square /switch targets from the request's query string.
func readSwitchQuery(c echo.Context) (row, col int, err error) {
	query := c.QueryParams()
	debugReceived(query)
	return parseRowCol(query)
}

// debugReceived logs a request's fields when Debug logging is on.
func debugReceived(values url.Values) {
	if debugEnabled() {
		slog.Debug(fmt.Sprintf("Data received: %v", values), logging.FuncAttrKey, logging.Caller())
	}
}

// resetSettings are the game settings a /reset request asks for.
type resetSettings struct {
	dim          int
	neighborhood []int
	cheat        bool
}

// parseReset reads /reset's fields from values. The neighborhood must only hold
// patterns from available, and the (dim, neighborhood) pair must deal a real puzzle.
func parseReset(values url.Values, available []int) (resetSettings, error) {
	dim, err := parseDim(values)
	if err != nil {
		return resetSettings{}, err
	}
	neighborhood, err := parseNeighborhood(values, available)
	if err != nil {
		return resetSettings{}, err
	}
	if grid.Degenerate(dim, neighborhood) {
		return resetSettings{}, fmt.Errorf(
			"pattern %v on a %dx%d board flips every square at once, so no puzzle can be dealt; pick another size or pattern",
			neighborhood, dim, dim)
	}
	cheat, err := parseCheat(values)
	if err != nil {
		return resetSettings{}, err
	}
	return resetSettings{dim: dim, neighborhood: neighborhood, cheat: cheat}, nil
}

// parseDim reads the board size, which must lie in [grid.MinDim, grid.MaxDim].
func parseDim(values url.Values) (int, error) {
	dim, err := parseIntField(values, fieldDim)
	if err != nil {
		return 0, err
	}
	if dim < grid.MinDim || dim > grid.MaxDim {
		return 0, fmt.Errorf("dim ∈ [%d, %d]", grid.MinDim, grid.MaxDim)
	}
	return dim, nil
}

// parseNeighborhood reads the toggle patterns. Each must be a member of available (the
// patterns the server is configured with) and appear once: otherwise the checkboxes
// rendered from the session and the board actually dealt could disagree.
func parseNeighborhood(values url.Values, available []int) ([]int, error) {
	raw := values[fieldNeighborhood]
	if len(raw) == 0 {
		return nil, missingField(fieldNeighborhood)
	}

	neighborhood := make([]int, 0, len(raw))
	for _, s := range raw {
		pattern, err := atoiField(fieldNeighborhood, s)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(available, pattern) {
			return nil, fmt.Errorf("'%s' value %d is not a supported pattern", fieldNeighborhood, pattern)
		}
		if slices.Contains(neighborhood, pattern) {
			return nil, fmt.Errorf("'%s' value %d is duplicated", fieldNeighborhood, pattern)
		}
		neighborhood = append(neighborhood, pattern)
	}
	return neighborhood, nil
}

// parseCheat reads the optional cheat flag: absent means false, any non-zero number true.
func parseCheat(values url.Values) (bool, error) {
	if len(values[fieldCheat]) == 0 {
		return false, nil
	}
	cheat, err := atoiField(fieldCheat, values[fieldCheat][0])
	if err != nil {
		return false, err
	}
	return cheat != 0, nil
}

// parseRowCol reads the square /switch targets. Its bounds depend on the session's
// board, so the caller checks them under the session lock.
func parseRowCol(values url.Values) (row, col int, err error) {
	if row, err = parseIntField(values, fieldRow); err != nil {
		return 0, 0, err
	}
	if col, err = parseIntField(values, fieldCol); err != nil {
		return 0, 0, err
	}
	return row, col, nil
}

// parseIntField reads the required integer field key, from its first value.
func parseIntField(values url.Values, key string) (int, error) {
	raw := values[key]
	if len(raw) == 0 {
		return 0, missingField(key)
	}
	return atoiField(key, raw[0])
}

// atoiField converts raw, a value of the field key, to an int. Its error names the field
// and the value the player sent, rather than strconv's internals.
func atoiField(key, raw string) (int, error) {
	n, err := strconv.Atoi(raw)
	switch {
	case errors.Is(err, strconv.ErrRange):
		return 0, fmt.Errorf("'%s' is out of range, got %q", key, raw)
	case err != nil:
		return 0, fmt.Errorf("'%s' must be an integer, got %q", key, raw)
	}
	return n, nil
}

// toggleSequence returns, for each pattern of available, whether neighborhood enables
// it: the checkbox states the configuration form renders.
func toggleSequence(neighborhood, available []int) []bool {
	toggles := make([]bool, len(available))
	for i, pattern := range available {
		toggles[i] = slices.Contains(neighborhood, pattern)
	}
	return toggles
}

// missingField reports that the required field key is absent.
func missingField(key string) error {
	return fmt.Errorf("'%s' key missing", key)
}
