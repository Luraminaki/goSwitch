package template

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mustNew parses the templates matching pattern, failing the test on error.
func mustNew(t *testing.T, pattern string) *Renderer {
	t.Helper()
	renderer, err := New(pattern)
	if err != nil {
		t.Fatalf("New(%q) = %v, want nil", pattern, err)
	}
	return renderer
}

// TestRenderEscapesHTML is a regression test: the renderer must use html/template
// (which context-escapes output) rather than text/template (which does not), since
// rendered pages echo back user-supplied error text verbatim into the page.
func TestRenderEscapesHTML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "greeting.html")

	content := `{{ define "greeting" }}<textarea>{{ .Message }}</textarea>{{ end }}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("failed to write temp template: %v", err)
	}

	renderer := mustNew(t, filepath.Join(dir, "*.html"))

	var buf bytes.Buffer
	data := map[string]any{"Message": `</textarea><script>alert(1)</script>`}
	if err := renderer.Render(&buf, "greeting", data, nil); err != nil {
		t.Fatalf("Render() returned an error: %v", err)
	}

	out := buf.String()
	if strings.Contains(out, "<script>") {
		t.Fatalf("Render() did not escape unsafe content, got: %s", out)
	}
	if !strings.Contains(out, "&lt;script&gt;") {
		t.Fatalf("Render() output does not contain the expected escaped form, got: %s", out)
	}
}

// TestRenderSubstitutesData checks a template renders with its data filled in.
func TestRenderSubstitutesData(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hello.html")

	content := `{{ define "hello" }}Hello, {{ .Name }}!{{ end }}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("failed to write temp template: %v", err)
	}

	renderer := mustNew(t, filepath.Join(dir, "*.html"))

	var buf bytes.Buffer
	if err := renderer.Render(&buf, "hello", map[string]any{"Name": "goSwitch"}, nil); err != nil {
		t.Fatalf("Render() returned an error: %v", err)
	}

	if got, want := buf.String(), "Hello, goSwitch!"; got != want {
		t.Fatalf("Render() = %q, want %q", got, want)
	}
}

// TestNewReportsParseErrors checks a broken template is returned as an error instead of
// ending the process.
func TestNewReportsParseErrors(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "broken.html"), []byte(`{{ define "broken" }}{{ .Name`), 0o600); err != nil {
		t.Fatalf("failed to write temp template: %v", err)
	}

	if _, err := New(filepath.Join(dir, "*.html")); err == nil {
		t.Fatal("New() on an unterminated action = nil, want a parse error")
	}
}

// TestNewReportsUnmatchedPattern checks a pattern matching no file is an error: an app
// started from the wrong directory must not run without its pages.
func TestNewReportsUnmatchedPattern(t *testing.T) {
	if _, err := New(filepath.Join(t.TempDir(), "*.html")); err == nil {
		t.Fatal("New() with a pattern matching nothing = nil, want an error")
	}
}
