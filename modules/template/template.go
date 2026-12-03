// Package template adapts Go's html/template to echo.Renderer, parsing every page
// template up front and dispatching by template name.
package template

import (
	"html/template"
	"io"

	"github.com/labstack/echo/v4"
)

// Renderer executes the parsed templates by name, as Echo's c.Render asks.
type Renderer struct {
	templates *template.Template
}

// New parses every file matching each of patterns (filepath.Glob syntax) into one
// template set, so templates can reference each other by name.
func New(patterns ...string) (*Renderer, error) {
	tmpl := template.New("")
	for _, pattern := range patterns {
		if _, err := tmpl.ParseGlob(pattern); err != nil {
			return nil, err
		}
	}
	return &Renderer{templates: tmpl}, nil
}

// Render executes the template called name with data into w.
func (r *Renderer) Render(w io.Writer, name string, data any, _ echo.Context) error {
	return r.templates.ExecuteTemplate(w, name, data)
}
