package webapp

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestNewReportsConfigErrors checks a config that cannot be loaded is returned as
// an error naming the cause, instead of ending the process.
func TestNewReportsConfigErrors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent.json")

	wx, err := New(missing)
	if err == nil || !strings.Contains(err.Error(), "loading the config") {
		t.Fatalf("New() with a missing config = (%v, %v), want a config error", wx, err)
	}
}
