package webapp

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestNewWebAppReportsConfigErrors checks a config that cannot be loaded is returned as
// an error naming the cause, instead of ending the process.
func TestNewWebAppReportsConfigErrors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent.json")

	wx, err := NewWebApp(missing)
	if err == nil || !strings.Contains(err.Error(), "loading the config") {
		t.Fatalf("NewWebApp() with a missing config = (%v, %v), want a config error", wx, err)
	}
}

// TestNewWebAppReportsTemplateErrors checks starting without the page templates is an
// error rather than a server that fails on every request.
func TestNewWebAppReportsTemplateErrors(t *testing.T) {
	configPath := writeTestConfig(t, nil)
	t.Chdir(t.TempDir())

	wx, err := NewWebApp(configPath)
	if err == nil || !strings.Contains(err.Error(), "loading the page templates") {
		t.Fatalf("NewWebApp() without webui/ = (%v, %v), want a template error", wx, err)
	}
}
