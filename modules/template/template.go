// Package template adapts Go's html/template to echo.Renderer, parsing every page
// template up front and dispatching by template name.
package template

import (
	"html/template"
	"io"
	"io/fs"

	"github.com/labstack/echo/v4"
)

// Renderer executes the parsed templates by name, as Echo's c.Render asks.
type Renderer struct {
	templates *template.Template
}

// New parses every file of fsys matching one of patterns (fs.Glob syntax) into one
// template set, so templates can reference each other by name.
func New(fsys fs.FS, patterns ...string) (*Renderer, error) {
	tmpl, err := template.ParseFS(fsys, patterns...)
	if err != nil {
		return nil, err
	}
	return &Renderer{templates: tmpl}, nil
}

// Render executes the template called name with data into w.
func (r *Renderer) Render(w io.Writer, name string, data any, _ echo.Context) error {
	return r.templates.ExecuteTemplate(w, name, data)
}
