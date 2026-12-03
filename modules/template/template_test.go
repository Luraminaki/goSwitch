package template

import (
	"bytes"
	"strings"
	"testing"
	"testing/fstest"
)

// pagePattern matches every template file of the test file systems.
const pagePattern = "*.html"

// pageFS is a file system holding one template file, name, with content.
func pageFS(name, content string) fstest.MapFS {
	return fstest.MapFS{name: {Data: []byte(content)}}
}

// mustRender parses content as the template file of a fresh renderer, then renders
// the template called name with data, failing the test on any error.
func mustRender(t *testing.T, content, name string, data any) string {
	t.Helper()

	renderer, err := New(pageFS(name+".html", content), pagePattern)
	if err != nil {
		t.Fatalf("New() = %v, want nil", err)
	}
	var buf bytes.Buffer
	if err := renderer.Render(&buf, name, data, nil); err != nil {
		t.Fatalf("Render(%q) = %v, want nil", name, err)
	}
	return buf.String()
}

// TestRenderEscapesHTML is a regression test: the renderer must use html/template
// (which context-escapes output) rather than text/template (which does not), since
// rendered pages echo back user-supplied error text verbatim into the page.
func TestRenderEscapesHTML(t *testing.T) {
	out := mustRender(t, `{{ define "greeting" }}<textarea>{{ .Message }}</textarea>{{ end }}`, "greeting",
		map[string]any{"Message": `</textarea><script>alert(1)</script>`})

	if strings.Contains(out, "<script>") {
		t.Fatalf("Render() did not escape unsafe content, got: %s", out)
	}
	if !strings.Contains(out, "&lt;script&gt;") {
		t.Fatalf("Render() output does not contain the expected escaped form, got: %s", out)
	}
}

// TestRenderSubstitutesData checks a template renders with its data filled in.
func TestRenderSubstitutesData(t *testing.T) {
	out := mustRender(t, `{{ define "hello" }}Hello, {{ .Name }}!{{ end }}`, "hello", map[string]any{"Name": "goSwitch"})

	if want := "Hello, goSwitch!"; out != want {
		t.Fatalf("Render() = %q, want %q", out, want)
	}
}

// TestNewReportsParseErrors checks a broken template is returned as an error instead of
// ending the process.
func TestNewReportsParseErrors(t *testing.T) {
	if _, err := New(pageFS("broken.html", `{{ define "broken" }}{{ .Name`), pagePattern); err == nil {
		t.Fatal("New() on an unterminated action = nil, want a parse error")
	}
}

// TestNewReportsUnmatchedPattern checks a pattern matching no file is an error, so a
// renderer is never built without its pages.
func TestNewReportsUnmatchedPattern(t *testing.T) {
	if _, err := New(fstest.MapFS{}, pagePattern); err == nil {
		t.Fatal("New() with a pattern matching nothing = nil, want an error")
	}
}
