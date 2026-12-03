// Package webui embeds the game's page templates and static files into the binary, so
// it serves them whatever its working directory.
package webui

import "embed"

// FS holds the page templates (*.html), favicon.ico and the assets/ directory.
//
//go:embed *.html favicon.ico assets
var FS embed.FS
